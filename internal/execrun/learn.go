package execrun

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/skills"
)

// What a ToLearn is, besides the approved review of this run ("").
const (
	learnPast    = "past"
	learnCompare = "compare"
	// learnPullRequests is the reviewer's comments on pull requests, read
	// after they said yes.
	learnPullRequests = "pull-requests"
)

// pastReviews is how many past reviews are read before the first draft: the
// ones with the most of the reviewer's own words.
const pastReviews = 20

// learnTries is how many times a learning task is handed out before the run
// goes on without it.
const learnTries = 2

// learnFrom notes an approved review to learn from, once.
func (r *Run) learnFrom(store string) {
	if !r.M3 || store == "" || slices.ContainsFunc(r.ToLearn, func(l ToLearn) bool { return l.Store == store }) {
		return
	}
	r.ToLearn = append(r.ToLearn, ToLearn{Store: store, Stage: r.Stage})
}

// learnFirst has every approved review learned from before act runs.
func (d Deps) learnFirst(act Action) Action {
	return func(ctx context.Context, r *Run) (Stage, error) {
		d.prime(r)
		if err := d.learn(ctx, r); err != nil {
			return "", err
		}
		return act(ctx, r)
	}
}

// prime queues what can make the first draft better, before it is written: the
// rules copied from the old folder that nobody has compared with the newer
// ones, and on a machine that has learned nothing yet, the past reviews on it.
func (d Deps) prime(r *Run) {
	// A draft that is out already was asked for before this; its hand-off would
	// be taken for the learning's.
	if r.Primed || r.Handed || d.Library == "" || (r.Stage != StagePlanDraft && r.Stage != StageGoalDraft) {
		return
	}
	r.Primed = true
	if _, _, ok := library.ToCompare(d.Library); ok {
		r.ToLearn = append(r.ToLearn, ToLearn{What: learnCompare, Stage: r.Stage})
	}
	if d.Past == nil || library.Bootstrapped(d.Library) {
		return
	}
	stores := d.Past()
	if len(stores) == 0 {
		return
	}
	found := len(stores)
	stores = stores[:min(found, pastReviews)]
	job, err := d.claimStores(stores)
	if err != nil {
		d.Store.record(r.ID, Entry{Note: "Your past reviews could not be read: " + err.Error()})
		return
	}
	if err := library.MarkBootstrapped(d.Library, "read"); err != nil {
		fmt.Fprintf(d.Out, "NOTE   the past reviews are not marked as read: %v\n", err)
	}
	fmt.Fprintf(d.Out, "LEARN  %d of your %d past review(s) are read before the first draft\n", len(stores), found)
	r.ToLearn = append(r.ToLearn, ToLearn{What: learnPast, Stage: r.Stage, Job: job})
}

// claimStores queues a learning job over stores and takes it.
func (d Deps) claimStores(stores []string) (string, error) {
	j, err := library.QueueStores(d.Library, library.Job{Stores: stores, AutoAccept: d.AutoAccept})
	if err != nil {
		return "", err
	}
	claimed, ok, err := library.ClaimJobByID(d.Library, j.ID)
	if err == nil && !ok {
		err = errors.New("another learner took the job")
	}
	return claimed.ID, err
}

// subject is what l is learned from, for the timeline and the agent.
func (l ToLearn) subject() string {
	switch l.What {
	case learnPast:
		return "your past reviews"
	case learnCompare:
		return "your older rules"
	case learnPullRequests:
		return "your pull request comments"
	}
	return "your review at " + string(l.Stage)
}

// learn works the run's learning jobs, oldest first. A job is learned from by
// a task of its own: in a session the agent is handed it; headless, Claude
// Code runs it able to read and run the `handcar learn` commands and nothing
// else. Learning never stops the run: a task that does not finish is handed
// out once more, then noted on the timeline and left.
func (d Deps) learn(ctx context.Context, r *Run) error {
	if d.Library == "" {
		r.ToLearn = nil
		return nil
	}
	worked := len(r.ToLearn) > 0
	for len(r.ToLearn) > 0 {
		l := &r.ToLearn[0]
		if l.Handed {
			// `exec next` after the learning task: that hand-off is settled.
			l.Handed, r.Handed = false, false
		}
		if l.Job == "" && l.What != learnCompare {
			id, ok, err := d.claimLearning(l.Store)
			if err != nil {
				d.learnSkipped(r, "Learning from "+l.subject()+" could not start: "+err.Error())
				continue
			}
			if !ok {
				// Another learner holds the job, or it is done: it is in hand.
				r.ToLearn = r.ToLearn[1:]
				continue
			}
			l.Job = id
		}
		if j, ok, done := d.learnState(*l); !done {
			if !ok || l.Tries >= learnTries {
				d.learnSkipped(r, "Learning from "+l.subject()+" did not finish; the run went on.")
				continue
			}
			l.Tries++
			if err := d.learnTask(ctx, r, *l, j); err != nil {
				if errors.Is(err, ErrHandedOff) {
					l.Handed = true
				}
				return err
			}
			continue // look at the job again
		}
		d.Store.record(r.ID, Entry{Note: "Learned from " + l.subject() + "."})
		r.ToLearn = r.ToLearn[1:]
	}
	if worked && d.Sync != nil {
		// The next draft is written with what was just learned.
		if err := d.Sync(); err != nil {
			fmt.Fprintf(d.Out, "NOTE   the learned skills are not installed: %v\n", err)
		}
	}
	return nil
}

// learnState is how far l is: its job, whether it can still be worked, and
// whether it is done.
func (d Deps) learnState(l ToLearn) (j library.Job, ok, done bool) {
	if l.What == learnCompare {
		_, _, open := library.ToCompare(d.Library)
		return j, true, !open
	}
	j, ok = library.JobByID(d.Library, l.Job)
	return j, ok, ok && j.Op == library.JobDone
}

// claimLearning takes the open job for store, queuing one when the review
// server has not.
func (d Deps) claimLearning(store string) (string, bool, error) {
	j, ok := library.OpenJobFor(d.Library, store)
	if !ok {
		var err error
		if j, err = library.QueueStores(d.Library, library.Job{Stores: []string{store}, AutoAccept: d.AutoAccept, Server: store}); err != nil {
			return "", false, err
		}
	}
	claimed, ok, err := library.ClaimJobByID(d.Library, j.ID)
	return claimed.ID, ok, err
}

// learnTask hands out or runs the task for l. A task the agent failed is not
// an error: the job is looked at again, and tried once more.
func (d Deps) learnTask(ctx context.Context, r *Run, l ToLearn, j library.Job) error {
	// The stage's own notes are for the stage's task, not this one.
	notes := r.Notes
	r.Notes = nil
	t := Task{Kind: TaskLearn, Store: l.Store, Library: d.Library}
	switch l.What {
	case learnCompare:
		t.Store, t.What, t.Text = d.Library, "compare the older rules with the newer ones", library.ComparePrompt(d.Library)
	case learnPast, learnPullRequests:
		t.Store, t.Stores, t.What = j.Stores[0], j.Stores, "learn from "+l.subject()
		fallthrough
	default:
		t.Text = library.ExtractionPrompt(j, library.LoadLearnings(d.Library))
	}
	err := d.do(ctx, r, t)
	r.Notes = notes
	var failed *AgentError
	if errors.As(err, &failed) {
		return nil
	}
	return err
}

func (d Deps) learnSkipped(r *Run, note string) {
	d.Store.record(r.ID, Entry{Note: note})
	r.ToLearn = r.ToLearn[1:]
}

// writingFill is what a prompt says about how the file name is written: the
// guide, with the reviewer's own rules in place of those they changed, and
// their learned skills for this kind of text (Writing, then the kind's own).
func (d Deps) writingFill(name string) map[string]string {
	fill := map[string]string{"Writing": plain.Guide(guideKinds[name], d.changedRules(name)), "Skills": "", "SkillFiles": "", "Checked": ""}
	if d.Reader != nil && name != prFile {
		fill["Checked"] = "yes"
	}
	if d.Library != "" {
		ids := skills.WriteWithFor(d.Library)[guideKinds[name]]
		fill["Skills"], fill["SkillFiles"] = strings.Join(ids, ", "), d.skillFiles(ids)
	}
	return fill
}

// checkDraft holds a draft to the guide's counts and to the reviewer's own
// checks, as its kind of text (goal.md, plan.md, pr.md); name is the draft's
// own file. A goal or a plan goes back until it passes or its tries are used.
// A pull request text goes back once: the last review shows it in full.
func (d Deps) checkDraft(r *Run, name, kind, text string) []string {
	text = withoutBanner(text)
	if guideKinds[kind] == plain.Plan {
		text = plain.ReviewersPart(text)
	}
	var found []string
	if kind != prFile && d.Reader != nil {
		found = plain.Count(guideKinds[kind], name, text, nil, d.changedRules(kind))
	}
	if d.Check != nil {
		found = append(found, d.Check(kind, text)...)
	}
	d.sayHeld("CHECK ", found)
	if kind == prFile {
		return r.sendBackOnce(name, found)
	}
	return r.sendBackTries(name, found)
}

// sendBackOnce is the rule for what a check finds in a draft: the first time,
// the draft goes back with it; after that the run goes on and the findings
// are kept under key, for the review's banner to show. A check must not hold
// a run in a loop.
func (r *Run) sendBackOnce(key string, found []string) []string {
	return r.sendBack(key, found, func() bool {
		if slices.Contains(r.SentBack, key) {
			return false
		}
		r.SentBack = append(r.SentBack, key)
		return true
	})
}

// sendBack returns what to tell the agent about found, while goesBack says the
// draft goes back; after that the findings are kept.
func (r *Run) sendBack(key string, found []string, goesBack func() bool) []string {
	if len(found) == 0 {
		delete(r.Findings, key)
		return nil
	}
	if goesBack() {
		return append([]string{"handcar found this in " + key + ". Fix it, then write the file again:"}, found...)
	}
	r.keepFinding(key, found)
	return nil
}

// stillFound is what the reviewer's checks still find in the run's drafts, for
// a review's banner: empty when they find nothing.
func (r *Run) stillFound() string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(r.Findings)) {
		for _, f := range r.Findings[name] {
			lines = append(lines, inertSpan(f))
		}
	}
	if len(lines) == 0 {
		return r.shownAnyway()
	}
	return " Your checks still find: " + strings.Join(lines, "; ") + "." + r.shownAnyway()
}

// inertSpan shows text from the agent's side (a check's finding can quote the
// draft) in a banner as one code span that cannot be anything else: no HTML,
// no comment that could end the banner early, no backtick to close the span.
func inertSpan(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return "`" + strings.NewReplacer("`", "'", "<", "‹", ">", "›").Replace(s) + "`"
}

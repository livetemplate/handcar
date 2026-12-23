package execrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/skills"
)

// The reviewer sees a goal or a plan once it passes two checks: handcar counts
// its words and sentences, and a reader who has not seen the work looks for
// what could make the reviewer agree to the wrong thing. A text that fails goes
// back to the agent, plain.MaxTries times. After that the reviewer sees it with
// what is still open. This file is the second check, and the count of tries.

// Finding keys of r.Findings that are not a draft's own file.
const readerKey = "a new reader"

// guideKinds is which guide each draft is held to, and which kind of learned
// text it is (library.GoalText and the like); a file not here has none.
var guideKinds = map[string]string{goalFile: plain.Goal, planFile: plain.Plan, prFile: plain.PR}

// changedRules is what the reviewer wants instead of the guide's own rules, in
// the draft called name.
func (d Deps) changedRules(name string) map[string]string {
	if d.Library == "" {
		return nil
	}
	return library.ChangedRules(library.LoadLearnings(d.Library), guideKinds[name])
}

// sendBackTries is sendBackOnce for a text the reviewer reads to decide: it
// goes back until it passes or has failed plain.MaxTries times.
func (r *Run) sendBackTries(key string, found []string) []string {
	return r.sendBack(key, found, func() bool { return r.failed(key) })
}

// failed counts one more failed try of key, and reports whether it goes back.
func (r *Run) failed(key string) bool {
	if r.DraftTries == nil {
		r.DraftTries = map[string]int{}
	}
	r.DraftTries[key]++
	if r.DraftTries[key] >= plain.MaxTries {
		return false
	}
	// These tries have a limit of their own, so the machine's does not count them.
	r.Redos--
	return true
}

func (r *Run) keepFinding(key string, found []string) {
	if r.Findings == nil {
		r.Findings = map[string][]string{}
	}
	r.Findings[key] = found
}

// draftText is one draft a reader reads: the run's file and its text.
type draftText struct{ file, text string }

// readDrafts has a fresh reader read drafts, which the reviewer sees together.
// next is "" when the run can show them; otherwise it is the stage whose draft
// goes back, and r.Notes says why.
func (d Deps) readDrafts(ctx context.Context, r *Run, drafts ...draftText) (next Stage, err error) {
	if d.Reader == nil {
		return "", nil // a caller that shows nobody a page
	}
	texts := make([]plain.Text, len(drafts))
	for i, t := range drafts {
		body := withoutBanner(t.text)
		if guideKinds[t.file] == plain.Plan {
			body = plain.ReviewersPart(body)
		}
		texts[i] = plain.Text{Kind: guideKinds[t.file], Body: body}
	}
	hash := plain.Hash(texts)
	if r.ReadText == hash {
		return "", nil
	}
	answer, why, err := d.readerAnswer(ctx, r, texts)
	if err != nil {
		return "", err
	}
	r.NoReader, r.ReadText = why, hash
	delete(r.Findings, readerKey)
	if why != "" || answer.Clear {
		return "", nil
	}

	// Each draft's problems go to the stage that writes it; small ones go along.
	back, alsoSmall := map[string][]string{}, map[string][]string{}
	var kept []string
	for _, t := range drafts {
		found := problemsIn(t.file, ": ", answer.Big)
		d.sayHeld("READER", found)
		small := problemsIn(t.file, ", a small problem: ", answer.Small)
		switch {
		case found == nil:
			alsoSmall[t.file] = small
		case r.failed(t.file):
			found = append(found, small...)
			back[t.file] = append([]string{"A reader who has not seen the work read " + t.file + ". The reviewer could agree to the wrong thing because of this. Fix it, then write the file again:"}, found...)
		default:
			kept = append(kept, found...)
		}
	}
	if kept != nil {
		r.keepFinding(readerKey, kept)
	}
	if len(back) == 0 {
		return "", nil
	}
	r.ReadText = ""
	if back[planFile] != nil {
		// The goal is written after the plan, and gets its own then.
		r.Notes, r.GoalNotes = back[planFile], append(back[goalFile], alsoSmall[goalFile]...)
		return StagePlanDraft, nil
	}
	r.Notes = back[goalFile]
	return StageGoalDraft, nil
}

// sayHeld prints why a draft is held when handcar runs the agent itself. A
// calling agent reads the same lines in its next task.
func (d Deps) sayHeld(by string, found []string) {
	if d.session() {
		return
	}
	for _, f := range found {
		fmt.Fprintln(d.Out, by+" "+OneLine(f, 400))
	}
}

// problemsIn is those of ps that are in the draft file, each a note for the agent.
func problemsIn(file, sep string, ps []plain.Problem) (out []string) {
	for _, p := range ps {
		if p.Kind == guideKinds[file] {
			out = append(out, file+sep+OneLine(p.Text, 400))
		}
	}
	return out
}

// readerAnswer is what a reader said about texts. why is set instead when no
// reader could read them.
func (d Deps) readerAnswer(ctx context.Context, r *Run, texts []plain.Text) (a plain.Answer, why string, err error) {
	desk := ReaderDesk{Dir: d.Store.Dir(r.ID), Reader: d.Reader, Out: d.Out, Agent: d.session()}
	a, why, ask, err := desk.Answer(ctx, &r.ReaderState, texts, d.readerQuestions(texts), "")
	if err != nil || ask == "" {
		return a, why, err
	}
	// What was handed out before this was the draft, and it is accepted.
	r.Handed = false
	if err := d.do(ctx, r, Task{Kind: TaskRead, Text: ask}); err != nil {
		return a, "", err
	}
	// Only a calling agent is asked, and it is handed the task above.
	return a, "", errors.New("the reader's task was not handed out")
}

// readerQuestions are the reviewer's own judges for texts, as questions.
func (d Deps) readerQuestions(texts []plain.Text) []string {
	if d.Judges == nil {
		return nil
	}
	var out []string
	for _, t := range texts {
		for _, q := range d.Judges(t.Kind + ".md") {
			if !slices.Contains(out, q) {
				out = append(out, q)
			}
		}
	}
	return out
}

// shownAnyway is what the top of a page says when no reader checked it.
func (r *Run) shownAnyway() string {
	if r.NoReader == "" {
		return ""
	}
	return " No new reader checked this page before you: " + inertSpan(r.NoReader) + "."
}

// freshDrafts forgets what the checks said of the drafts on the last page, once
// the reviewer has answered it.
func (r *Run) freshDrafts() {
	r.DraftTries, r.ReadText, r.NoReader, r.GoalNotes, r.Findings = nil, "", "", nil, nil
	r.ReaderState = ReaderState{} // a reader still out has the old text
}

// skillFiles is where the learned skills ids are on this machine, for an agent
// whose client lists only the skills it found when it started.
func (d Deps) skillFiles(ids []string) string {
	var out []string
	for _, id := range ids {
		if p := (skills.Env{LibDir: d.Library}).SourcePath(id); fileThere(p) {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

func fileThere(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

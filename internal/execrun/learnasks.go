package execrun

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// Two things only the reviewer can say about how handcar learns to write for
// them, asked on the goal and plan page: which of two rules of theirs that
// disagree to use, and whether their pull request comments may be read.

// ReviewHistory is what a git host offers when it can list what the signed-in
// user wrote while they reviewed. A host without it is not asked about.
type ReviewHistory interface {
	// MyComments returns the user's own newest comments on pull requests of the
	// repository at dir, at most max.
	MyComments(ctx context.Context, dir string, max int) ([]PRItem, error)
}

const (
	clashQuestion = "rules-disagree-"
	readQuestion  = "read-pull-requests"

	clashNew  = "The newer one"
	clashOld  = "The older one"
	clashBoth = "Both: they are about different things"

	readYes = "Yes, read them"
	readNo  = "No"

	// pullRequestsFile keeps the answer and what was read; the comments
	// themselves are in a folder of the same name, one review store for each
	// repository.
	pullRequestsFile = "pull-requests.json"
	pullRequestsDir  = "pull-requests"
	// maxPullRequestComments bounds one repository: the newest say most about
	// what the reviewer asks for now.
	maxPullRequestComments = 200
	// maxClashSteps is how many pairs one card asks about.
	maxClashSteps = 4
)

// pullRequests is what pullRequestsFile holds.
type pullRequests struct {
	Answer string    `json:"answer"` // "yes" or "no"; nothing is read without "yes"
	At     time.Time `json:"at"`
	Read   []string  `json:"read,omitempty"` // the repositories read, by repoKey
}

// clashQuestions asks which of two disagreeing rules to use, a card for every
// maxClashSteps pairs.
func (d Deps) clashQuestions() []review.QuestionSet {
	if d.Library == "" {
		return nil
	}
	var out []review.QuestionSet
	for pairs := range slices.Chunk(library.OpenClashes(d.Library), maxClashSteps) {
		var steps []review.QuestionStep
		var ids []string
		for i, p := range pairs {
			rec := 0
			id := clashStep(p)
			ids = append(ids, id)
			steps = append(steps, review.QuestionStep{ID: id, Header: fmt.Sprintf("Rule %d", i+1),
				Prompt: "Two rules you approved disagree. Which one does handcar use when it writes for you?",
				Options: []review.QuestionOption{
					{Label: clashNew, Detail: OneLine(p[1].Text, 300)},
					{Label: clashOld, Detail: OneLine(p[0].Text, 300)},
					{Label: clashBoth, Detail: "Keep the two rules as they are."},
				}, Recommended: &rec})
		}
		out = append(out, review.QuestionSet{ID: clashQuestion + hashBytes([]byte(strings.Join(ids, "\n")))[:8],
			File: approvalFile, NoWork: true, Kind: review.QuestionKindFile, Steps: steps})
	}
	return out
}

// clashStep binds an answer to its two rules, never to a place in a list.
func clashStep(p [2]library.Learning) string {
	return "clash-" + hashBytes([]byte(p[0].ID + "\n" + p[1].ID))[:12]
}

// keepClashes settles the pairs the reviewer answered on store.
func (d Deps) keepClashes(store string, sets []review.QuestionSet) error {
	if len(sets) == 0 {
		return nil
	}
	keep := map[string]string{clashNew: library.KeepNew, clashOld: library.KeepOld, clashBoth: library.KeepBoth}
	settled := false
	for _, p := range library.OpenClashes(d.Library) {
		for _, q := range sets {
			if !slices.ContainsFunc(q.Steps, func(s review.QuestionStep) bool { return s.ID == clashStep(p) }) {
				continue
			}
			picked, _, err := d.Reviews.StepAnswer(store, q.ID, clashStep(p))
			if err != nil {
				return err
			}
			if len(picked) == 0 || keep[picked[0]] == "" {
				continue // asked again on the next plan
			}
			if err := library.SettleClash(d.Library, p[0].ID, p[1].ID, keep[picked[0]]); err != nil {
				return err
			}
			settled = true
		}
	}
	if settled && d.Sync != nil {
		return d.Sync()
	}
	return nil
}

// readQuestionFor asks once, on this computer, whether the reviewer's pull
// request comments may be read. Nil when they answered, or when no host of the
// run's repositories can list them.
func (d Deps) readQuestionFor(ctx context.Context, r *Run, plan string) *review.QuestionSet {
	if d.Library == "" || loadLibJSON[pullRequests](d.Library, pullRequestsFile).Answer != "" {
		return nil
	}
	if !slices.ContainsFunc(planRepos(r, plan), func(ref repoRef) bool { return d.history(ctx, ref.Dir) != nil }) {
		return nil
	}
	rec := 0
	return &review.QuestionSet{ID: readQuestion, File: approvalFile, NoWork: true, Kind: review.QuestionKindFile,
		Steps: []review.QuestionStep{{ID: "read", Header: "Your comments",
			Prompt: "May handcar read the comments you wrote on pull requests, to learn how you like plans and changes written?",
			Options: []review.QuestionOption{
				{Label: readYes, Detail: "Only your own comments, in the repositories you use handcar for. They stay on this computer, and handcar posts nothing."},
				{Label: readNo, Detail: "handcar learns only from your reviews in handcar."},
			}, Recommended: &rec}}}
}

func (d Deps) history(ctx context.Context, repo string) ReviewHistory {
	host, _ := d.hostFor(ctx, repo)
	h, _ := host.(ReviewHistory)
	return h
}

// keepRead records the answer on store.
func (d Deps) keepRead(store string, q *review.QuestionSet) error {
	if q == nil {
		return nil
	}
	picked, _, err := d.Reviews.StepAnswer(store, q.ID, "read")
	if err != nil || len(picked) == 0 {
		return err // typed words are no yes: asked again on the next plan
	}
	answer := "no"
	if picked[0] == readYes {
		answer = "yes"
	}
	return saveLibJSON(d.Library, pullRequestsFile, pullRequests{Answer: answer, At: time.Now().UTC()})
}

// readPullRequests brings in the reviewer's own comments on the pull requests
// of the run's repositories, each once, and queues them to be learned from.
// Nothing is read without the reviewer's yes.
func (d Deps) readPullRequests(ctx context.Context, r *Run) error {
	if d.Library == "" {
		return nil
	}
	kept := loadLibJSON[pullRequests](d.Library, pullRequestsFile)
	if kept.Answer != "yes" {
		return nil
	}
	// A run posts its own answers in the conversation of the pull request it
	// opened, under the user's name: those are not the user's words.
	var ours []string
	runs, err := d.Store.List()
	if err != nil {
		return err
	}
	for _, run := range runs {
		for _, st := range run.Repos() {
			ours = append(ours, st.PR)
		}
	}
	var stores []string
	for _, st := range r.Repos() {
		key := repoKey(ctx, st.Repo)
		h := d.history(ctx, st.Repo)
		if h == nil || slices.Contains(kept.Read, key) {
			continue
		}
		items, err := h.MyComments(ctx, st.Repo, maxPullRequestComments)
		if err != nil {
			return err
		}
		items = slices.DeleteFunc(items, func(it PRItem) bool { return it.Path == "" && slices.Contains(ours, it.PR) })
		if len(items) > 0 {
			store := filepath.Join(d.Library, pullRequestsDir, hashBytes([]byte(key))[:12])
			if err := writeComments(store, items); err != nil {
				return err
			}
			stores = append(stores, store)
		}
		kept.Read = append(kept.Read, key)
		fmt.Fprintf(d.Out, "LEARN  read %d of your comments on pull requests of %s\n", len(items), filepath.Base(st.Repo))
	}
	if stores != nil {
		job, err := d.claimStores(stores)
		if err != nil {
			return err
		}
		r.ToLearn = append(r.ToLearn, ToLearn{What: learnPullRequests, Stage: r.Stage, Job: job})
	}
	return saveLibJSON(d.Library, pullRequestsFile, kept)
}

// writeComments makes items the comments of a review store, so that they are
// learned from as the reviewer's comments in handcar are.
func writeComments(store string, items []PRItem) error {
	rows := make([]csv.Row, len(items))
	for i, it := range items {
		rows[i] = csv.Row{ID: "pr-" + hashBytes([]byte(it.Key))[:12], File: it.Path, FromLine: it.Line, ToLine: it.Line,
			Side: "new", Body: it.Body, CreatedAt: time.Now().UTC(), Resolved: true}
		if it.Path == "" {
			rows[i].Kind = "file"
		}
	}
	if err := os.MkdirAll(store, 0o700); err != nil {
		return err
	}
	// The library folder can be a git repository; these are not for sharing.
	if err := os.WriteFile(filepath.Join(store, ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return err
	}
	return csv.NewWriter(filepath.Join(store, review.CommentsFileName)).Write(rows)
}

// MyComments lists the signed-in user's comments on lines of pull requests and
// in their conversations, newest first.
func (GH) MyComments(ctx context.Context, dir string, max int) ([]PRItem, error) {
	out, err := ghRun(ctx, dir, "", "api", "user", "--jq", ".login")
	if err != nil {
		return nil, err
	}
	me := strings.TrimSpace(string(out))
	if me == "" {
		return nil, fmt.Errorf("gh does not say who is signed in")
	}
	var mine []PRItem
	for _, src := range []struct{ prefix, path string }{{"l", "pulls/comments"}, {"c", "issues/comments"}} {
		// Everyone's comments are in these lists, so a few pages are read and
		// the user's own are kept.
		for page := 1; page <= 5 && len(mine) < max; page++ {
			out, err := ghRun(ctx, dir, "", "api", "repos/{owner}/{repo}/"+src.path+"?sort=created&direction=desc&per_page=100&page="+strconv.Itoa(page))
			if err != nil {
				return nil, err
			}
			got, n, err := myItems(src.prefix, out, me)
			if err != nil {
				return nil, fmt.Errorf("gh api %s: %w", src.path, err)
			}
			mine = append(mine, got...)
			if n < 100 {
				break
			}
		}
	}
	return mine[:min(len(mine), max)], nil
}

// myItems reads one page of a comment list: me's comments on pull requests, and
// how many the page holds. The conversation list holds comments on issues too;
// those are left out. So is an answer to a line comment: an agent signed in as
// the user writes most of those.
func myItems(prefix string, page []byte, me string) (mine []PRItem, n int, err error) {
	var all []ghComment
	if err := json.Unmarshal(page, &all); err != nil {
		return nil, 0, err
	}
	for _, c := range all {
		if c.ReplyTo != 0 || !strings.EqualFold(c.User.Login, me) || !strings.Contains(c.HTMLURL, "/pull/") {
			continue
		}
		if it, ok := c.item(prefix); ok {
			mine = append(mine, it)
		}
	}
	return mine, len(all), nil
}

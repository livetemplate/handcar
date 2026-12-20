package execrun

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// A pause on the pull request asks what to do with the pull request, not
// with the build: keep watching it, merge it, or have the agent change
// something first.
const (
	keepWatching = "Merge when checks pass"
	mergeNow     = "Merge now"
	// leaveAsIs is the option the run adds to each question the agent asks
	// on the pull request: the reviewer can always decline its choices.
	leaveAsIs = "Leave it as it is"
)

// onPullRequest: the run paused while it fixed what was said on its pull
// request, it asks on the run's page with no new work to show, and nothing
// protected changed. The question is then about the pull request, on the
// page and in a review the reviewer opens from it.
func onPullRequest(r *Run, onPage bool) bool {
	return r.PausedAt == StageFix && r.PR != "" && onPage && len(r.PausedFiles) == 0
}

// prStatus says how the pull request stands, in a sentence or two, or ""
// when it cannot be read cheaply. A host that a model reads is not asked:
// a status line is not worth an agent's turn.
func (d Deps) prStatus(ctx context.Context, r *Run) string {
	host := d.prHost(ctx, &r.RepoState)
	if host == nil || byModel(host) {
		return ""
	}
	info, err := host.PR(ctx, r.Worktree, r.PR)
	if err != nil {
		return ""
	}
	s := []string{"no comment waits for a change"}
	if n := len(newItems(r, info)); n == 1 {
		s[0] = "1 new comment"
	} else if n > 1 {
		s[0] = fmt.Sprintf("%d new comments", n)
	}
	switch {
	case len(info.Failing) > 0:
		s = append(s, "failing: "+strings.Join(info.Failing, ", "))
	case info.Pending:
		s = append(s, "checks still running")
	default:
		s = append(s, "checks pass")
	}
	return strings.Join(s, " · ")
}

// prName is the pull request as a short name: "#597" for a link that ends
// in its number, else the link.
func prName(url string) string {
	n := url[strings.LastIndex(url, "/")+1:]
	if n != "" && strings.Trim(n, "0123456789") == "" {
		return "#" + n
	}
	return url
}

// prQuestion turns the paused question into one about the pull request: its
// status, and options that say what each does there.
//
// In the review the reviewer opens from the page, their comments are the
// instructions: Carry on hands them to the agent, and the merge options say
// that comments are not acted on.
func (d Deps) prQuestion(ctx context.Context, r *Run, q *review.QuestionSet, onPage bool) {
	// The agent's own question carries its point; the run's step is short:
	// where the pull request stands, and what to do with it.
	step := &q.Steps[len(q.Steps)-1]
	step.Header = "Pull request"
	step.Prompt = "Paused on " + prName(r.PR)
	if status := d.prStatus(ctx, r); status != "" {
		step.Prompt += " · " + status
	}
	step.Prompt += "."
	if len(q.Steps) == 1 {
		step.Prompt += " " + r.PausedReason
	}
	if onPage {
		step.Options = []review.QuestionOption{
			{Label: keepWatching, Detail: "The agent fixes new comments; the merge review opens when the checks pass. To have it change something first, type it below."},
			{Label: mergeNow, Detail: "The merge review opens now."},
			{Label: changeGoal, Detail: "The agent proposes a new goal, and you accept or refuse it. Nothing approved is redone."},
			{Label: abandonRun, Detail: "Nothing is merged. The branch is kept."},
		}
	} else {
		step.Options = []review.QuestionOption{
			{Label: giveInstructions, Detail: "The agent works on your comments here, then the checks and a code review."},
			{Label: keepWatching, Detail: "Your comments here are not acted on. The merge review opens when the checks pass."},
			{Label: mergeNow, Detail: "Your comments here are not acted on. The merge review opens now."},
			{Label: abandonRun, Detail: "Nothing is merged. The branch is kept."},
		}
	}
	// Each of the agent's own questions can be declined.
	for i := range q.Steps[:len(q.Steps)-1] {
		s := &q.Steps[i]
		if len(s.Options) < 4 && !slices.ContainsFunc(s.Options, func(o review.QuestionOption) bool { return o.Label == leaveAsIs }) {
			s.Options = append(s.Options, review.QuestionOption{Label: leaveAsIs, Detail: "No change."})
		}
	}
}

// changeAsked reports whether the reviewer picked or typed, on any of the
// agent's questions, something other than leaving it as it is: that is work
// for the agent.
func changeAsked(r *Run, answer func(step string) ([]string, string, error)) (bool, error) {
	for _, step := range r.AgentAsk {
		picked, typed, err := answer(step.ID)
		if err != nil {
			return false, err
		}
		if typed != "" || slices.ContainsFunc(picked, func(p string) bool { return p != leaveAsIs }) {
			return true, nil
		}
	}
	return false, nil
}

// ReleaseWait is a wait for a release: a check on Repo's pull request PR
// fails after the pull requests of Merged were merged. The change is most
// likely not released yet, and Repo builds against the last release. Keys are
// the failing checks, as the watch marked them seen.
type ReleaseWait struct {
	Repo   string   `json:"repo"`
	PR     string   `json:"pr"`
	Checks []string `json:"checks,omitempty"`
	Merged []string `json:"merged,omitempty"`
	Keys   []string `json:"keys,omitempty"`
}

// dependencyNote is the agent's task once the releases tags are out.
func dependencyNote(rel *ReleaseWait, tags []string) string {
	merged := strings.Join(rel.Merged, " and ")
	return fmt.Sprintf("A check on %s (%s) fails after %s was merged: %s builds against an older release of %s. It is now released as %s. Make %s require that release, in its module or package file and lock file, and change nothing else. If the check fails for another reason, fix that instead and say so in the decisions file.",
		rel.PR, strings.Join(rel.Checks, ", "), merged, rel.Repo, merged, strings.Join(tags, " and "), rel.Repo)
}

// releases is the newest release tag of each repository in names that holds
// its merged change, as "name tag", or nil while one of them has none.
func (d Deps) releases(ctx context.Context, r *Run, names []string, checked map[string]bool) ([]string, error) {
	var tags []string
	err := r.onNamed(names, func() error {
		tag, err := released(ctx, r, checked)
		if tag != "" {
			tags = append(tags, r.Name+" "+tag)
		}
		return err
	})
	if err != nil || len(tags) < len(names) {
		return nil, err
	}
	return tags, nil
}

// released is the newest tag on the embedded repository's remote that holds
// the run's change, or "". It reads the remote with git alone, in a
// repository of exec's own: the reviewer's checkout gets no tag from it.
func released(ctx context.Context, r *Run, checked map[string]bool) (string, error) {
	repo, err := newMergeRepo(ctx, r)
	if err != nil {
		return "", err
	}
	defer repo.close()
	// A remote that cannot be read now is read again at the next look. A list
	// of tags that was searched once is not fetched and searched again.
	listed, err := gitEnv(ctx, repo.dir, repo.env, "ls-remote", "--tags", "--end-of-options", r.PushURL)
	if err != nil {
		return "", nil
	}
	searched := "tags " + r.PushURL + " " + r.Pushed + " " + hashBytes([]byte(listed))
	if listed == "" || checked[searched] {
		return "", nil
	}
	base := r.BaseBranch
	if base == "" {
		if base, _, err = repo.base(ctx, r); err != nil || base == "" {
			return "", err
		}
	}
	if _, err := gitEnv(ctx, repo.dir, repo.env, "fetch", "--quiet", "--no-tags", "--end-of-options", r.PushURL, "refs/tags/*:refs/tags/*"); err != nil {
		return "", nil
	}
	out, err := gitEnv(ctx, repo.dir, repo.env, "for-each-ref", "--sort=-creatordate", "--count=30", "--format=%(refname:short)", "refs/tags")
	if err != nil {
		return "", err
	}
	for _, tag := range strings.Fields(out) {
		tip, err := gitEnv(ctx, repo.dir, repo.env, "rev-parse", "--verify", "--quiet", "--end-of-options", "refs/tags/"+tag+"^{commit}")
		if err != nil {
			continue // a tag of something other than a commit
		}
		if ok, err := repo.landed(ctx, r, base, tip, checked); err != nil {
			return "", err
		} else if ok {
			return tag, nil
		}
	}
	checked[searched] = true
	return "", nil
}

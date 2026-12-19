package execrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
)

// mainMovesOn has the run's base branch, in its remote, take a commit that
// clashes with the run's login.go, and makes it the remote's default branch.
// It returns the branch's new tip.
func mainMovesOn(t *testing.T, r *Run, bare string) string {
	t.Helper()
	return baseMovesOn(t, r, bare, "login.go")
}

// cloneAtBase is a clone of the run's remote, on its base branch as it was
// when the run started.
func cloneAtBase(t *testing.T, r *Run, bare string) string {
	t.Helper()
	if r.BaseBranch == "" {
		t.Fatal("the run did not record the branch it was cut from")
	}
	clone := filepath.Join(t.TempDir(), "c")
	execruntest.Git(t, t.TempDir(), "clone", "-q", bare, clone)
	execruntest.Git(t, clone, "config", "user.name", "t")
	execruntest.Git(t, clone, "config", "user.email", "t@example.com")
	execruntest.Git(t, clone, "checkout", "-q", "-B", r.BaseBranch, r.Base)
	return clone
}

// baseMovesOn has the run's base branch take a commit that writes file.
func baseMovesOn(t *testing.T, r *Run, bare, file string) string {
	t.Helper()
	clone := cloneAtBase(t, r, bare)
	if err := os.WriteFile(filepath.Join(clone, file), []byte("package login\n\nconst Main = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	execruntest.Git(t, clone, "add", "-A")
	execruntest.Git(t, clone, "commit", "-q", "-m", "The base's "+file)
	execruntest.Git(t, clone, "push", "-q", "-f", "origin", r.BaseBranch)
	execruntest.Git(t, bare, "symbolic-ref", "HEAD", "refs/heads/"+r.BaseBranch)
	return execruntest.Git(t, clone, "rev-parse", "HEAD")
}

// toBaseMerge is a watched run whose pull request conflicts with main, at the
// fix task that resolves it.
func toBaseMerge(t *testing.T) (*session, *Run, string, string) {
	t.Helper()
	s, r, bare := toWatch(t)
	tip := mainMovesOn(t, r, bare)
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageFix || r.MergeTip != tip || r.ReviewBase == "" {
		t.Fatalf("stage %q tip %q review base %q err %v\n%s", r.Stage, r.MergeTip, r.ReviewBase, err, out)
	}
	if _, err := git(context.Background(), r.Worktree, "rev-parse", "--verify", "MERGE_HEAD"); err != nil {
		t.Fatalf("no merge in progress: %v", err)
	}
	if page := s.read(commentsFile); !strings.Contains(page, "conflicts with "+r.BaseBranch) || !strings.Contains(page, "login.go") || !strings.Contains(page, "Do not commit") {
		t.Errorf("the fix task does not name the conflict:\n%s", page)
	}
	return s, r, bare, tip
}

// commitMerge is the agent making the one merge commit and writing the pull
// request's description.
func commitMerge(t *testing.T, s *session, r *Run) {
	t.Helper()
	execruntest.Git(t, r.Worktree, "add", "-A", "--", ".", ":(exclude).handcar")
	execruntest.Git(t, r.Worktree, "commit", "-q", "--no-edit")
	s.write(prFile, "# Retry the login once\n\nIt retries.\n")
}

// toMergeCommitted is a base merge resolved, reviewed and committed, at the
// commit task's next step.
func toMergeCommitted(t *testing.T) (*session, *Run, string, string) {
	t.Helper()
	s, r, bare, tip := toBaseMerge(t)
	work(t, r, "login.go", "package login\n\nconst Main = 1\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview {
		t.Fatalf("stage %q", r.Stage)
	}
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageCommit {
		t.Fatalf("stage %q", r.Stage)
	}
	commitMerge(t, s, r)
	return s, r, bare, tip
}

// git finds the conflict, whatever the host says and whatever the run has
// seen. A run from before the base branch was kept merges the remote's default
// branch.
func TestWatch_ConflictStartsABaseMerge(t *testing.T) {
	s, r, bare := toWatch(t)
	base := r.BaseBranch
	tip := mainMovesOn(t, r, bare)
	r.BaseBranch = ""
	// A run from before base merges marked the conflict as seen.
	r.Seen = append(r.Seen, "conflict@"+r.Pushed)
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageFix || r.MergeFrom != base || r.MergeTip != tip {
		t.Fatalf("stage %q from %q tip %q err %v\n%s", r.Stage, r.MergeFrom, r.MergeTip, err, out)
	}
}

// A base that moved on with no clash, or that the remote does not have, starts
// nothing: the merge is offered.
func TestWatch_NoConflictNoBaseMerge(t *testing.T) {
	s, r, bare := toWatch(t)
	baseMovesOn(t, r, bare, "other.go")
	if out, r, _ := s.call(true); r.Stage != StageMerge || r.MergeTip != "" {
		t.Errorf("a base that merges cleanly: stage %q tip %q\n%s", r.Stage, r.MergeTip, out)
	}

	s, r, _ = toWatch(t)
	r.BaseBranch = "not-on-the-remote"
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, _ := s.call(true); r.Stage != StageMerge || r.MergeTip != "" {
		t.Errorf("a base the remote does not have: stage %q tip %q\n%s", r.Stage, r.MergeTip, out)
	}
}

// The code review shows only what the agent resolved; the commit task makes
// one merge commit; the push is plain, and the run's base moves to main.
func TestBaseMerge_ReviewShowsOnlyTheResolution(t *testing.T) {
	s, r, bare, tip := toBaseMerge(t)
	work(t, r, "login.go", "package login\n\nconst Main = 1\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	if base := s.reviews.bases[len(s.reviews.bases)-1]; base != r.ReviewBase {
		t.Errorf("the code review diffs against %q, not the automatic merge %q", base, r.ReviewBase)
	}
	files, err := changedFiles(context.Background(), r, r.from())
	if err != nil || strings.Join(files, ",") != "login.go" {
		t.Errorf("the review lists %v (err %v), not only the resolved file", files, err)
	}

	s.approve()
	out, r, err = s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit || !strings.Contains(out, "merge commit") {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	commitMerge(t, s, r)
	merge := execruntest.Git(t, r.Worktree, "rev-parse", "HEAD")
	out, r, err = s.ship()
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || r.Pushed != merge {
		t.Fatalf("stage %q pushed %q err %v\n%s", r.Stage, r.Pushed, err, out)
	}
	if remoteHead(t, bare, r) != merge || r.Base != tip || r.MergeTip != "" || r.ReviewBase != "" {
		t.Errorf("remote %s base %q tip %q review base %q", remoteHead(t, bare, r), r.Base, r.MergeTip, r.ReviewBase)
	}
}

// A conflict resolved to the branch's own side leaves the files as they were
// pushed. The merge is still reviewed, committed and pushed (#374): it is not
// "nothing changed", even with a new line in the decisions file.
// (The multi-repository form is TestMultiRepo_BaseMergeWithNoFileChange.)
func TestBaseMerge_ResolvedToTheBranchsOwnFiles(t *testing.T) {
	s, r, bare, tip := toBaseMerge(t)
	execruntest.Git(t, r.Worktree, "checkout", "--ours", "--", "login.go")
	execruntest.Git(t, r.Worktree, "add", "--", "login.go")
	if diff := execruntest.Git(t, r.Worktree, "diff", "HEAD", "--", ".", ":(exclude).handcar"); diff != "" {
		t.Fatalf("the resolution changed files:\n%s", diff)
	}
	s.write(decisionsFile, "- [low] Kept the branch's login.go over main's.\n")
	// The files are the ones the reviewer approved, and the review still
	// opens, against the merge git makes: the result leaves the base's change
	// to login.go out, and only the reviewer can allow that.
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || strings.Contains(out, "Skipped the code review") {
		t.Fatalf("stage %q paused %q err %v\n%s", r.Stage, r.PausedReason, err, out)
	}
	if base := s.reviews.bases[len(s.reviews.bases)-1]; base != r.ReviewBase {
		t.Errorf("the code review diffs against %q, not the automatic merge %q", base, r.ReviewBase)
	}
	s.approve()
	out, r, err = s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit || !strings.Contains(out, "merge commit") || r.SeenMerge != tip {
		t.Fatalf("stage %q seen merge %q paused %q err %v\n%s", r.Stage, r.SeenMerge, r.PausedReason, err, out)
	}
	commitMerge(t, s, r)
	merge := execruntest.Git(t, r.Worktree, "rev-parse", "HEAD")
	out, r, err = s.ship()
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || r.Pushed != merge || remoteHead(t, bare, r) != merge || r.Base != tip {
		t.Fatalf("stage %q pushed %q paused %q err %v\n%s", r.Stage, r.Pushed, r.PausedReason, err, out)
	}
}

// A base merge pushed with no review ends the approval given before it: the
// same tree pushed again is not one the reviewer has seen on the new base.
func TestBaseMerge_UnseenMergeEndsTheOldApproval(t *testing.T) {
	st := &RepoState{Base: "b0", Pushed: "c1", Reviewed: "c1", SeenTree: "t", SeenSend: "card", MergeTip: "m1", ReviewBase: "auto"}
	st.sent("c2", "origin", false)
	if st.SeenTree != "" || st.SeenSend != "" || st.Reviewed != "m1" || st.Base != "m1" || st.MergeTip != "" {
		t.Fatalf("after an unseen merge: %+v", st)
	}
	r := &Run{ReviewAt: ReviewBeforeMerge, RepoState: *st}
	if !r.unseenPushes() {
		t.Error("the merge does not wait for the review before the merge")
	}
	// A merge the reviewer approved keeps their approval.
	st = &RepoState{Base: "b0", Pushed: "c1", SeenTree: "t", SeenMerge: "m1", MergeTip: "m1"}
	st.sent("c2", "origin", true)
	if st.SeenTree != "t" || st.Reviewed != "c2" || st.SeenMerge != "" {
		t.Fatalf("after a reviewed merge: %+v", st)
	}
}

// In a run that pushes without a review, a base merge the reviewer did not
// approve is not "seen", even when its tree is one they approved: the review
// before the merge shows it.
func TestBaseMerge_UnreviewedMergeIsNotSeen(t *testing.T) {
	r := &Run{ReviewAt: ReviewBeforeMerge, RepoState: RepoState{MergeTip: "abc", SeenTree: "t"}}
	if !r.goesOn() {
		t.Fatal("the fixture is not a run that goes on")
	}
	if r.seen(context.Background(), "HEAD") {
		t.Error("a merge approved by nobody reads as seen")
	}
}

// Anything but the one merge commit of the last push and the fetched base is
// refused, with how to start again.
func TestBaseMerge_OtherCommitsRefused(t *testing.T) {
	s, r, _, _ := toMergeCommitted(t)
	execruntest.Git(t, r.Worktree, "commit", "-q", "--allow-empty", "-m", "Another")
	out, r, _ := s.call(true)
	if r.Stage != StageCommit || !strings.Contains(out, "one merge commit with no other") {
		t.Errorf("stage %q\n%s", r.Stage, out)
	}
}

// The release check compares the squash on main with Base..Pushed: after a
// base merge, that is the run's change alone.
func TestRelease_AfterABaseMerge(t *testing.T) {
	s, r, bare, tip := toMergeCommitted(t)
	if _, r, _ = s.ship(); r.Stage != StageWatch || r.Base != tip {
		t.Fatalf("stage %q base %q", r.Stage, r.Base)
	}
	// The host squashes the pull request onto main.
	clone := filepath.Join(t.TempDir(), "c")
	execruntest.Git(t, t.TempDir(), "clone", "-q", "-b", "main", bare, clone)
	execruntest.Git(t, clone, "fetch", "-q", "origin", r.Branch)
	execruntest.Git(t, clone, "merge", "-q", "--squash", "FETCH_HEAD")
	execruntest.Git(t, clone, "commit", "-q", "-m", "Retry the login once (#1)")
	execruntest.Git(t, clone, "push", "-q", "origin", "main")
	if err := releaseClone(context.Background(), r, bare, filepath.Join(t.TempDir(), "rel")); err != nil {
		t.Errorf("the release refuses the squash of a branch that merged main: %v", err)
	}
}

// The worktree's configuration is the agent's to write. A merge driver there
// does not change the automatic merge the reviewer's diff starts from, and a
// url rewrite does not change where the base is fetched from.
func TestBaseMerge_AgentConfigIgnored(t *testing.T) {
	s, r, bare := toWatch(t)
	mainMovesOn(t, r, bare)
	attrs := execruntest.Git(t, r.Worktree, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes")
	if err := os.MkdirAll(filepath.Dir(attrs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attrs, []byte("login.go merge=keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	execruntest.Git(t, r.Worktree, "config", "merge.keep.driver", "true")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageFix {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	if auto := execruntest.Git(t, r.Worktree, "show", r.ReviewBase+":login.go"); !strings.Contains(auto, "<<<<<<<") {
		t.Errorf("the automatic merge took the agent's merge driver:\n%s", auto)
	}

	s, r, bare = toWatch(t)
	mainMovesOn(t, r, bare)
	execruntest.Git(t, r.Worktree, "config", "url."+t.TempDir()+".insteadOf", bare)
	out, r, err = s.call(true)
	var stop *StopError
	if r.MergeTip != "" || !errors.As(err, &stop) || !strings.Contains(stop.Reason, "rewrite the address") {
		t.Errorf("fetched through the agent's url rewrite: tip %q err %v\n%s", r.MergeTip, err, out)
	}
}

// A pull request is the default only for a remote whose host is github.com.
func TestOnGitHub(t *testing.T) {
	for addr, want := range map[string]bool{
		"git@github.com:livetemplate/docs.git":     true,
		"https://github.com/livetemplate/docs.git": true,
		"ssh://git@GitHub.com/acme/app.git":        true,
		"github.com:acme/app.git":                  true,
		"https://gitlab.com/github.com/app.git":    false,
		"git@git.example.com:github.com.git":       false,
		"/srv/git/github.com/app.git":              false,
		"https://github.com.evil.example/app.git":  false,
	} {
		if got := onGitHub(addr); got != want {
			t.Errorf("onGitHub(%q) = %v, want %v", addr, got, want)
		}
	}
}

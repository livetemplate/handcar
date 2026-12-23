package execrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
)

// workspaceOf makes a folder holding the named repositories.
func workspaceOf(t *testing.T, names ...string) string {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.Rename(execruntest.GitRepo(t), filepath.Join(ws, n)); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

// The workspace is the folder holding the repository, found also from a linked
// worktree of it; from the folder itself it is that folder.
func TestWorkspace_Found(t *testing.T) {
	ctx := context.Background()
	ws := workspaceOf(t, "client", "app")
	tree := filepath.Join(ws, "app", ".worktrees", "feature")
	execruntest.Git(t, filepath.Join(ws, "app"), "worktree", "add", "-q", "-b", "feature", tree)
	for from, repo := range map[string]string{filepath.Join(ws, "app"): filepath.Join(ws, "app"), tree: tree, ws: ""} {
		got, r, err := FindWorkspace(ctx, from)
		if err != nil || got != ws || r != repo {
			t.Errorf("from %s: workspace %q repo %q err %v", from, got, r, err)
		}
	}
	execruntest.Git(t, filepath.Join(ws, "app"), "worktree", "add", "-q", "-b", "beside", filepath.Join(ws, "app-r-1"))
	if got := Repositories(ws); !slices.Equal(got, []string{"app", "client"}) {
		t.Errorf("repositories = %v: a linked worktree is not one", got)
	}
}

func TestPlanRepositories(t *testing.T) {
	plan := "# Plan\n\n## Repositories\n1. client\n2. `app/` (tested against)\n- client\n\n## Steps\n1. other\n"
	if got := planRepositories(plan); !slices.Equal(got, []string{"client", "app"}) {
		t.Errorf("got %v", got)
	}
}

const twoRepoPlan = "# Plan\n\nBoth change.\n\n## Repositories\n1. client\n2. app\n"

// toMultiApproval drives a workspace run to the page with its goal and plan.
func toMultiApproval(t *testing.T, plan, goal string) (*session, string) {
	t.Helper()
	ws := workspaceOf(t, "client", "app", "unrelated")
	s := &session{t: t, store: newStore(t), reviews: &fakeReviews{}, forge: &fakeForge{}, notes: &fakeNotifier{}}
	r, err := s.store.Create("", "fix both", Options{Workspace: ws, NoWatch: true, Size: SizeLarge})
	if err != nil {
		t.Fatal(err)
	}
	s.id = r.ID
	out, r, _ := s.call(false)
	if r.Stage != StagePlanDraft || r.Worktree != "" || !strings.Contains(out, "app, client, unrelated") {
		t.Fatalf("start: stage %q worktree %q\n%s", r.Stage, r.Worktree, out)
	}
	s.write(planFile, plan)
	if _, r, _ = s.call(true); r.Stage != StageGoalDraft {
		t.Fatalf("stage %q", r.Stage)
	}
	s.write(goalFile, goal)
	if _, r, _ = s.call(true); r.Stage != StageGoalReview {
		t.Fatalf("stage %q", r.Stage)
	}
	return s, ws
}

// Only the listed repositories get worktrees, side by side in the run's
// folder, so one reaches the other's copy by a relative path. Checks run from
// that folder, and a protected file is named from it. A later plan edit adds
// no repository.
func TestMultiRepo_WorktreesAndChecksFromTheRunFolder(t *testing.T) {
	goal := "## Done when\n- `test -f client/done.txt && test -f app/done.txt` exits 0.\n\n## Must stay true\n- `client/a.txt` stays as it is.\n"
	s, ws := toMultiApproval(t, twoRepoPlan, goal)
	s.approvePage(approvalFile)
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageBuild {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	root := filepath.Join(ws, "exec-"+r.ID)
	repos := r.Repos()
	if r.Root != root || r.Dir() != root || len(repos) != 2 || repos[0].Name != "client" || repos[1].Worktree != filepath.Join(root, "app") {
		t.Fatalf("run: root %q repos %+v", r.Root, repos)
	}
	for _, other := range []string{filepath.Join(root, "unrelated"), filepath.Join(ws, "unrelated-"+r.ID)} {
		if _, err := os.Stat(other); err == nil {
			t.Errorf("%s was made", other)
		}
	}
	if _, err := os.Stat(filepath.Join(repos[1].Worktree, "..", "client", "a.txt")); err != nil {
		t.Errorf("app cannot reach client's copy: %v", err)
	}
	if r.Locked["client/a.txt"] == "" {
		t.Errorf("locked = %v", r.Locked)
	}
	s.write(planFile, strings.Replace(twoRepoPlan, "2. app", "2. app\n3. unrelated", 1))
	for _, st := range repos {
		work(t, &Run{RepoState: *st}, "done.txt", "ok\n")
	}
	out, r, _ = s.call(true)
	if r.Stage != StageCodeReview || len(r.Repos()) != 2 || !strings.Contains(out, "ok") {
		t.Fatalf("stage %q repos %d\n%s", r.Stage, len(r.Repos()), out)
	}
}

// A name that is not a repository of the workspace sends the plan back.
func TestMultiRepo_UnknownNameIsRefused(t *testing.T) {
	ws := workspaceOf(t, "client", "app")
	for _, plan := range []string{"# Plan\n", "## Repositories\n1. ../../etc\n", "## Repositories\n1. nope\n"} {
		if listProblem(ws, plan) == "" {
			t.Errorf("accepted %q", plan)
		}
	}
}

// Under a go.work that lists only the reviewer's checkouts, a run folder gets
// its own, and a worktree of one gets GOWORK=off.
func TestGoWork_RunCopiesAreWhatGoBuilds(t *testing.T) {
	ws := t.TempDir()
	write := func(p, text string) {
		t.Helper()
		full := filepath.Join(ws, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "go 1.26\n\nuse (\n\t./app\n)\n")
	write("app/go.mod", "module ex/app\n\ngo 1.26\n")
	write("app-r-1/go.mod", "module ex/app\n\ngo 1.26\n")
	write("exec-r-1/app/go.mod", "module ex/app\n\ngo 1.26\n")
	if got := goEnv(filepath.Join(ws, "app-r-1")); len(got) != 1 || got[0] != "GOWORK=off" {
		t.Errorf("a worktree beside: %v", got)
	}
	if got := goEnv(filepath.Join(ws, "app")); got != nil {
		t.Errorf("a listed module: %v", got)
	}
	if err := writeGoWork(filepath.Join(ws, "exec-r-1"), []string{"app"}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(ws, "exec-r-1", "go.work")); !strings.Contains(string(data), "./app") || !strings.Contains(string(data), "go 1.26") {
		t.Errorf("go.work = %q", data)
	}
}

// toTwoCodeReviews takes a two-repository run to its first code review, each
// repository with a change and a remote of its own.
func toTwoCodeReviews(t *testing.T) (*session, *Run, []string) {
	t.Helper()
	goal := "## Done when\n- `test -f client/done.txt && test -f app/done.txt` exits 0.\n\n## Must stay true\n- The login works.\n"
	s, _ := toMultiApproval(t, twoRepoPlan, goal)
	s.approvePage(approvalFile)
	_, r, _ := s.call(true)
	var remotes []string
	for _, st := range r.Repos() {
		bare := filepath.Join(t.TempDir(), "origin.git")
		execruntest.Git(t, t.TempDir(), "init", "-q", "--bare", bare)
		execruntest.Git(t, st.Repo, "remote", "add", "origin", bare)
		execruntest.Git(t, st.Repo, "config", "user.name", "t")
		execruntest.Git(t, st.Repo, "config", "user.email", "t@example.com")
		work(t, &Run{RepoState: *st}, "done.txt", "ok\n")
		remotes = append(remotes, bare)
	}
	_, r, _ = s.call(true)
	if r.Stage != StageCodeReview {
		t.Fatalf("stage %q", r.Stage)
	}
	return s, r, remotes
}

// In the one review of several repositories, a changed protected file is asked
// about by its repository's name, and an approval holds it as it was seen.
func TestMultiRepo_ProtectedFileAskedAtCodeReview(t *testing.T) {
	goal := "## Done when\n- `test -f client/done.txt` exits 0.\n\n## Must stay true\n- `client/a.txt` stays as it is.\n"
	s, _ := toMultiApproval(t, twoRepoPlan, goal)
	s.approvePage(approvalFile)
	_, r, _ := s.call(true)
	client := &Run{RepoState: *r.Repos()[0]}
	work(t, client, "done.txt", "ok\n")
	work(t, client, "a.txt", "changed\n")
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || len(protectedIn(r)) != 1 || protectedIn(r)[0].File != "client/a.txt" {
		t.Fatalf("stage %q reason %q cards %+v\n%s", r.Stage, r.PausedReason, r.Brief, out)
	}
	s.answer(protectedIn(r)[0], briefFine)
	s.approve()
	if out, r, _ = s.call(true); r.Stage != StageCommit || changedLocked(r) != nil {
		t.Fatalf("answered: stage %q still changed %v\n%s", r.Stage, changedLocked(r), out)
	}
}

func (s *session) nothingPushed(r *Run, remotes []string, when string) {
	s.t.Helper()
	for _, bare := range remotes {
		if out := execruntest.Git(s.t, bare, "branch", "--list", r.Branch); out != "" {
			s.t.Fatalf("%s: pushed to %s", when, bare)
		}
	}
	if len(s.forge.prs) != 0 {
		s.t.Fatalf("%s: a pull request was opened", when)
	}
}

// One code review shows both repositories, with a commit answer for each;
// nothing is pushed until the one last review is approved, which then pushes
// both, opens both pull requests and links them.
func TestMultiRepo_NothingPushedUntilAllApproved(t *testing.T) {
	s, r, remotes := toTwoCodeReviews(t)
	if got := s.reviews.targets[len(s.reviews.targets)-1]; got != filepath.Join(s.store.Dir(s.id), reviewDir) {
		t.Fatalf("the review shows %s", got)
	}
	s.nothingPushed(r, remotes, "at the code review")
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage != StageCommit || !strings.Contains(out, "client") || !strings.Contains(out, "pr-app.md") {
		t.Fatalf("commit: stage %q\n%s", r.Stage, out)
	}
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "Add done to "+st.Name)
		s.write("pr-"+st.Name+".md", "Change "+st.Name+"\n\nWhy.\n")
	}
	_, r, _ = s.call(true)
	if r.Stage != StagePushReview {
		t.Fatalf("stage %q", r.Stage)
	}
	page := s.read(pushFile)
	for _, want := range []string{repoHeading("client"), repoHeading("app"), "Change client", "Change app", "+ok"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q on the last review:\n%s", want, page)
		}
	}
	s.nothingPushed(r, remotes, "while the last review is open")
	s.approve()
	out, r, err := s.call(true)
	if err != nil || r.Stage != StageDone || len(s.forge.prs) != 2 || len(s.forge.edits) != 2 {
		t.Fatalf("stage %q err %v prs %d\n%s", r.Stage, err, len(s.forge.prs), out)
	}
	for i, bare := range remotes {
		if execruntest.Git(t, bare, "rev-parse", r.Branch) != r.Repos()[i].Pushed || r.Repos()[i].Pushed == "" {
			t.Errorf("repository %d is not pushed", i)
		}
	}
	if !strings.Contains(s.forge.edits[0], "merged in this order") {
		t.Errorf("not linked: %q", s.forge.edits[0])
	}
}

// The second push fails after the first succeeded: a resume pushes only what
// is missing and does not ask again.
func TestMultiRepo_PartialPushResumes(t *testing.T) {
	s, r, remotes := toTwoCodeReviews(t)
	s.approve()
	_, r, _ = s.call(true)
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "x")
		s.write("pr-"+st.Name+".md", "T\n")
	}
	_, r, _ = s.call(true)
	if err := os.Rename(remotes[1], remotes[1]+".away"); err != nil {
		t.Fatal(err)
	}
	s.approve()
	var stop *StopError
	_, r, err := s.call(true)
	if !errors.As(err, &stop) || r.Stage != StagePushReview || r.Repos()[0].Pushed == "" || r.Repos()[1].Pushed != "" || r.Name != "client" {
		t.Fatalf("partial: stage %q err %v repos %+v", r.Stage, err, r.Repos())
	}
	if err := os.Rename(remotes[1]+".away", remotes[1]); err != nil {
		t.Fatal(err)
	}
	opens := s.reviews.opens
	if _, r, err = s.call(false); err != nil || r.Stage != StageDone || s.reviews.opens != opens || len(s.forge.prs) != 2 {
		t.Fatalf("resume: stage %q err %v prs %d", r.Stage, err, len(s.forge.prs))
	}
}

// A link where the run's folder or its go.work goes is not written through.
func TestMultiRepo_LinksAreNotWrittenThrough(t *testing.T) {
	ws, away := t.TempDir(), t.TempDir()
	if err := os.Symlink(away, filepath.Join(ws, "exec-r-1")); err != nil {
		t.Fatal(err)
	}
	if err := ownFolder(filepath.Join(ws, "exec-r-1")); err == nil {
		t.Error("a link was taken as the run's folder")
	}
	root := filepath.Join(ws, "run")
	if err := ownFolder(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app", "go.mod"), []byte("module a\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(away, "mine")
	if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "go.work")); err != nil {
		t.Fatal(err)
	}
	if err := writeGoWork(root, []string{"app"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("written through the link: %q", got)
	}
}

// What is saved keeps the repositories in their order, even from inside a call
// working on another one.
func TestMultiRepo_SaveKeepsTheOrder(t *testing.T) {
	s, r, _ := toTwoCodeReviews(t)
	if err := r.on(1, func() error {
		if r.Name != "app" {
			t.Fatalf("on(1) = %s", r.Name)
		}
		return r.on(1, func() error { return s.store.Save(r) })
	}); err != nil {
		t.Fatal(err)
	}
	if r.on(1, func() error { return s.store.Save(r) }) != nil {
		t.Fatal("save")
	}
	saved, err := s.store.Load(s.id)
	if err != nil || saved.Name != "client" || saved.More[0].Name != "app" || r.Name != "client" {
		t.Fatalf("saved %s, %s; in memory %s", saved.Name, saved.More[0].Name, r.Name)
	}
}

// A base merge in one repository, resolved to the branch's own files, is not
// "no repository has changed" (#374): the run goes on to its commit.
func TestMultiRepo_BaseMergeWithNoFileChange(t *testing.T) {
	s, r, remotes := toTwoCodeReviews(t)
	r.NoWatch = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.approve()
	_, r, _ = s.call(true)
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "x")
		s.write("pr-"+st.Name+".md", "T "+st.Name+"\n")
	}
	s.call(true)
	s.approve()
	_, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch {
		t.Fatalf("stage %q err %v", r.Stage, err)
	}
	infos := map[string]PRInfo{}
	for _, st := range r.Repos() {
		infos[st.Worktree] = PRInfo{State: "OPEN", Head: st.Pushed, Pending: true}
	}
	s.forge.byDir = infos
	app := &Run{RepoState: *r.Repos()[1]}
	tip := baseMovesOn(t, app, remotes[1], "done.txt")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageFix || r.Repos()[1].MergeTip != tip {
		t.Fatalf("stage %q tip %q err %v\n%s", r.Stage, r.Repos()[1].MergeTip, err, out)
	}
	dir := r.Repos()[1].Worktree
	execruntest.Git(t, dir, "checkout", "--ours", "--", "done.txt")
	execruntest.Git(t, dir, "add", "--", "done.txt")
	out, r, err = s.call(true)
	if r.Stage == StagePaused || strings.Contains(out, "no repository has changed") {
		t.Fatalf("the merge paused the run: %q\n%s", r.PausedReason, out)
	}
	// Whatever review the run asks for, it reaches the commit of the merge.
	for i := 0; i < 3 && r.Stage != StageCommit; i++ {
		s.approve()
		out, r, err = s.call(true)
	}
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit || !strings.Contains(out, "merge commit") {
		t.Fatalf("stage %q paused %q err %v\n%s", r.Stage, r.PausedReason, err, out)
	}
}

// Both pull requests open and quiet: the merges come one at a time, in order,
// and everything is cleaned up after the last. A bot's comment is answered in
// its own repository.
func TestMultiRepo_MergeOrderAndBotFix(t *testing.T) {
	s, r, remotes := toTwoCodeReviews(t)
	r.NoWatch = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.approve()
	_, r, _ = s.call(true)
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "x")
		s.write("pr-"+st.Name+".md", "T "+st.Name+"\n")
	}
	s.call(true)
	s.approve()
	_, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch {
		t.Fatalf("stage %q err %v", r.Stage, err)
	}
	heads := map[string]string{r.Repos()[0].Worktree: r.Repos()[0].Pushed, r.Repos()[1].Worktree: r.Repos()[1].Pushed}
	infos := map[string]PRInfo{}
	for dir, head := range heads {
		infos[dir] = PRInfo{State: "OPEN", Head: head}
	}
	app := r.Repos()[1].Worktree
	in := infos[app]
	in.Items = []PRItem{{Key: "c1", Author: "b[bot]", Bot: true, Body: "x"}}
	infos[app] = in
	s.forge.byDir = infos
	_, r, _ = s.call(true)
	if r.Stage != StageFix || r.Commented != 1 || !r.BotRound {
		t.Fatalf("stage %q commented %d", r.Stage, r.Commented)
	}
	work(t, &Run{RepoState: *r.Repos()[1]}, "done.txt", "ok again\n")
	commit(t, &Run{RepoState: *r.Repos()[1]}, "fix")
	out, r, _ := s.call(true)
	if r.Stage != StageWatch || execruntest.Git(t, remotes[1], "rev-parse", r.Branch) != r.Repos()[1].Pushed || r.Name != "client" {
		t.Fatalf("bot fix: stage %q\n%s", r.Stage, out)
	}
	in = infos[app]
	in.Head = r.Repos()[1].Pushed
	infos[app] = in
	for n, name := range []string{"client", "app"} {
		_, r, _ = s.call(true)
		if r.Stage != StageMerge {
			t.Fatalf("merge %d: stage %q", n, r.Stage)
		}
		if page := s.read("merge-" + name + ".md"); !strings.Contains(page, "T "+name) {
			t.Fatalf("merge %d is not %s:\n%s", n, name, page)
		}
		s.approvePage("merge-" + name + ".md")
		_, r, _ = s.call(true)
		if n == 0 && (r.Stage != StageWatch || !r.Repos()[0].Merged || r.Repos()[1].Merged) {
			t.Fatalf("after the first merge: stage %q", r.Stage)
		}
	}
	if r.Stage != StageDone || len(s.forge.merged) != 2 {
		t.Fatalf("stage %q merged %v", r.Stage, s.forge.merged)
	}
	if _, err := os.Stat(r.Root); !os.IsNotExist(err) {
		t.Errorf("the run folder stays: %v\n%s", err, s.out.String())
	}
}

// A reply drafted for one repository's pull request is posted only after it
// was on the approved page, and as the page had it.
func TestMultiRepo_ReplyIsOnThePage(t *testing.T) {
	s, r, _ := toTwoCodeReviews(t)
	r.NoWatch = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.approve()
	_, r, _ = s.call(true)
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "x")
		s.write("pr-"+st.Name+".md", "T "+st.Name+"\n")
	}
	s.call(true)
	s.approve()
	_, r, _ = s.call(true)
	infos := map[string]PRInfo{}
	for _, st := range r.Repos() {
		infos[st.Worktree] = PRInfo{State: "OPEN", Head: st.Pushed}
	}
	app := r.Repos()[1].Worktree
	in := infos[app]
	in.Items = []PRItem{{Key: "c1", Author: "sam", Body: "Why?"}}
	infos[app] = in
	s.forge.byDir = infos
	_, r, _ = s.call(true)
	s.write(repliesFile, "Because.\n")
	_, r, _ = s.call(true)
	if r.Stage != StagePushReview {
		t.Fatalf("stage %q", r.Stage)
	}
	page := s.read(pushFile)
	if !strings.Contains(page, replyHeading) || !strings.Contains(page, "Because.") || len(s.forge.comments) != 0 {
		t.Fatalf("the reply is not on the page:\n%s", page)
	}
	s.approve()
	s.write(repliesFile, "Something else entirely.\n")
	if _, r, _ = s.call(true); r.Stage != StageWatch || len(s.forge.comments) != 1 || s.forge.comments[0] != "Because." {
		t.Fatalf("stage %q posted %q", r.Stage, s.forge.comments)
	}
}

// A line that links one repository to another by a folder here is not let
// through to the review.
func TestMultiRepo_LeftoverLinkStops(t *testing.T) {
	goal := "## Done when\n- `true` exits 0.\n\n## Must stay true\n- It works.\n"
	s, ws := toMultiApproval(t, twoRepoPlan, goal)
	s.approvePage(approvalFile)
	_, r, _ := s.call(true)
	work(t, &Run{RepoState: *r.Repos()[1]}, "go.mod", "module app\n\nreplace lib => ../client\n")
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !strings.Contains(out, "app/go.mod: replace lib => ../client") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	for line, want := range map[string]bool{
		`"x": "file:../client"`:        true,
		`"x": "^1.2.0"`:                false,
		"const dir = \"" + ws + "/x\"": true,
		"see ../client for details":    false,
	} {
		if got := isLocalLink("package.json", line, ws); got != want {
			t.Errorf("%s = %v", line, got)
		}
	}
}

// A run whose work changed nothing stops for the reviewer rather than going
// round between the checks and the code review.
func TestMultiRepo_NothingChangedPauses(t *testing.T) {
	goal := "## Done when\n- `true` exits 0.\n\n## Must stay true\n- It works.\n"
	s, _ := toMultiApproval(t, twoRepoPlan, goal)
	s.approvePage(approvalFile)
	s.call(true)
	if _, r, _ := s.call(true); r.Stage != StagePaused || !strings.Contains(r.PausedReason, "no repository has changed") {
		t.Fatalf("stage %q %s", r.Stage, r.PausedReason)
	}
}

// A change to a repository whose pull request is merged is not sent: cleanup
// would delete the commits.
func TestMultiRepo_ChangeToAMergedRepoPauses(t *testing.T) {
	s, r, _ := toTwoCodeReviews(t)
	r.Stage, r.Merged, r.Handed = StageCheck, true, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, r, _ := s.call(false); r.Stage != StagePaused || !strings.Contains(r.PausedReason, "already merged") {
		t.Fatalf("stage %q %s", r.Stage, r.PausedReason)
	}
}

// A later repository's failing checks do not hold up the merge of the first,
// which is what they are waiting for.
func TestMultiRepo_LaterChecksDoNotBlockTheFirstMerge(t *testing.T) {
	s, r, _ := toTwoCodeReviews(t)
	r.Stage, r.Handed = StageWatch, false
	for i, st := range r.Repos() {
		st.PR = "https://github.com/a/b/pull/" + st.Name
		st.Pushed = execruntest.Git(t, st.Worktree, "rev-parse", "HEAD")
		_ = i
	}
	s.forge.byDir = map[string]PRInfo{
		r.Repos()[0].Worktree: {State: "OPEN", Head: r.Repos()[0].Pushed},
		r.Repos()[1].Worktree: {State: "OPEN", Head: r.Repos()[1].Pushed, Failing: []string{"build"}, Pending: true},
	}
	s.write("pr-client.md", "T\n")
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.call(false)
	if _, r, _ := s.call(true); r.Stage != StageMerge {
		t.Fatalf("stage %q", r.Stage)
	}
}

// A check that fails on the second pull request after the first merged asks
// nobody. The run waits for a release of the first that holds its change,
// says so on its page, and then has the agent update the dependency.
func TestMultiRepo_CheckFailsAfterAMerge(t *testing.T) {
	old := releasePoll
	releasePoll = 0
	t.Cleanup(func() { releasePoll = old })
	s, r, remotes := toTwoCodeReviews(t)
	r.Stage, r.Handed = StageWatch, false
	for i, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "Add done to "+st.Name)
		st.PR = "https://github.com/a/b/pull/7"
		st.Pushed = execruntest.Git(t, st.Worktree, "rev-parse", "HEAD")
		st.PushURL = remotes[i]
		execruntest.Git(t, st.Worktree, "push", "-q", remotes[i], "HEAD:refs/heads/"+r.Branch)
	}
	first, second := r.Repos()[0], r.Repos()[1]
	// The first is merged: its base branch holds the change, with no tag yet.
	first.Merged = true
	base := first.BaseBranch
	if base == "" {
		base = execruntest.Git(t, first.Repo, "rev-parse", "--abbrev-ref", "HEAD")
		first.BaseBranch = base
	}
	execruntest.Git(t, first.Worktree, "push", "-q", remotes[0], "HEAD:refs/heads/"+base)
	s.forge.byDir = map[string]PRInfo{
		first.Worktree:  {State: "MERGED", Head: first.Pushed},
		second.Worktree: {State: "OPEN", Head: second.Pushed, Failing: []string{"e2e"}},
	}
	s.quiet = 300 * time.Millisecond
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.call(false) // hands the watch to the agent
	// No release: the watch waits, and ends only when it has waited too long.
	out, r, _ := s.call(true)
	if r.Stage != StagePaused || !strings.Contains(out, "The run waits for a release of "+first.Name) || !strings.Contains(r.PausedReason, "No release of "+first.Name) {
		t.Fatalf("stage %q reason %q\n%s", r.Stage, r.PausedReason, out)
	}
	if n := len(s.reviews.asked); n != 0 && strings.Contains(s.reviews.asked[n-1].Steps[0].Prompt, "Update the dependency") {
		t.Error("the run still asks about the dependency")
	}
	// A tag on the merged change: the wait ends, and the agent is told what to require.
	execruntest.Git(t, remotes[0], "tag", "v1.2.0", first.Pushed)
	// The pause forgot the failing check, so the wait starts again by itself.
	r.Stage, r.PausedAt, r.PausedReason, r.Handed = StageWatch, "", "", false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.call(false)
	out, r, _ = s.call(true)
	if r.Stage != StageBuild || r.WaitRelease != nil || !slices.Contains(r.ReleasedFor, first.Name) {
		t.Fatalf("after the release: stage %q wait %+v\n%s", r.Stage, r.WaitRelease, out)
	}
	for _, want := range []string{first.Name + " v1.2.0 is released", "Make " + second.Name + " require that release"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
}

// A run of two repositories that is reviewed before the merge: both are pushed
// and their pull requests opened ready with no review, one review of both opens before the
// first merge, and the second merge follows with no page of its own.
func TestMultiRepo_GoesOnToOneReviewBeforeTheFirstMerge(t *testing.T) {
	s, r, remotes := toTwoCodeReviews(t)
	r.ReviewAt, r.NoWatch, r.Handed = ReviewBeforeMerge, false, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	opens := s.reviews.opens
	out, r, _ := s.call(false)
	if r.Stage != StageCommit || !strings.Contains(out, "the run goes on in client, app") {
		t.Fatalf("code review: stage %q\n%s", r.Stage, out)
	}
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "Add done to "+st.Name)
		s.write("pr-"+st.Name+".md", "Change "+st.Name+"\n\nWhy.\n")
	}
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || len(s.forge.prs) != 2 || s.reviews.opens != opens {
		t.Fatalf("push: stage %q pull requests %d reviews %d (were %d) err %v\n%s", r.Stage, len(s.forge.prs), s.reviews.opens, opens, err, out)
	}
	infos := map[string]PRInfo{}
	for i, st := range r.Repos() {
		if execruntest.Git(t, remotes[i], "rev-parse", r.Branch) != st.Pushed || st.Reviewed != st.Base {
			t.Fatalf("%s: pushed %q reviewed %q base %q", st.Name, st.Pushed, st.Reviewed, st.Base)
		}
		infos[st.Worktree] = PRInfo{State: "OPEN", Head: st.Pushed}
	}
	s.forge.byDir = infos
	out, r, _ = s.call(true)
	if r.Stage != StageMerge || s.reviews.opens != opens+1 || HeaderFor(r).Title != "Review before the merge" {
		t.Fatalf("no review before the merge: stage %q reviews %d title %q\n%s", r.Stage, s.reviews.opens, HeaderFor(r).Title, out)
	}
	if got := s.reviews.targets[len(s.reviews.targets)-1]; got != filepath.Join(s.store.Dir(s.id), reviewDir) {
		t.Fatalf("the review before the merge shows %s, not both repositories", got)
	}
	if !strings.Contains(r.SendCard, "Repository client") || !strings.Contains(r.SendCard, "Repository app") || !strings.Contains(r.SendCard, "Add done to app") {
		t.Errorf("the card does not list both:\n%s", r.SendCard)
	}
	s.approve()
	out, r, _ = s.call(true)
	if r.Stage != StageWatch || !r.Repos()[0].Merged || r.Repos()[1].Merged || s.forge.readied != 0 {
		t.Fatalf("first merge: stage %q readied %d\n%s", r.Stage, s.forge.readied, out)
	}
	out, r, _ = s.call(true)
	if r.Stage != StageDone || len(s.forge.merged) != 2 || s.reviews.opens != opens+1 || !strings.Contains(out, "Merging app as you approved it") {
		t.Fatalf("second merge: stage %q merged %v reviews %d\n%s", r.Stage, s.forge.merged, s.reviews.opens, out)
	}
}

// A CI file changed in one of several repositories is a high card, though its
// path starts with the repository's name in the one review: the run does not
// go on past it.
func TestMultiRepo_CIChangeStopsARunThatGoesOn(t *testing.T) {
	s, r, remotes := toTwoCodeReviews(t)
	work(t, &Run{RepoState: *r.Repos()[1]}, ".github/workflows/ci.yml", "on: push\n")
	r.ReviewAt, r.NoWatch, r.Handed = ReviewBeforeMerge, false, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	out, r, _ := s.call(false)
	found := false
	for _, c := range r.Brief {
		found = found || (c.Rule == "CI or hook change" && c.File == "app/.github/workflows/ci.yml")
	}
	if r.Stage != StageCodeReview || !found || strings.Contains(out, "the run goes on") {
		t.Fatalf("stage %q, CI card %v\n%s", r.Stage, found, out)
	}
	s.nothingPushed(r, remotes, "with a CI change nobody reviewed")
}

// The merge approved at the one review is for the tree and the pull request
// text it showed: another text, or another tree, is not that merge.
func TestMergeApproval_IsForTheTreeAndTheText(t *testing.T) {
	text := "Title\n\nBody.\n\n" + together + "\n- a\n- b\n"
	seen := mergeApproval("t1", text)
	if seen != mergeApproval("t1", text+"\n") {
		t.Error("a trailing line break reads as another text")
	}
	for name, other := range map[string]string{
		"another body":           mergeApproval("t1", strings.Replace(text, "Body.", "Another body.", 1)),
		"text added to the list": mergeApproval("t1", text+"- and a line nobody saw\n"),
		"another tree":           mergeApproval("t2", text),
	} {
		if other == seen {
			t.Errorf("%s reads as the approved merge", name)
		}
	}
}

// A round of a run that goes on is pushed with "Commit and push" taken by the
// run itself. A reply written into the pull request text is not posted then:
// nobody read it.
func TestMultiRepo_ARoundThatGoesOnPostsNoReplyFromTheText(t *testing.T) {
	s, r, _ := toTwoCodeReviews(t)
	r.ReviewAt, r.NoWatch, r.Handed = ReviewBeforeMerge, false, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	_, r, _ = s.call(false)
	for _, st := range r.Repos() {
		commit(t, &Run{RepoState: *st}, "Add done to "+st.Name)
		s.write("pr-"+st.Name+".md", "Change "+st.Name+"\n\nWhy.\n")
	}
	if _, r, _ = s.call(true); r.Stage != StageWatch {
		t.Fatalf("first push: stage %q", r.Stage)
	}
	// A round on app, with its commit message and a text that carries a reply.
	app := r.Repos()[1]
	work(t, &Run{RepoState: *app}, "done.txt", "ok again\n")
	s.write("commit-app.txt", "Say ok again\n")
	s.write("pr-app.md", "Change app\n\nWhy.\n\n"+replyHeading+"\n\nA reply nobody read.\n")
	r.Stage, r.Handed = StageCodeReview, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	opens := s.reviews.opens
	out, r, err := s.call(false)
	if r.Stage != StageWatch || s.reviews.opens != opens || r.Repos()[1].Pushed == app.Pushed {
		t.Fatalf("the round: stage %q reviews %d (were %d) err %v\n%s", r.Stage, s.reviews.opens, opens, err, out)
	}
	if len(s.forge.comments) != 0 {
		t.Errorf("a reply nobody read was posted: %q", s.forge.comments)
	}
	if last := s.forge.edits[len(s.forge.edits)-1]; strings.Contains(last, "A reply nobody read") {
		t.Errorf("the pull request text carries the reply: %q", last)
	}
}

// A push after the one review brings the review back for what is new, and
// only then is that repository merged.
func TestMultiRepo_APushAfterTheReviewIsReviewedBeforeItsMerge(t *testing.T) {
	r := &Run{ReviewAt: ReviewBeforeMerge, M4: true, RepoState: RepoState{Name: "client", PR: "u1", Merged: true, Pushed: "c1", Reviewed: "c1"},
		More: []*RepoState{{Name: "app", PR: "u2", Pushed: "c2", Reviewed: "c2", MergeTree: "t2", SeenTree: "t2"}}}
	if r.anyUnseen() {
		t.Fatal("everything was reviewed")
	}
	r.More[0].sent("c3", "origin", false)
	if !r.anyUnseen() || r.More[0].MergeTree != "" {
		t.Errorf("an unseen push keeps the merge's approval: %+v", r.More[0])
	}
}

// The wait for a release ends when the check it waits on passes: the run goes
// on to the merge, and no dependency task is made up.
func TestMultiRepo_ReleaseWaitEndsWhenTheCheckPasses(t *testing.T) {
	s, r, _ := toTwoCodeReviews(t)
	r.Stage, r.Handed = StageWatch, false
	for _, st := range r.Repos() {
		st.PR = "https://github.com/a/b/pull/7"
		st.Pushed = execruntest.Git(t, st.Worktree, "rev-parse", "HEAD")
	}
	first, second := r.Repos()[0], r.Repos()[1]
	first.Merged = true
	r.WaitRelease = &ReleaseWait{Repo: second.Name, PR: second.PR, Merged: []string{first.Name}, Checks: []string{"e2e"}}
	s.forge.byDir = map[string]PRInfo{
		first.Worktree:  {State: "MERGED", Head: first.Pushed},
		second.Worktree: {State: "OPEN", Head: second.Pushed},
	}
	s.write("pr-app.md", "T\n")
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	old := releasePoll
	releasePoll = time.Hour // the remote is not asked in this test
	t.Cleanup(func() { releasePoll = old })
	s.call(false)
	out, r, _ := s.call(true)
	if r.Stage != StageMerge || r.WaitRelease != nil || r.Notes != nil {
		t.Fatalf("stage %q wait %+v notes %v\n%s", r.Stage, r.WaitRelease, r.Notes, out)
	}
}

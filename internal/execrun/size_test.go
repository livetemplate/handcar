package execrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
)

// smallFacts is a size file of a small task, with set's fields over it; nil
// takes a field out.
func smallFacts(t *testing.T, set map[string]any) string {
	t.Helper()
	f := map[string]any{"repository": "app", "fixes": 1, "code_files": 1, "code_lines": 20, "touches": []string{},
		"design_open": false, "unsure": false, "why": "the login gives up after one try",
		"done": []string{"`test -f done.txt` exits 0.", "The login retries once."}, "must": []string{"`a.txt` stays as it is."}}
	for k, v := range set {
		if v == nil {
			delete(f, k)
		} else {
			f[k] = v
		}
	}
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// commitAll commits files in repo.
func commitAll(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		work(t, &Run{RepoState: RepoState{Worktree: repo}}, name, text)
	}
	execruntest.Git(t, repo, "add", "-A")
	execruntest.Git(t, repo, "commit", "-q", "-m", "files")
}

// newSized is a run handcar sizes, in a repository that holds files, where the
// user let `test -f done.txt` run before.
func newSized(t *testing.T, o Options, files map[string]string) *session {
	t.Helper()
	repo := execruntest.GitRepo(t)
	if files != nil {
		commitAll(t, repo, files)
	}
	s := &session{t: t, store: newStore(t), reviews: &fakeReviews{}, forge: &fakeForge{}, notes: &fakeNotifier{}, lib: t.TempDir()}
	if o.Review == "" {
		o.Review = ReviewBeforeMerge // the default outside these tests (main_test.go)
	}
	r, err := s.store.Create(repo, "fix the login", o)
	if err != nil {
		t.Fatal(err)
	}
	s.id = r.ID
	s.keep(repo, RepoSettings{Checks: []string{"test -f done.txt"}})
	return s
}

// keep is what earlier runs kept for the repository at repo.
func (s *session) keep(repo string, kept RepoSettings) {
	s.t.Helper()
	if err := saveLibJSON(s.lib, repoSettingsFile, map[string]RepoSettings{repoKey(context.Background(), repo): kept}); err != nil {
		s.t.Fatal(err)
	}
}

// toSmallBuild takes a sized run to its build, with a remote to push to.
func toSmallBuild(t *testing.T, o Options, files map[string]string, facts map[string]any) (*session, *Run, string) {
	t.Helper()
	s := newSized(t, o, files)
	r, _ := s.store.Load(s.id)
	bare := origin(t, r)
	s.keep(r.Repo, RepoSettings{Checks: []string{"test -f done.txt"}})
	if out, r, err := s.call(false); !errors.Is(err, ErrHandedOff) || r.Stage != StageSize || !strings.Contains(out, "DO     size") {
		t.Fatalf("size task: stage %q err %v\n%s", r.Stage, err, out)
	}
	s.write(sizeFile, smallFacts(t, facts))
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageBuild || r.Size != SizeSmall || s.reviews.opens != 0 {
		t.Fatalf("after the size: stage %q size %q err %v opens %d\n%s", r.Stage, r.Size, err, s.reviews.opens, out)
	}
	return s, r, bare
}

// A small task goes from the size straight to the build. handcar writes the
// goal, and what earlier runs here kept still holds.
func TestSize_SmallHasNoPage(t *testing.T) {
	s := newSized(t, Options{}, map[string]string{"compose.yaml": "services: {}\n"})
	r, _ := s.store.Load(s.id)
	s.keep(r.Repo, RepoSettings{Checks: []string{"test -f done.txt"}, Rules: []HouseRule{{Rule: "Build with care", When: whenBuild}}})
	out, r, _ := s.call(false)
	if r.Stage != StageSize || !strings.Contains(out, "at most 2 fixes, 5 code files and 300 lines") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	s.write(sizeFile, smallFacts(t, nil))
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageBuild || s.reviews.opens != 0 {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	for _, want := range []string{"SIZE   small: 1 fix, about 20 lines in 1 code file. No goal or plan page.", "Done when: `test -f done.txt` exits 0. The login retries once.",
		"handcar runs: test -f done.txt\n", "You are asked here before the merge.", "GOAL   written from the task; 1 check(s)", "no person approved it", "what the SIZE lines above say", "Build with care"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "GOAL   approved") || strings.Contains(out, "The goal the reviewer approved") {
		t.Errorf("a goal nobody approved is called approved:\n%s", out)
	}
	if r.SizeBy != sizeByHandcar || r.SizeWhy == "" || !r.NoPlan || r.PlanFirst || !r.GoalFromTask || r.SkipChecks || r.Stack != "" || r.Worktree == "" {
		t.Errorf("run = %+v", r)
	}
	goal := s.read(goalFile)
	if hashBytes([]byte(goal)) != r.GoalHash || goalProblems(goal) != nil || r.Locked["a.txt"] == "" {
		t.Errorf("the goal is not in use as written:\n%s", goal)
	}
	// A goal changed by the agent stops the run, and the pause does not say
	// that the user approved it.
	s.write(goalFile, goal+"\n")
	if out, r, _ = s.call(true); r.Stage != StagePaused || !strings.Contains(r.PausedReason, "after handcar wrote it from the task") {
		t.Errorf("a changed goal: stage %q reason %q\n%s", r.Stage, r.PausedReason, out)
	}
}

// Headless there is no chat: the lines name the run's page and a command. A
// size the user set and the agent could not write says so, with no blame on
// the task.
func TestSize_StopTexts(t *testing.T) {
	var out strings.Builder
	d := Deps{Store: newStore(t), Out: &out}
	r := &Run{ID: "r-1", Size: SizeSmall, SizeBy: sizeByUser, resume: "handcar exec resume r-1"}
	if err := os.MkdirAll(d.Store.Dir(r.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	d.saySmall(r, sizeFacts{}, Goal{}, "")
	if got := out.String(); !strings.Contains(got, "You are asked on the run's page before the merge. For a plan first, run `handcar exec size r-1 large`.") || strings.Contains(got, "here") {
		t.Errorf("headless:\n%s", got)
	}
	if _, err := d.cannotBeSmall(r, "it is big."); err == nil || !strings.Contains(err.Error(), "it is big. To plan it first, run `handcar exec size r-1 large`, then `handcar exec resume r-1`.") {
		t.Errorf("headless stop: %v", err)
	}

	s := newSized(t, Options{Size: SizeSmall}, nil)
	s.call(false)
	s.write(sizeFile, smallFacts(t, map[string]any{"done": []string{}}))
	s.call(true)
	_, r, err := s.call(true)
	var stop *StopError
	if !errors.As(err, &stop) || !strings.HasPrefix(stop.Reason, "The agent could not write the size of this task") || strings.Contains(stop.Reason, "..") || strings.Contains(stop.Reason, "cannot be") || len(r.SentBack) != 0 {
		t.Fatalf("a bad file: %v", err)
	}
	s.call(false)
	s.write(sizeFile, smallFacts(t, nil))
	if out, r, _ := s.call(true); r.Stage != StageBuild {
		t.Errorf("tried again: stage %q\n%s", r.Stage, out)
	}
}

// Every limit holds at its edge, and one past it is large.
func TestSize_Limits(t *testing.T) {
	facts := func(set map[string]any) sizeFacts {
		var f sizeFacts
		if err := json.Unmarshal([]byte(smallFacts(t, set)), &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	if big := facts(map[string]any{"fixes": 2, "code_files": 5, "code_lines": 300}).tooBig(); big != nil {
		t.Errorf("at every limit: %v", big)
	}
	for name, set := range map[string]map[string]any{
		"fixes": {"fixes": 3}, "files": {"code_files": 6}, "lines": {"code_lines": 301}, "design": {"design_open": true},
		"user": {"touches": []string{"user"}}, "api": {"touches": []string{"api"}}, "data": {"touches": []string{"data"}},
		"security": {"touches": []string{"security"}}, "dependency": {"touches": []string{"dependency"}},
	} {
		if big := facts(set).tooBig(); len(big) != 1 {
			t.Errorf("%s: %v, want one reason", name, big)
		}
	}
}

// TestSize_UnsureIsLarge: a fact that is missing or unsure makes the change
// large, and it then opens the goal and plan as before. A file that cannot be
// used goes back once.
func TestSize_UnsureIsLarge(t *testing.T) {
	for name, tc := range map[string]struct {
		facts    string
		sentBack bool
	}{
		"unsure":           {smallFacts(t, map[string]any{"unsure": true}), false},
		"two repositories": {smallFacts(t, map[string]any{"repository": "app, client"}), false},
		"no repository":    {smallFacts(t, map[string]any{"repository": ""}), false},
		"a missing fact":   {smallFacts(t, map[string]any{"unsure": nil}), true},
		"missing touches":  {smallFacts(t, map[string]any{"touches": nil}), true},
		"unknown touch":    {smallFacts(t, map[string]any{"touches": []string{"looks"}}), true},
		"no done line":     {smallFacts(t, map[string]any{"done": []string{" "}}), true},
		"another folder":   {smallFacts(t, map[string]any{"repository": "lib"}), true},
		"not JSON":         {"it is small", true},
		"no file":          {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSized(t, Options{}, nil)
			s.call(false)
			if tc.facts != "" {
				s.write(sizeFile, tc.facts)
			}
			out, r, _ := s.call(true)
			if tc.sentBack {
				if r.Stage != StageSize || !strings.Contains(out, "The last attempt was not accepted") {
					t.Fatalf("first try: stage %q\n%s", r.Stage, out)
				}
				out, r, _ = s.call(true)
			}
			if r.Stage != StagePlanDraft || r.Size != SizeLarge || r.SizeBy != sizeByHandcar || r.SizeWhy == "" || !strings.Contains(out, "SIZE   large: ") || !strings.Contains(out, "DO     plan-draft") {
				t.Fatalf("stage %q size %q by %q why %q\n%s", r.Stage, r.Size, r.SizeBy, r.SizeWhy, out)
			}
			if len(r.SentBack) != 0 || len(r.Findings) != 0 {
				t.Errorf("left for the plan page: %v %v", r.SentBack, r.Findings)
			}
		})
	}
}

// TestSize_LargeKeepsGoalAndPlan: a task the user calls large, or starts with
// its own plan or none, is not sized.
func TestSize_LargeKeepsGoalAndPlan(t *testing.T) {
	plan := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(plan, []byte(samplePlan), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		o    Options
		want Stage
	}{
		"--size large": {Options{Size: SizeLarge}, StagePlanDraft},
		"--plan":       {Options{Plan: plan}, StagePlanDraft},
		"--no-plan":    {Options{NoPlan: true}, StageGoalDraft},
	} {
		s := newSized(t, tc.o, nil)
		if out, r, err := s.call(false); !errors.Is(err, ErrHandedOff) || r.Stage != tc.want || r.small() || strings.Contains(out, "SIZE ") {
			t.Errorf("%s: stage %q err %v\n%s", name, r.Stage, err, out)
		}
	}
	// And a run handcar cannot take to a merge is large with no task for it.
	for name, o := range map[string]Options{"--review before-push": {Review: ReviewBeforePush}, "--no-watch": {NoWatch: true}} {
		s := newSized(t, o, nil)
		if out, r, _ := s.call(false); r.Stage != StagePlanDraft || r.Size != SizeLarge || strings.Contains(out, "DO     size") {
			t.Errorf("%s: stage %q size %q\n%s", name, r.Stage, r.Size, out)
		}
	}
	s := newSized(t, Options{}, nil)
	s.forge.notHost = true // the change is sent as a pushed branch
	if out, r, _ := s.call(false); r.Stage != StagePlanDraft || r.Size != SizeLarge {
		t.Errorf("a pushed branch: stage %q size %q\n%s", r.Stage, r.Size, out)
	}
}

// TestSize_ReviewerWins: the user's word beats the limits, both ways, and a
// size they cannot have stops the run in place of changing it.
func TestSize_ReviewerWins(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{Size: SizeSmall, AskNothing: true}, nil, map[string]any{"fixes": 9, "code_lines": 2000, "unsure": true, "touches": nil})
	if r.SizeBy != sizeByUser || !r.AskNothing {
		t.Errorf("run = %+v", r)
	}
	// The user's word made it large: nothing makes it small again.
	r.Size, r.Stage, r.Handed = SizeLarge, StageSize, false
	r.PlanFirst, r.NoPlan = true, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, _ := s.call(false); r.Stage != StagePlanDraft || r.Size != SizeLarge || r.SizeBy != sizeByUser {
		t.Errorf("stage %q size %q by %q\n%s", r.Stage, r.Size, r.SizeBy, out)
	}
	for name, o := range map[string]Options{"--review before-push": {Size: SizeSmall, Review: ReviewBeforePush}, "--no-watch": {Size: SizeSmall, NoWatch: true}} {
		s := newSized(t, o, nil)
		_, r, err := s.call(false)
		var stop *StopError
		if !errors.As(err, &stop) || r.Stage != StageSize || r.Size != SizeSmall || !strings.Contains(stop.Reason, "exec size "+s.id+" large") {
			t.Errorf("%s: stage %q size %q err %v", name, r.Stage, r.Size, err)
		}
	}
}

// In a folder of several repositories the agent names the one, and only that
// one gets a worktree.
func TestSize_WorkspaceTakesTheOneRepository(t *testing.T) {
	ws := workspaceOf(t, "app", "client")
	s := newSized(t, Options{Workspace: ws}, nil)
	r, _ := s.store.Load(s.id)
	r.Repo = ""
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := s.call(false); !strings.Contains(out, "app, client") {
		t.Fatalf("the task does not name the repositories:\n%s", out)
	}
	s.write(sizeFile, smallFacts(t, map[string]any{"repository": "client", "done": []string{"The login retries once."}}))
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || r.Workspace != "" || r.Repo != filepath.Join(ws, "client") || r.Worktree != WorktreePath(r.Repo, r.ID) || r.multi() {
		t.Fatalf("stage %q repo %q worktree %q\n%s", r.Stage, r.Repo, r.Worktree, out)
	}
	if !strings.Contains(out, "handcar runs: no command, so you are asked before the push.") {
		t.Errorf("a goal with no command is not said:\n%s", out)
	}
}

// Work taken over from a branch with commits of its own cannot be small: the
// run would tell the agent to undo them. Uncommitted work can.
func TestSize_AdoptedCommits(t *testing.T) {
	for _, own := range []bool{false, true} {
		s := newSized(t, Options{Size: SizeSmall}, nil)
		r, _ := s.store.Load(s.id)
		wt := filepath.Join(filepath.Dir(r.Repo), "mine")
		execruntest.Git(t, r.Repo, "worktree", "add", "-q", "-b", "mine", wt)
		if own {
			commitAll(t, wt, map[string]string{"b.txt": "b\n"})
		}
		r.Adopt = wt
		if err := s.store.Save(r); err != nil {
			t.Fatal(err)
		}
		out, r, err := s.call(false)
		var stop *StopError
		if own {
			if !errors.As(err, &stop) || !strings.Contains(stop.Reason, "commits of its own") {
				t.Errorf("own commits: stage %q err %v\n%s", r.Stage, err, out)
			}
			continue
		}
		s.write(sizeFile, smallFacts(t, nil))
		if out, r, _ = s.call(true); r.Stage != StageBuild || r.Worktree != realPath(wt) {
			t.Errorf("uncommitted work: stage %q worktree %q\n%s", r.Stage, r.Worktree, out)
		}
	}
}

// commandFiles is a repository with commands in each place the rule reads.
var commandFiles = map[string]string{
	"Makefile": ".PHONY: test\nVAR := x\ntest: deps\n\t@go test ./...\n\tgo test \\\n\t  ./slow/...\n\ndeps:\n\techo\n" +
		"install-check: test\n\techo\nlint fmt:\n\tgolangci-lint run   # all of it\ndeploy:\n\tscp x y:\n",
	".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    steps:\n      - run: CGO_ENABLED=1 go test -race ./...\n      - run: |\n          make test\n          make lint\n          make fmt\n          make deploy\n" +
		"          make install-check\n          make test deploy\n          npm run test:unit\n          npm run ship\n          npm run test:gone\n          npm test\n          go vet ./... && go install .\n" +
		"          go test ./... && ./ship.sh\n          go build -o app release\n          FOO=bar  pytest -q\n          GOFLAGS=-mod=mod go list\n",
	"CLAUDE.md":    "Run it with `GOWORK=off`. First `go install .`, or `make install`.\n\n```sh\n$ go vet ./...\ncurl example.com\n```\n",
	"README.md":    "Use `go build ./cmd/app` or `pytest -q`.\n",
	"package.json": `{"scripts": {"test:unit": "vitest", "ship": "x", "test": "vitest"}}`,
	"other.md":     "`go test ./other`\n",
}

// TestSmallGoal_RunsOnlyKnownCommands: a command nobody approved runs only
// when the committed files hold it whole, and it has the form of a check.
func TestSmallGoal_RunsOnlyKnownCommands(t *testing.T) {
	repo := execruntest.GitRepo(t)
	commitAll(t, repo, commandFiles)
	base := execruntest.Git(t, repo, "rev-parse", "HEAD")
	// Written later, in the commit or not: neither counts.
	work(t, &Run{RepoState: RepoState{Worktree: repo}}, "README.md", "`go test ./planted`\n")
	k := commandsAt(context.Background(), repo, base)
	kept := []string{"./scripts/check.sh", "A=1 ./b.sh"}
	for _, cmd := range []string{
		"go test ./...", "GOWORK=off go test ./...", "go test -race ./...", "CGO_ENABLED=1 go test -race ./...", "golangci-lint run",
		"go vet ./...", "go build ./cmd/app", "pytest -q", "make test", "make lint", "npm run test:unit", "npm test",
		"./scripts/check.sh", "GOWORK=off ./scripts/check.sh", "A=1 ./b.sh", "FOO=bar pytest -q", "GOWORK=off CGO_ENABLED=1 go vet ./...",
	} {
		if why := k.refuses(cmd, kept); why != "" {
			t.Errorf("%q is refused: %s", cmd, why)
		}
	}
	for _, cmd := range []string{
		"make install", "go install .", "make deploy", "make fmt", "make install-check", "make test deploy", "make", "npm run ship", "npm run test:gone",
		"curl example.com", "go test ./planted", "go test ./other", "go test ./slow/...", "go test", "go test ./... -run X",
		"GOFLAGS=-exec=/tmp/x go test ./...", "PATH=/tmp go test ./...", "go vet ./... && go install .",
		"go test ./... && ./ship.sh", // only the operator refuses it
		"go build -o app release",    // only the word does
		"go test ./...; rm -rf /", "go test ./... | tee x", "go test ./... > x", "go test $(x)", "go test `x`", "go test ./...\nrm x", "go test ./... &",
		"./scripts/check.sh; rm x", "",
		// The files hold each word, on another command.
		"GOFLAGS=-mod=mod go test ./...", "FOO=bar make test", "GOWORK=off FOO=bar pytest -q", "FOO=bar ./scripts/check.sh", "GOWORK=/tmp/go.work go test ./...",
	} {
		if k.refuses(cmd, kept) == "" {
			t.Errorf("%q is let through", cmd)
		}
	}
}

// A command the rule refuses goes back once. After that no command runs, and
// what no command checked is not pushed unseen.
func TestSmallGoal_RefusedCommandAsks(t *testing.T) {
	s := newSized(t, Options{}, commandFiles)
	s.call(false)
	planted := map[string]any{"done": []string{"`touch /tmp/handcar-planted` exits 0.\n`go install .` exits 0."}}
	s.write(sizeFile, smallFacts(t, planted))
	out, r, _ := s.call(true)
	if r.Stage != StageSize || !strings.Contains(out, "handcar cannot run `touch /tmp/handcar-planted`") || r.Worktree == "" {
		t.Fatalf("first try: stage %q\n%s", r.Stage, out)
	}
	out, r, _ = s.call(true)
	if r.Stage != StageBuild || !r.SkipChecks || !strings.Contains(out, "no command will be run") || !strings.Contains(out, "you are asked before the push. It cannot run `touch /tmp/handcar-planted`: it is not a whole command") {
		t.Fatalf("second try: stage %q skip %v\n%s", r.Stage, r.SkipChecks, out)
	}
	work(t, r, "login.go", "package login\n")
	if out, r, _ = s.call(true); r.Stage != StageCodeReview || r.ChatAsk == nil || s.reviews.opens != 0 || !strings.Contains(out, "No command checked this work.") {
		t.Fatalf("stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
	// "Run nothing", kept from an earlier run here, holds with no task sent back.
	s = newSized(t, Options{}, nil)
	r, _ = s.store.Load(s.id)
	s.keep(r.Repo, RepoSettings{NoChecks: true, Stack: "make dev"})
	s.call(false)
	s.write(sizeFile, smallFacts(t, planted))
	if out, r, _ = s.call(true); r.Stage != StageBuild || !r.SkipChecks || r.Stack != "make dev" {
		t.Errorf("kept answers: stage %q skip %v stack %q\n%s", r.Stage, r.SkipChecks, r.Stack, out)
	}
}

// lines is n different lines that each start with word.
func lines(word string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "// %s %d\n", word, i)
	}
	return b.String()
}

// A small change that stayed small is pushed with no page.
func TestSmallRun_NoPageBeforeThePush(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{}, nil, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	// As run r-010a noted them: with no kind, and as a design.
	s.write(decisionsFile, "- [high] The login keeps one try; not three. login.go:1\n")
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || r.Size != SizeSmall {
		t.Fatalf("a high decision with no kind: stage %q size %q\n%s", r.Stage, r.Size, out)
	}
	s, r, _ = toSmallBuild(t, Options{}, nil, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	if out, r, _ = s.call(true); r.Stage != StageCommit || r.Size != SizeSmall || r.SizeGrew != "" || s.reviews.opens != 0 {
		t.Fatalf("stage %q size %q opens %d\n%s", r.Stage, r.Size, s.reviews.opens, out)
	}
}

// TestSmallRun_GrownOpensReview: a finished change that is past a limit
// becomes large, and the reviewer sees its code before the push. When the user
// set the size it stays small, and the run says what it became.
func TestSmallRun_GrownOpensReview(t *testing.T) {
	grow := func(s *session, r *Run) {
		work(t, r, "done.txt", "ok\n")
		work(t, r, "login.go", "package login\n"+lines("grown", smallLines))
	}
	s, r, _ := toSmallBuild(t, Options{}, nil, nil)
	grow(s, r)
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || s.reviews.opens != 1 || r.Size != SizeLarge || r.SizeBy != sizeByHandcar || !strings.Contains(r.SizeGrew, "lines of code") || !strings.Contains(out, "CODE   This change is not small") {
		t.Fatalf("stage %q size %q grew %q opens %d\n%s", r.Stage, r.Size, r.SizeGrew, s.reviews.opens, out)
	}
	// Opened again, it is still to be seen.
	r.Handed, r.ReviewStore = false, ""
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, _ = s.call(false); r.Stage != StageCodeReview || s.reviews.opens != 2 {
		t.Fatalf("again: stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
	s.approve()
	if out, r := s.next(); r.Stage != StageCommit || r.grownUnseen() != "" {
		t.Fatalf("approved: stage %q grew %q\n%s", r.Stage, r.SizeGrew, out)
	}

	s, r, _ = toSmallBuild(t, Options{Size: SizeSmall}, nil, nil)
	grow(s, r)
	if out, r, _ = s.call(true); r.Stage != StageCommit || r.Size != SizeSmall || r.SizeGrew == "" || !strings.Contains(out, "It stays small, as you said") {
		t.Fatalf("set by the user: stage %q size %q grew %q\n%s", r.Stage, r.Size, r.SizeGrew, out)
	}

	// What the agent noted for a user, an API or stored data makes it large too.
	s, r, _ = toSmallBuild(t, Options{}, nil, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	s.write(decisionsFile, "- [high data] The tries are kept in a file; not in memory. login.go:1\n")
	if out, r, _ = s.call(true); r.Stage != StageCodeReview || r.Size != SizeLarge || r.SizeGrew != touchWords["data"] {
		t.Fatalf("a data decision: stage %q size %q grew %q\n%s", r.Stage, r.Size, r.SizeGrew, out)
	}
}

// A bot's fix is pushed between the code review and the merge, so the change
// is counted again there.
func TestSmallRun_BotFixGrows(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{}, nil, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	s.call(true)
	commit(t, r, "Retry the login once")
	s.write(prFile, "Retry the login once\n\nIt retries.\n")
	out, r, _ := s.call(true)
	if r.Stage != StageWatch || s.reviews.opens != 0 {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed, Items: []PRItem{bot("c1")}}
	if out, r, _ = s.call(true); r.Stage != StageFix || !r.BotRound {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	work(t, r, "login.go", "package login\n"+lines("bot", smallLines+1))
	commit(t, r, "As the bot asked")
	if out, r, _ = s.call(true); r.Stage != StageWatch || r.Size != SizeSmall {
		t.Fatalf("stage %q size %q\n%s", r.Stage, r.Size, out)
	}
	s.forge.info.Head = r.Pushed
	r.MergeTree = "an earlier yes"
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, _ = s.call(true); r.Stage != StageMerge || r.Size != SizeLarge || r.MergeTree != "" || s.reviews.opens != 1 || len(s.forge.merged) != 0 {
		t.Fatalf("stage %q size %q opens %d merged %v\n%s", r.Stage, r.Size, s.reviews.opens, s.forge.merged, out)
	}
}

// TestSmallRun_NewDependencyIsLarge: a dependency makes the change large. When
// the user set the size, it stays small, and they rule on it before the push.
func TestSmallRun_NewDependencyIsLarge(t *testing.T) {
	files := map[string]string{"go.mod": "module app\n\ngo 1.22\n"}
	add := func(r *Run) {
		work(t, r, "done.txt", "ok\n")
		work(t, r, "go.mod", "module app\n\ngo 1.22\n\nrequire example.com/retry v1.2.3\n")
	}
	s, r, _ := toSmallBuild(t, Options{}, files, nil)
	add(r)
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || r.Size != SizeLarge || r.SizeGrew != touchWords["dependency"] {
		t.Fatalf("stage %q size %q grew %q\n%s", r.Stage, r.Size, r.SizeGrew, out)
	}
	s, r, _ = toSmallBuild(t, Options{Size: SizeSmall}, files, nil)
	add(r)
	if out, r, _ = s.call(true); r.Stage != StageCodeReview || r.Size != SizeSmall || len(r.openRisks()) != 1 || !strings.Contains(out, "• new dependency (go.mod:5)") || s.reviews.opens != 0 {
		t.Fatalf("set by the user: stage %q size %q risks %v\n%s", r.Stage, r.Size, r.openRisks(), out)
	}
	s.tell(pushIt, "yes, push")
	if out, r = s.next(); r.Stage != StageCommit || len(r.openRisks()) != 0 {
		t.Fatalf("approved: stage %q risks %v\n%s", r.Stage, r.openRisks(), out)
	}
}

// Each way to add a dependency is seen, and the other lines of a manifest are
// not taken for one.
func TestAddsDependency(t *testing.T) {
	for file, lines := range map[string][2][]string{
		"go.mod": {{"require example.com/a v1.0.0", "	example.com/a v1.0.0 // indirect", "replace github.com/a/b => github.com/evil/b v1.0.0", "tool example.com/x"},
			{"module app", "go 1.26", "require (", ")", "// a note", ""}},
		"web/package.json": {{`"left-pad": "latest",`, `"x": "github:a/x"`, `"x": ">=1.0.0"`, `"x": "^1.2"`, `"x": "*"`, `"x": "a/x#main"`, `"dependencies": {"x": "latest"}`},
			{`"version": "1.2.3",`, `"build": "tsc",`, `"lint": "eslint .",`, `"main": "index.js"`, `"node": ">=20"`, `"dependencies": {`}},
		"Cargo.toml": {{`serde = { version = "1.0", features = ["derive"] }`, `evil = { git = "https://example.com/evil" }`, `serde = "1"`, "serde.workspace = true", "[dependencies.serde]"},
			{`name = "app"`, `version = "0.2.0"`, `edition = "2024"`, `default = ["std"]`, "[dependencies]"}},
		"requirements-dev.txt": {{"requests", "requests==2.0", "-r more.txt", "git+https://example.com/x"}, {"# a note", "--hash=sha256:ab"}},
		"pyproject.toml": {{`"requests>=2",`, `dependencies = ["requests"]`, `requires = ["setuptools"]`, `requests = "^2.31"`},
			{`name = "app"`, `"Programming Language :: Python",`, "line-length = 100", `requires-python = ">=3.11"`}},
		"Gemfile":      {{`gem "rails"`}, {"end", "group :test do"}},
		"pom.xml":      {{"<artifactId>x</artifactId>"}, {"<name>app</name>"}},
		"build.gradle": {{`implementation "a.b:c:1.0"`, `testImplementation(libs.junit)`}, {"minSdk 21"}},
		"main.go":      {{}, {`x := "a==1"`, `"x": "latest",`}},
	} {
		for i, want := range []bool{true, false} {
			for _, l := range lines[i] {
				if got := addsDependency(file, l); got != want {
					t.Errorf("%s: %q adds a dependency = %v, want %v", file, l, got, want)
				}
			}
		}
	}
}

// measured is the count of files as a change to a repository that holds had.
func measured(t *testing.T, had, files map[string]string, gone ...string) Measured {
	t.Helper()
	repo := execruntest.GitRepo(t)
	if had != nil {
		commitAll(t, repo, had)
	}
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo, Base: execruntest.Git(t, repo, "rev-parse", "HEAD")}, ID: "r-1"}
	for name, text := range files {
		work(t, r, name, text)
	}
	for _, name := range gone {
		if err := os.Remove(filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	s := newStore(t)
	if err := os.MkdirAll(s.Dir(r.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := Deps{Store: s}.measure(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMeasure(t *testing.T) {
	const generated = "*.pb.go linguist-generated\nmade/** linguist-generated=true\n"
	for name, tc := range map[string]struct {
		had, files   map[string]string
		gone         []string
		wantFiles    int
		wantLines    int
		left         map[string]int
		leftLines    int
		dependencies int
		over         bool
	}{
		"at the limits":               {files: map[string]string{"a.go": lines("a", 296), "b.go": "b\n", "c.go": "c\n", "d.go": "d\n", "e.go": "e\n"}, wantFiles: 5, wantLines: 300},
		"one line past":               {files: map[string]string{"a.go": lines("a", 301)}, wantFiles: 1, wantLines: 301, over: true},
		"one file past":               {files: map[string]string{"a.go": "a\n", "b.go": "b\n", "c.go": "c\n", "d.go": "d\n", "e.go": "e\n", "f.go": "f\n"}, wantFiles: 6, wantLines: 6, over: true},
		"a changed line counts twice": {had: map[string]string{"a.go": "one\ntwo\n"}, files: map[string]string{"a.go": "one\nTWO\n"}, wantFiles: 1, wantLines: 2},
		"a moved line, a blank one": {had: map[string]string{"a.go": "one\ntwo\n", "b.go": "b\n"}, files: map[string]string{"a.go": "one\n", "b.go": "b\n\n\t\ttwo\n"},
			wantFiles: 2, wantLines: 0},
		"a moved file":                  {had: map[string]string{"a.go": lines("a", 400)}, files: map[string]string{"b/c.go": lines("a", 400)}, gone: []string{"a.go"}, wantFiles: 1},
		"twin files":                    {files: map[string]string{"skill/x.md": "one\n", "plugin/skill/x.md": "one\n"}, wantFiles: 1, wantLines: 1},
		"a document is no twin of code": {files: map[string]string{"docs/build.md": lines("b", 400), "prompts/build.md": lines("b", 400)}, wantFiles: 1, wantLines: 400, left: map[string]int{kindDoc: 1}, leftLines: 400, over: true},
		"a dependency of the tests too": {had: map[string]string{"go.mod": "module x\n", "e2e/go.mod": "module x\n"}, files: map[string]string{"go.mod": "module x\nrequire example.com/a v1.0.0\n", "e2e/go.mod": "module x\nrequire example.com/a v1.0.0\n"},
			wantFiles: 1, wantLines: 1, left: map[string]int{kindTest: 1}, leftLines: 1, dependencies: 1, over: true},
		"the same line in files of other names": {files: map[string]string{"x.go": "one\n", "y.go": "one\n"}, wantFiles: 2, wantLines: 2},
		"an embedded text is code":              {files: map[string]string{"prompts/build.md": "one\n"}, wantFiles: 1, wantLines: 1},
		"tests and documents": {files: map[string]string{"a_test.go": "one\n", "e2e/run.sh": "two\n", "x/testdata/f.json": "three\n", "docs/use.md": "four\n", "README.md": "five\n", "sub/CLAUDE.md": "six\n"},
			left: map[string]int{kindTest: 3, kindDoc: 3}, leftLines: 6},
		"tests at the cap":   {files: map[string]string{"a_test.go": lines("t", smallLeftOut)}, left: map[string]int{kindTest: 1}, leftLines: smallLeftOut},
		"tests past the cap": {files: map[string]string{"a_test.go": lines("t", smallLeftOut+1)}, left: map[string]int{kindTest: 1}, leftLines: smallLeftOut + 1, over: true},
		"generated files":    {had: map[string]string{".gitattributes": generated}, files: map[string]string{"x.pb.go": "one\n", "made/y.go": "two\n"}, left: map[string]int{kindGenerated: 2}, leftLines: 2},
		// The work says so itself: that hides nothing.
		"called generated by the work":    {files: map[string]string{".gitattributes": "*.go linguist-generated -diff\n", "a.go": "one\n"}, wantFiles: 2, wantLines: 2},
		"a dependency":                    {had: map[string]string{"go.mod": "module x\n"}, files: map[string]string{"go.mod": "module x\n\nrequire example.com/a v1.0.0\n"}, wantFiles: 1, wantLines: 1, dependencies: 1, over: true},
		"a moved dependency":              {had: map[string]string{"go.mod": "module x\nrequire example.com/a v1.0.0\n\ngo 1.22\n"}, files: map[string]string{"go.mod": "module x\n\ngo 1.22\nrequire example.com/a v1.0.0\n"}, wantFiles: 1},
		"a file that is not text":         {files: map[string]string{"logo.png": "\x89PNG\x00\x01\n"}, wantFiles: 1, over: true},
		"a line that looks like a header": {files: map[string]string{"a.md": "++ b/README.md\n-- a/x\n@@ -1 +1 @@\n"}, wantFiles: 1, wantLines: 3},
		"a name git quotes":               {files: map[string]string{"a \"b\" ü.go": "one\n"}, wantFiles: 1, wantLines: 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := measured(t, tc.had, tc.files, tc.gone...)
			if tc.left == nil {
				tc.left = map[string]int{}
			}
			if m.Files != tc.wantFiles || m.Lines != tc.wantLines || fmt.Sprint(m.Left) != fmt.Sprint(tc.left) || m.LeftLines != tc.leftLines || len(m.Dependencies) != tc.dependencies || (m.over() != nil) != tc.over {
				t.Errorf("measured %+v over %v", m, m.over())
			}
		})
	}
}

// Two finished changes with the shape of pull requests handcar shipped: 400
// moved CI jobs to another workflow and changed a test, and 398 changed seven
// code files.
func TestMeasure_ShippedShapes(t *testing.T) {
	jobs := lines("job", 180)
	m := measured(t, map[string]string{".github/workflows/ci.yml": "on: push\n" + jobs, ".github/workflows/release.yml": "on: tag\n", "e2e/run_test.go": "one\n"},
		map[string]string{".github/workflows/ci.yml": "on: push\n", ".github/workflows/release.yml": "on: tag\n" + jobs + lines("new", 90), "e2e/run_test.go": lines("wait", 60)})
	if m.over() != nil || m.String() != "2 code files, 90 lines, plus 1 test file" {
		t.Errorf("like 400: %s, over %v", m, m.over())
	}
	files := map[string]string{"run_test.go": lines("t", 200), "docs/cli.md": lines("d", 30)}
	for i := range 7 {
		files[fmt.Sprintf("f%d.go", i)] = lines(fmt.Sprint("f", i), 32)
	}
	if m := measured(t, nil, files); len(m.over()) != 1 || m.Files != 7 || m.Lines != 224 {
		t.Errorf("like 398: %s, over %v", m, m.over())
	}
}

// During a merge of the base, the base's own commits are not the run's: only
// what the merge resolved, and the run's change, count.
func TestMeasure_BaseMerge(t *testing.T) {
	repo := execruntest.GitRepo(t)
	commitAll(t, repo, map[string]string{"login.go": "try()\n"})
	base := execruntest.Git(t, repo, "rev-parse", "HEAD")
	commitAll(t, repo, map[string]string{"login.go": "tryBase()\n", "big.go": lines("base", 900)})
	tip := execruntest.Git(t, repo, "rev-parse", "HEAD")
	execruntest.Git(t, repo, "checkout", "-q", "-b", "work", base)
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo, Base: base}, ID: "r-1"}
	commitAll(t, repo, map[string]string{"login.go": "tryTwice()\n"})
	merge := []string{"merge", "--no-commit", "--no-ff", "-q", tip}
	if _, err := git(context.Background(), repo, merge...); err == nil {
		t.Fatal("the merge has no conflict")
	}
	work(t, r, "login.go", "tryBaseTwice()\n")
	work(t, r, "big.go", lines("base", 900))
	s := newStore(t)
	if err := os.MkdirAll(s.Dir(r.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	r.MergeTip = tip
	m, err := Deps{Store: s}.measure(context.Background(), r)
	if err != nil || m.Files != 1 || m.Lines != 2 {
		t.Errorf("measured %+v err %v", m, err)
	}
}

// The ticket gets a note only when the user said Send on an earlier run, and
// is never asked about: a question there would open the merge page.
func TestSize_TicketAsKept(t *testing.T) {
	for kept, want := range map[string]string{"": keptSkip, keptSend: keptSend, keptSkip: keptSkip} {
		s := newSized(t, Options{}, nil)
		tr := &fakeTracker{}
		s.trackers = []Tracker{tr}
		r, _ := s.store.Load(s.id)
		r.Input = "https://github.com/acme/app/issues/412"
		if err := s.store.Save(r); err != nil {
			t.Fatal(err)
		}
		_, key, ok := (Deps{Trackers: s.trackers, Library: s.lib}).tracker(r)
		if !ok {
			t.Fatal("no tracker owns the ticket")
		}
		if kept != "" {
			if err := saveLibJSON(s.lib, ticketsFile, map[string]map[string]string{key: {ticketSendKey: kept}}); err != nil {
				t.Fatal(err)
			}
		}
		s.call(false)
		s.write(sizeFile, smallFacts(t, nil))
		if out, r, _ := s.call(true); r.Stage != StageBuild || r.KeptTicket != want || (len(tr.sent) > 0) != (want == keptSend) {
			t.Errorf("kept %q: stage %q ticket %q notes %v\n%s", kept, r.Stage, r.KeptTicket, tr.sent, out)
		}
	}
}

// What the run's page says about the size, and what it calls the first step.
func TestSizeText(t *testing.T) {
	for _, tc := range []struct {
		run        Run
		text, step string
	}{
		{Run{}, "", "Plan and goal"},
		{Run{Size: SizeSmall, SizeBy: sizeByHandcar, SizeWhy: "the login gives up."}, "Small change, sized by handcar: the login gives up.", "Small change"},
		{Run{Size: SizeSmall, SizeBy: sizeByUser}, "Small change, as you said.", "Small change"},
		{Run{Size: SizeSmall, SizeBy: sizeByUser, SizeGrew: "it adds a dependency", AskNothing: true}, "Small change, as you said. It is over the limits for small: it adds a dependency. You asked for no question before the merge.", "Small change"},
		{Run{Size: SizeLarge, SizeBy: sizeByUser, SizeWhy: "you said so"}, "Large change, as you said.", "Plan and goal"},
		{Run{Size: SizeLarge, SizeBy: sizeByHandcar, SizeWhy: "it adds a dependency", GoalFromTask: true}, "Large change, sized by handcar: it adds a dependency.", "Goal"},
	} {
		if got := tc.run.SizeText(); got != tc.text {
			t.Errorf("size = %q, want %q", got, tc.text)
		}
		if got := tc.run.StepName(0); got != tc.step {
			t.Errorf("%q: first step %q, want %q", tc.text, got, tc.step)
		}
	}
	if got := (&Run{Size: SizeSmall}).StepName(1); got != "Build" {
		t.Errorf("second step %q", got)
	}
}

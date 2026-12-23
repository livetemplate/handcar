package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/flock"
)

// execRepo makes a git repository with one commit, and points the per-user
// folder at a temp dir so the test never touches the developer's own runs.
func execRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("HANDCAR_LIBRARY_DIR", filepath.Join(t.TempDir(), "library"))
	// No test starts the real Claude Code: a run without --agent finds none.
	t.Setenv("HANDCAR_EXEC_CLAUDE", filepath.Join(t.TempDir(), "no-claude"))
	t.Setenv("HANDCAR_EXEC_NO_PAGE", "1") // nor start a server that outlives it
	t.Setenv("HANDCAR_EXEC_NO_OPEN", "1") // a test must not open the developer's browser
	return execruntest.GitRepo(t)
}

func execOut(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := runExec(args, &out); err != nil {
		t.Fatalf("exec %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func onlyRun(t *testing.T) *execrun.Run {
	t.Helper()
	var runs []*execrun.Run
	if err := json.Unmarshal([]byte(execOut(t, "list", "--json")), &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("%d runs, want 1", len(runs))
	}
	return runs[0]
}

// TestExecCmd_ListAndAbandon: a new run gets a worktree and shows in `list`;
// `abandon` closes it and keeps the branch and the worktree.
func TestExecCmd_ListAndAbandon(t *testing.T) {
	repo := execRepo(t)

	if got := execOut(t, "list"); got != "" {
		t.Errorf("list with no runs printed %q", got)
	}
	if got := strings.TrimSpace(execOut(t, "list", "--json")); got != "[]" {
		t.Errorf("list --json with no runs = %q, want []", got)
	}

	// Flags may follow the prompt, and the prompt may be several words.
	out := execOut(t, "--repo", repo, "login", "fails after refresh", "--no-plan", "--notify", "https://ntfy.example/t")
	r := onlyRun(t)
	if !strings.Contains(out, "RUN    "+r.ID+"   worktree "+r.Worktree+"   branch exec/"+r.ID) {
		t.Errorf("no RUN line in:\n%s", out)
	}
	if !strings.Contains(out, "handcar exec resume --agent "+r.ID) {
		t.Errorf("the stop does not say how to continue:\n%s", out)
	}
	if r.Input != "login fails after refresh" || !r.NoPlan || r.Notify != "https://ntfy.example/t" || r.Stage != execrun.StageGoalDraft {
		t.Errorf("run = %+v", r)
	}
	if _, err := os.Stat(filepath.Join(r.Worktree, "a.txt")); err != nil {
		t.Errorf("worktree: %v", err)
	}
	if got := execOut(t, "list"); !strings.Contains(got, r.ID+"  goal-draft") || !strings.Contains(got, "login fails after refresh") {
		t.Errorf("list = %q", got)
	}

	out = execOut(t, "abandon", r.ID)
	if !strings.Contains(out, "abandoned") || !strings.Contains(out, r.Worktree) {
		t.Errorf("abandon said:\n%s", out)
	}
	if got := onlyRun(t); got.Stage != execrun.StageAbandoned {
		t.Errorf("stage after abandon = %q", got.Stage)
	}
	if _, err := os.Stat(filepath.Join(r.Worktree, "a.txt")); err != nil {
		t.Errorf("abandon removed the worktree: %v", err)
	}
	if b := execruntest.Git(t, repo, "branch", "--list", "exec/"+r.ID); !strings.Contains(b, "exec/"+r.ID) {
		t.Errorf("abandon removed the branch: %q", b)
	}
	// An abandoned run does not start again.
	for _, args := range [][]string{{"--resume", r.ID}, {"resume", r.ID}} {
		if got := execOut(t, args...); !strings.Contains(got, "nothing to continue") {
			t.Errorf("%v on an abandoned run said %q", args, got)
		}
	}
}

// A run stopped at a stage picks up at the same stage, and does not make a
// second worktree.
func TestExecCmd_ResumeContinuesTheSameRun(t *testing.T) {
	repo := execRepo(t)
	execOut(t, "--repo", repo, "fix it")
	r := onlyRun(t)
	out := execOut(t, "resume", r.ID)
	if !strings.Contains(out, "STOP   plan-draft needs an agent") {
		t.Errorf("resume said:\n%s", out)
	}
	if got := onlyRun(t); got.Worktree != r.Worktree || got.Stage != execrun.StagePlanDraft {
		t.Errorf("after resume: %+v", got)
	}
	// A limit's value may be the next word; it is not read as a new prompt.
	out = execOut(t, "resume", r.ID, "--max-rounds", "0", "--check-timeout", "2h")
	if got := onlyRun(t); got.ID != r.ID || got.MaxRounds != "0" || got.CheckLimit != "2h" {
		t.Errorf("resume with limits: %+v\n%s", got, out)
	}
	if err := runExec([]string{"resume", r.ID, "--max-rounds", "-1"}, io.Discard); err == nil || !strings.Contains(err.Error(), "whole number") {
		t.Errorf("a bad round limit: %v", err)
	}
}

func TestExecCmd_Errors(t *testing.T) {
	repo := execRepo(t)
	notRepo := t.TempDir()
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no prompt":          {[]string{"--repo", repo}, "give a prompt"},
		"resume and prompt":  {[]string{"--resume", "r-0000", "fix it"}, "takes no prompt"},
		"unknown run":        {[]string{"--resume", "r-0000"}, "no such run"},
		"abandon unknown":    {[]string{"abandon", "r-0000"}, "no such run"},
		"abandon without id": {[]string{"abandon"}, "exactly one run id"},
		"resume without id":  {[]string{"resume"}, "exactly one run id"},
		"not a repository":   {[]string{"--repo", notRepo, "fix it"}, "is not a git repository, and a run needs one"},
		"mistyped flag":      {[]string{"--repo", repo, "--no-pln", "fix it"}, "not defined"},
		"dash prompt":        {[]string{"-x"}, "cannot start with a dash"},
	} {
		var out bytes.Buffer
		if err := runExec(tc.args, &out); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
	// A failed start leaves no run behind.
	if got := strings.TrimSpace(execOut(t, "list", "--json")); got != "[]" {
		t.Errorf("failed starts left runs: %s", got)
	}
}

// A prompt may start with a subcommand's word: only `list` alone, or
// `abandon`/`resume` with one run id, is a subcommand.
func TestExecCmd_PromptStartingWithASubcommandWord(t *testing.T) {
	repo := execRepo(t)
	execOut(t, "--repo", repo, "list", "users", "is", "slow")
	if r := onlyRun(t); r.Input != "list users is slow" {
		t.Errorf("input = %q", r.Input)
	}
}

// TestExec_WordPromptStartsRun: #397. A word that is not a subcommand, then a
// run id, starts no run; a prompt that starts with that word still does.
func TestExec_WordPromptStartsRun(t *testing.T) {
	repo := execRepo(t)
	for _, args := range [][]string{{"status", "r-76fd"}, {"status", "r-76fd", "--no-open"}, {"--repo", repo, "revert", "r-76fd"}, {"--no-open", "status r-76fd"}} {
		var out bytes.Buffer
		if err := runExec(args, &out); err == nil || !strings.Contains(err.Error(), "is not a subcommand; no run was started") || !strings.Contains(out.String(), "handcar exec next <run-id>") {
			t.Errorf("exec %v: err = %v\n%s", args, err, out.String())
		}
	}
	if got := strings.TrimSpace(execOut(t, "list", "--json")); got != "[]" {
		t.Fatalf("a mistyped subcommand started a run: %s", got)
	}
	execOut(t, "--repo", repo, "status", "page", "is", "slow")
	if r := onlyRun(t); r.Input != "status page is slow" {
		t.Errorf("input = %q", r.Input)
	}
	execOut(t, "--repo", repo, "status page is slow")
	var runs []*execrun.Run
	if err := json.Unmarshal([]byte(execOut(t, "list", "--json")), &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].Input != runs[1].Input {
		t.Errorf("the quoted prompt started no run of its own: %d runs", len(runs))
	}
}

// A run another process is driving is not abandoned under it; the error says
// what to do.
func TestExecCmd_AbandonOfALiveRun(t *testing.T) {
	repo := execRepo(t)
	execOut(t, "--repo", repo, "fix it")
	r := onlyRun(t)
	store, _ := execRuns()
	unlock, err := flock.TryLock(filepath.Join(store.Dir(r.ID), "exec.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var out bytes.Buffer
	if err := runExec([]string{"abandon", r.ID}, &out); err == nil || !strings.Contains(err.Error(), "Ctrl-C") {
		t.Errorf("err = %v", err)
	}
}

// Asking for help prints the usage and starts nothing.
func TestExecCmd_HelpStartsNoRun(t *testing.T) {
	execRepo(t)
	for _, arg := range []string{"-h", "--help", "help"} {
		if got := execOut(t, arg); !strings.Contains(got, "handcar exec next <run-id>") {
			t.Errorf("exec %s printed %q", arg, got)
		}
	}
	// After a subcommand's word too (#375), with or without a run id.
	for _, args := range [][]string{{"ask", "--help"}, {"pause", "-h"}, {"goal", "--help"}, {"next", "r-0a1b", "--help"}} {
		if got := execOut(t, args...); !strings.Contains(got, "handcar exec next <run-id>") {
			t.Errorf("exec %v printed %q", args, got)
		}
	}
	if got := execOut(t, "ask", "--help"); !strings.Contains(got, `{"steps": [`) || !strings.Contains(got, `"recommended"`) {
		t.Errorf("exec ask --help does not show the questions file:\n%s", got)
	}
	// A subcommand's word with no run id is an error, not a task.
	for _, args := range [][]string{{"ask"}, {"pause", "--reason"}, {"stack", "--for"}, {"goal", "--verbose"}} {
		var out bytes.Buffer
		if err := runExec(args, &out); err == nil || !strings.Contains(err.Error(), "needs a run id") {
			t.Errorf("exec %v: err = %v", args, err)
		}
	}
	if got := strings.TrimSpace(execOut(t, "list", "--json")); got != "[]" {
		t.Errorf("help started a run: %s", got)
	}
}

// TestExecCmd_Size: --size sets the run's size, and a pair of flags that does
// not go together starts nothing.
func TestExecCmd_Size(t *testing.T) {
	repo := execRepo(t)
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"another size":              {[]string{"--size", "tiny"}, "--size takes small or large"},
		"no plan":                   {[]string{"--size", "large", "--no-plan"}, "does not go with --no-plan"},
		"small with a plan":         {[]string{"--size", "small", "--plan", "p.md"}, "does not go with --plan"},
		"small without a watch":     {[]string{"--size", "small", "--no-watch"}, "does not go with --no-watch"},
		"small, each push reviewed": {[]string{"--size", "small", "--review", "before-push"}, "does not go with --review before-push"},
		"no question on large":      {[]string{"--size", "large", "--ask-nothing"}, "--ask-nothing needs --size small"},
		"no question, no size":      {[]string{"--ask-nothing"}, "--ask-nothing needs --size small"},
	} {
		var out bytes.Buffer
		if err := runExec(append(tc.args, "--repo", repo, "fix it"), &out); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
	// A branch with commits of its own is refused before a run is made.
	wt := filepath.Join(filepath.Dir(repo), "mine")
	execruntest.Git(t, repo, "worktree", "add", "-q", "-b", "mine", wt)
	execruntest.Git(t, wt, "commit", "-q", "--allow-empty", "-m", "mine")
	if err := runExec([]string{"--size", "small", "--adopt", wt, "fix it"}, io.Discard); err == nil || !strings.Contains(err.Error(), "commits of its own") {
		t.Errorf("adopted commits: %v", err)
	}
	if got := strings.TrimSpace(execOut(t, "list", "--json")); got != "[]" {
		t.Fatalf("a refused pair of flags started a run: %s", got)
	}
	// This repository has no pull requests, so its change cannot be small.
	out := execOut(t, "--agent", "--size", "small", "--ask-nothing", "--repo", repo, "fix it")
	r := onlyRun(t)
	if r.Size != execrun.SizeSmall || r.SizeBy != "user" || !r.AskNothing || !strings.Contains(out, "You said that this change is small, and it cannot be") {
		t.Errorf("run = %+v\n%s", r, out)
	}
}

// In a session the first call hands the calling agent the plan draft: a DO
// line, the task, and the command to run when it is done.
func TestExecCmd_AgentGetsATask(t *testing.T) {
	repo := execRepo(t)
	out := execOut(t, "--agent", "--repo", repo, "fix the login")
	r := onlyRun(t)
	for _, want := range []string{"DO     plan-draft", "Draft the plan", "Then run:  handcar exec next " + r.ID} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if !r.Handed || r.Stage != execrun.StagePlanDraft {
		t.Errorf("run = %+v", r)
	}
	// `next` with no plan written says so and hands the task out again.
	out = execOut(t, "next", r.ID)
	if !strings.Contains(out, "There is no plan at") || !strings.Contains(out, "DO     plan-draft") {
		t.Errorf("next without a goal said:\n%s", out)
	}
}

// `exec pause` needs a run id and a reason, works only on a build, and does
// not swallow a prompt that starts with the word.
func TestExecCmd_Pause(t *testing.T) {
	repo := execRepo(t)
	execOut(t, "--agent", "--repo", repo, "pause", "the", "animation", "when", "hidden")
	r := onlyRun(t)
	if r.Input != "pause the animation when hidden" {
		t.Fatalf("input = %q", r.Input)
	}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no reason":    {[]string{"pause", r.ID}, "--reason"},
		"not building": {[]string{"pause", r.ID, "--reason", "stuck"}, "only the build can be paused"},
		"unknown run":  {[]string{"pause", "r-0000", "--reason", "stuck"}, "no such run"},
	} {
		var out bytes.Buffer
		if err := runExec(tc.args, &out); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
}

// Without --agent, exec starts Claude Code for each task and runs on until a
// person is needed: here the goal review, which the fake reviewer never ends.
func TestExec_HeadlessStartsClaude(t *testing.T) {
	repo := execRepo(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\n" +
		`printf '%s\n' '{"result":"no parts","is_error":false,"num_turns":1,"total_cost_usd":0.01}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HANDCAR_EXEC_CLAUDE", filepath.Join(dir, "claude"))
	out := execOut(t, "--repo", repo, "--no-plan", "fix the login")
	r := onlyRun(t)
	// The fake's goal has no parts, so the draft is asked for three times, then the run stops.
	data, _ := os.ReadFile(calls)
	if n := strings.Count(string(data), "--permission-mode plan"); n != 3 {
		t.Errorf("claude was started %d times for the draft, want 3:\n%s", n, data)
	}
	if !strings.Contains(out, "AGENT  goal-draft   started (read-only") || !strings.Contains(out, "STOP   The agent's work at goal-draft was not accepted 3 times in a row") ||
		!strings.Contains(out, "handcar exec resume "+r.ID) || strings.Contains(out, "DO     ") {
		t.Errorf("out:\n%s", out)
	}
}

// githubRun is a large run at its plan draft, in a repository on GitHub, and
// the function that changes the run as saved.
func githubRun(t *testing.T) (execrun.Store, string, func(func(*execrun.Run))) {
	t.Helper()
	repo := execRepo(t)
	execruntest.Git(t, repo, "remote", "add", "origin", "https://github.com/acme/app.git")
	execOut(t, "--agent", "--size", "large", "--repo", repo, "fix the login")
	store, err := execRuns()
	if err != nil {
		t.Fatal(err)
	}
	id := onlyRun(t).ID
	return store, id, func(change func(*execrun.Run)) {
		t.Helper()
		r, err := store.Load(id)
		if err != nil {
			t.Fatal(err)
		}
		change(r)
		if err := store.Save(r); err != nil {
			t.Fatal(err)
		}
	}
}

func execErr(t *testing.T, want string, args ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := runExec(args, &out); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("exec %v: err = %v, want it to contain %q\n%s", args, err, want, out.String())
	}
}

// `exec answer` records the user's answer while the `exec next` that waits for
// it holds the run's lock. An old question is refused.
func TestExecCmd_Answer(t *testing.T) {
	store, id, _ := githubRun(t)
	const q = `{"id":"exec-chat-ab12cd34","steps":[{"id":"next","prompt":"Merge it?","options":[{"label":"Merge it"},{"label":"Not yet"}]}]}`
	if err := os.WriteFile(filepath.Join(store.Dir(id), execrun.QuestionFile), []byte(q), 0o600); err != nil {
		t.Fatal(err)
	}
	unlock, err := flock.TryLock(filepath.Join(store.Dir(id), "exec.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	execErr(t, "--words", "answer", id, "--question", "exec-chat-ab12cd34", "--pick", "Merge it")
	execErr(t, "--question", "answer", id, "--pick", "Merge it", "--words", "yes")
	execErr(t, "no longer asks that question", "answer", id, "--question", "exec-chat-00000000", "--pick", "Merge it", "--words", "yes")
	execErr(t, "is not an option", "answer", id, "--question", "exec-chat-ab12cd34", "--pick", "Yes", "--words", "yes")
	out := execOut(t, "answer", id, "--question", "exec-chat-ab12cd34", "--pick", "Not yet", "--words", "wait for list --help")
	if !strings.Contains(out, "ANSWER Not yet.") || !strings.Contains(out, "exec next "+id) {
		t.Errorf("answer said:\n%s", out)
	}
	data, _ := os.ReadFile(filepath.Join(store.Dir(id), execrun.AnswerFile))
	var a execrun.PageAnswer
	if err := json.Unmarshal(data, &a); err != nil || a.ID != "exec-chat-ab12cd34" || a.Words != "wait for list --help" || a.Steps["next"].Picked[0] != "Not yet" {
		t.Errorf("recorded %s: %v", data, err)
	}
	execErr(t, "no longer asks that question", "answer", id, "--question", "exec-chat-ab12cd34", "--pick", "Merge it", "--words", "yes")
}

// `exec size` takes a run that stands at a review on to what comes next, and
// only records the size while the agent has work in hand.
func TestExecCmd_SizeDuringARun(t *testing.T) {
	store, id, set := githubRun(t)
	execErr(t, "one run id, then small or large", "size", id)
	execErr(t, "small or large", "size", id, "tiny")
	execErr(t, "goes with small only", "size", id, "large", "--ask-nothing")
	execErr(t, "no such run", "size", "r-0000", "small")

	rv := filepath.Join(t.TempDir(), "review")
	if err := os.MkdirAll(rv, 0o700); err != nil {
		t.Fatal(err)
	}
	file := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	comments := filepath.Join(rv, "comments.csv")
	open := func(stage execrun.Stage, goal string) func(*execrun.Run) {
		return func(r *execrun.Run) {
			r.Stage, r.Size, r.GoalHash, r.SkipChecks, r.Handed, r.ReviewStore, r.ReviewLink = stage, execrun.SizeLarge, goal, true, true, rv, "http://127.0.0.1:1/?token=t"
		}
	}
	file(filepath.Join(store.Dir(id), "goal.md"), "## Done when\n- It works.\n\n## Must stay true\n- All else.\n")
	for _, tc := range []struct {
		stage execrun.Stage
		goal  string
		next  execrun.Stage
		does  string
	}{
		{execrun.StageGoalReview, "", execrun.StageSize, "DO     size"},
		{execrun.StagePlanReview, "", execrun.StageSize, "DO     size"},
		{execrun.StageCodeReview, "approved", execrun.StageCodeReview, "DO     ask"},
	} {
		set(open(tc.stage, tc.goal))
		if tc.stage == execrun.StageCodeReview {
			file(filepath.Join(onlyRun(t).Worktree, "b.go"), "package b\n")
		}
		// Comments the agent has not worked would be lost with the review.
		file(comments, "id,file,from_line,to_line,side,body,created_at,resolved\nc1,goal.md,1,1,new,Why?,2026-01-02T03:04:05Z,false\n")
		execErr(t, "has 1 comment that you have not worked", "size", id, "small")
		if err := os.Remove(comments); err != nil {
			t.Fatal(err)
		}
		out := execOut(t, "size", id, "small")
		if r := onlyRun(t); r.Stage != tc.next || r.Size != execrun.SizeSmall || r.SizeBy != "user" || !strings.Contains(out, tc.does) || !strings.Contains(out, "replaces the task you had") {
			t.Fatalf("at %s: stage %q size %q\n%s", tc.stage, r.Stage, r.Size, out)
		}
	}

	// A process that waits at the review takes the size up itself.
	set(open(execrun.StageGoalReview, ""))
	unlock, err := flock.TryLock(filepath.Join(store.Dir(id), "exec.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if out := execOut(t, "size", id, "small"); !strings.Contains(out, "SIZE   recorded: small. The `exec` that waits") {
		t.Errorf("with a waiting process:\n%s", out)
	}
	unlock()

	// During a build it is only recorded: the work is not taken as done.
	set(func(r *execrun.Run) {
		r.Stage, r.Size, r.GoalHash, r.GoalFromTask = execrun.StageBuild, execrun.SizeSmall, "x", true
	})
	out := execOut(t, "size", id, "large")
	if r := onlyRun(t); r.Stage != execrun.StageBuild || !strings.Contains(out, "SIZE   recorded: large. The run takes it up at its next step.") || strings.Contains(out, "DO ") {
		t.Errorf("during a build: stage %q\n%s", r.Stage, out)
	}

	// A person at a terminal gets no agent's task: headless, the size is
	// recorded, and the command says how the run goes on.
	set(open(execrun.StageGoalReview, ""))
	set(func(r *execrun.Run) { r.InSession = false })
	out = execOut(t, "size", id, "small")
	if r := onlyRun(t); r.Stage != execrun.StageGoalReview || strings.Contains(out, "DO ") || !strings.Contains(out, "exec resume "+id) {
		t.Errorf("headless: stage %q\n%s", r.Stage, out)
	}
	set(func(r *execrun.Run) { r.InSession = true })

	// Small needs one repository, before the approval and after it.
	set(open(execrun.StageGoalReview, ""))
	file(filepath.Join(store.Dir(id), "plan.md"), "# Plan\n\n## Repositories\n\n1. app\n2. client\n")
	execErr(t, "its plan names 2 repositories", "size", id, "small")
	set(func(r *execrun.Run) {
		r.Stage, r.GoalHash, r.More = execrun.StageCodeReview, "x", []*execrun.RepoState{{Name: "client"}}
	})
	execErr(t, "more than one repository", "size", id, "small")
}

// While an `exec next` waits for an answer it holds the run's lock. Abandon
// and detach ask it to close the run.
func TestExecCmd_CloseAWaitingRun(t *testing.T) {
	store, id, _ := githubRun(t)
	unlock, err := flock.TryLock(filepath.Join(store.Dir(id), "exec.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	execErr(t, "stop it there first", "abandon", id)
	execErr(t, "stop it there first", "detach", id)
	if err := os.WriteFile(filepath.Join(store.Dir(id), execrun.QuestionFile), []byte(`{"id":"exec-chat-ab12cd34","steps":[{"id":"next","prompt":"Merge it?"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for verb, stage := range map[string]string{"abandon": "abandoned", "detach": "detached"} {
		if out := execOut(t, verb, id); !strings.Contains(out, "closes it in a moment, as "+stage) {
			t.Errorf("%s said:\n%s", verb, out)
		}
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/review"
)

// secret stands in for what the agent asked: it must not reach the disk.
const secret = "s3cret-marker"

// waitingInput is a hook's input as Claude Code sends it (checked against real
// sessions of 2.1.357 and 2.1.358).
func waitingInput(t *testing.T, event, session, cwd string, more map[string]any) string {
	t.Helper()
	in := map[string]any{"hook_event_name": event, "session_id": session, "cwd": cwd, "permission_mode": "default"}
	for k, v := range more {
		in[k] = v
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// waitingRun is an exec run at its build, in a library folder of its own.
func waitingRun(t *testing.T) (execrun.Store, string, string) {
	t.Helper()
	repo := execRepo(t)
	store, err := execRuns()
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.Create(repo, "a task", execrun.Options{Size: execrun.SizeLarge})
	if err != nil {
		t.Fatal(err)
	}
	r.Worktree, r.Stage = repo, execrun.StageBuild
	if err := store.Save(r); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PID", "")
	t.Setenv("HANDCAR_STOP", "")
	return store, r.ID, repo
}

func waits(dir string) bool { _, ok := review.AgentWaits(dir, false); return ok }

// eventually polls ok for a few seconds.
func eventually(ok func() bool) bool {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

// transcriptLine is one message of a transcript with a single content part.
func transcriptLine(part map[string]any) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{part}}})
	return string(b) + "\n"
}

func toolUse(id, tool string, input map[string]any) string {
	return transcriptLine(map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input})
}

func toolResult(id string) string {
	return transcriptLine(map[string]any{"type": "tool_result", "tool_use_id": id, "content": "x"})
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// A prompt shows on the page while it is open and goes when the transcript
// has its result: a yes, a no and Esc all write one. Nothing of what was
// asked is kept.
func TestWaitingHook_Prompt(t *testing.T) {
	store, id, repo := waitingRun(t)
	dir := store.Dir(id)
	for _, tool := range []string{"Write", "AskUserQuestion", "ExitPlanMode"} {
		transcript := filepath.Join(t.TempDir(), "t.jsonl")
		input := map[string]any{"text": secret}
		appendTo(t, transcript, toolUse("call-1", tool, input))
		done := make(chan error, 1)
		go func() {
			done <- runWaitingHook(strings.NewReader(waitingInput(t, "PermissionRequest", "s1", repo,
				map[string]any{"tool_name": tool, "tool_input": input, "transcript_path": transcript})))
		}()
		if !eventually(func() bool { return waits(dir) }) {
			t.Fatalf("%s: the open prompt shows nowhere", tool)
		}
		_ = filepath.Walk(store.Root, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				if data, _ := os.ReadFile(p); bytes.Contains(data, []byte(secret)) {
					t.Errorf("%s: %s holds what the agent asked", tool, p)
				}
			}
			return nil
		})
		appendTo(t, transcript, toolResult("call-1"))
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the hook still waits after the answer", tool)
		}
		if waits(dir) {
			t.Fatalf("%s: answered, and the notice stayed", tool)
		}
	}
}

// Only the result of the prompt's own call ends it: not another call's, not
// that of an earlier call with the same input, and not half a line.
func TestWaitingHook_OwnCall(t *testing.T) {
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	input := map[string]any{"file_path": "a.go"}
	raw, _ := json.Marshal(input)
	appendTo(t, transcript, "not json\n"+toolUse("old", "Write", input)+toolResult("old")+toolUse("other", "Read", input)+toolUse("mine", "Write", input))
	w := newPromptWatch(waitingHookInput{Transcript: transcript, Tool: "Write", Input: raw}, 0)
	if !slices.Equal(w.open, []string{"mine"}) {
		t.Fatalf("follows calls %q", w.open)
	}
	appendTo(t, transcript, toolResult("other"))
	if w.answered() {
		t.Error("another call's result ended the wait")
	}
	line := toolResult("mine")
	appendTo(t, transcript, line[:20])
	if w.answered() {
		t.Error("half a line ended the wait")
	}
	appendTo(t, transcript, line[20:])
	if !w.answered() {
		t.Error("the call has its result, and the wait goes on")
	}

	// The call can reach the transcript after the prompt opened.
	late := filepath.Join(t.TempDir(), "late.jsonl")
	w = newPromptWatch(waitingHookInput{Transcript: late, Tool: "Write", Input: raw}, 0)
	appendTo(t, late, toolUse("mine", "Write", input))
	if w.answered() {
		t.Error("the call opened, and the wait ended")
	}
	appendTo(t, late, toolResult("mine"))
	if !w.answered() {
		t.Error("a late call's result is not seen")
	}

	// It can even come together with its result, once the prompt is answered.
	// The result of the same call made before is not it.
	both := filepath.Join(t.TempDir(), "both.jsonl")
	appendTo(t, both, toolUse("old", "Write", input)+toolResult("old"))
	w = newPromptWatch(waitingHookInput{Transcript: both, Tool: "Write", Input: raw}, 0)
	if w.answered() {
		t.Error("the earlier call's result ended the wait")
	}
	appendTo(t, both, toolUse("mine", "Write", input)+toolResult("mine"))
	if !w.answered() {
		t.Error("a call that came with its result is not seen")
	}
}

// A call you allowed ends the wait when it starts, not when it ends.
func TestWaitingHook_CallStarts(t *testing.T) {
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	started := func(id string) string { return `{"type":"call-started","toolUseId":"` + id + `","name":"Bash"}` + "\n" }
	input := map[string]any{"command": "sleep 600"}
	raw, _ := json.Marshal(input)
	appendTo(t, transcript, toolUse("mine", "Bash", input))
	w := newPromptWatch(waitingHookInput{Transcript: transcript, Tool: "Bash", Input: raw}, 0)
	appendTo(t, transcript, started("other"))
	if w.answered() {
		t.Error("another call's start ended the wait")
	}
	appendTo(t, transcript, started("mine"))
	if !w.answered() {
		t.Error("the call started, and the wait goes on")
	}
}

// Another hook can change a call before the prompt opens. The call's own line
// keeps what the agent wrote, so the line of that hook ties the two.
func TestWaitingHook_ChangedCall(t *testing.T) {
	asked := map[string]any{"command": "wrap go test"}
	raw, _ := json.Marshal(asked)
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "updatedInput": asked}})
	changed, _ := json.Marshal(map[string]any{"type": "attachment", "attachment": map[string]any{
		"type": "hook_success", "hookName": "PreToolUse:Bash", "toolUseID": "mine", "stdout": string(out)}})
	for answer, line := range map[string]string{
		"yes": `{"type":"call-started","toolUseId":"mine","name":"Bash","input":{"command":"go test"}}`,
		"no":  `{"type":"declined-call","call":{"id":"mine","name":"Bash","input":{"command":"go test"}}}`,
	} {
		transcript := filepath.Join(t.TempDir(), "t.jsonl")
		appendTo(t, transcript, toolUse("mine", "Bash", map[string]any{"command": "go test"}))
		w := newPromptWatch(waitingHookInput{Transcript: transcript, Tool: "Bash", Input: raw}, 0)
		appendTo(t, transcript, string(changed)+"\n")
		if w.answered() {
			t.Errorf("%s: the prompt is open, and the wait ended", answer)
		}
		appendTo(t, transcript, line+"\n")
		if !w.answered() {
			t.Errorf("%s: answered, and the wait goes on", answer)
		}
	}
}

// A background task that finishes wakes the main agent. It answers no prompt
// of a sub-agent, whose notice stays.
func TestWaitingHook_SubAgentPromptOutlivesAWakeUp(t *testing.T) {
	store, id, repo := waitingRun(t)
	dir := store.Dir(id)
	session := filepath.Join(t.TempDir(), "s.jsonl")
	own := filepath.Join(strings.TrimSuffix(session, ".jsonl"), "subagents", "agent-a1.jsonl")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"file_path": "a.go"}
	appendTo(t, own, toolUse("mine", "Write", input))
	done := make(chan error, 1)
	go func() {
		done <- runWaitingHook(strings.NewReader(waitingInput(t, "PermissionRequest", "s1", repo,
			map[string]any{"tool_name": "Write", "tool_input": input, "transcript_path": session, "agent_id": "a1"})))
	}()
	if !eventually(func() bool { return waits(dir) }) {
		t.Fatal("the prompt is open")
	}
	if err := runWaitingHook(strings.NewReader(waitingInput(t, "UserPromptSubmit", "s1", repo, nil))); err != nil {
		t.Fatal(err)
	}
	if !waits(dir) {
		t.Error("the main agent woke, and the sub-agent's prompt shows no more")
	}
	appendTo(t, own, toolResult("mine"))
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("answered, and the hook goes on")
	}
}

// Another Stop hook can send the agent back to work, with no message of
// yours: the next handcar command it runs ends the notice. The hooks and the
// learner run beside it.
func TestWaitingHook_AgentActs(t *testing.T) {
	store, id, repo := waitingRun(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	addWaits(waitPlaces("s1", repo), review.WaitTurn, "s1", "", 0)
	agentActs("check")
	agentActs("learn")
	if !waits(store.Dir(id)) {
		t.Fatal("a command that runs beside the agent ended the notice")
	}
	agentActs("done")
	if waits(store.Dir(id)) {
		t.Error("the agent works, and the page says that it waits")
	}
}

// HANDCAR_WAITS=off: no notice, and the Stop hook still holds a turn.
func TestWaitingHook_Off(t *testing.T) {
	store, id, repo := waitingRun(t)
	t.Setenv("HANDCAR_WAITS", "off")
	if err := runWaitingHook(strings.NewReader(waitingInput(t, "Elicitation", "s1", repo, nil))); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if err := runStopHook(strings.NewReader(waitingInput(t, "Stop", "s1", repo, nil)), &stderr); err != nil {
		t.Fatal(err)
	}
	if waits(store.Dir(id)) {
		t.Error("turned off, and a notice shows")
	}
}

// A sub-agent writes its calls to a transcript of its own.
func TestWaitingHook_SubAgent(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "session", "subagents", "agent-a1.jsonl")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"file_path": "a.go"}
	raw, _ := json.Marshal(input)
	appendTo(t, own, toolUse("mine", "Write", input))
	w := newPromptWatch(waitingHookInput{Transcript: filepath.Join(dir, "session.jsonl"), AgentID: "a1", Tool: "Write", Input: raw}, 0)
	if w.answered() {
		t.Error("the prompt is open")
	}
	appendTo(t, own, toolResult("mine"))
	if !w.answered() {
		t.Error("answered, and the wait goes on")
	}
}

// The shell of a command says that it started when the transcript does not.
// Another process under the agent does not.
func TestWaitingHook_CommandStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot list an agent's processes")
	}
	const command = `sleep 30 && echo "it's done"`
	raw, _ := json.Marshal(map[string]any{"command": command})
	start := func(script string) *exec.Cmd {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	w := newPromptWatch(waitingHookInput{Tool: "Bash", Input: raw}, os.Getpid())
	start("sleep 31; true")
	if w.answered() {
		t.Fatal("another process ended the wait")
	}
	start("eval 'sleep 30 && echo \"it'\"'\"'s done\"'") // quoted again, as Claude Code does
	if !eventually(w.answered) {
		t.Fatal("the command runs, and the wait goes on")
	}
}

// A hook whose agent is gone, or that is told to stop, ends.
func TestWaitingHook_AgentGone(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if !newPromptWatch(waitingHookInput{Tool: "Write"}, cmd.Process.Pid).answered() {
			t.Error("the agent is gone, and the hook waits for it")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	newPromptWatch(waitingHookInput{Tool: "Write"}, os.Getpid()).follow(ctx, time.Hour, func() bool { return false }) // returns
}

// A form from a connected tool, and your next message.
func TestWaitingHook_FormAndMessage(t *testing.T) {
	store, id, repo := waitingRun(t)
	dir := store.Dir(id)
	hook := func(event string) {
		t.Helper()
		if err := runWaitingHook(strings.NewReader(waitingInput(t, event, "s1", repo, map[string]any{"message": secret}))); err != nil {
			t.Fatal(err)
		}
	}
	hook("Elicitation")
	if !waits(dir) {
		t.Fatal("the form is open")
	}
	hook("ElicitationResult")
	if waits(dir) {
		t.Fatal("the form is answered")
	}
	var stderr bytes.Buffer
	if err := runStopHook(strings.NewReader(waitingInput(t, "Stop", "s1", repo, nil)), &stderr); err != nil || stderr.Len() > 0 {
		t.Fatalf("err %v stderr %q", err, stderr.String())
	}
	if !waits(dir) {
		t.Fatal("the turn ended")
	}
	hook("UserPromptSubmit")
	if waits(dir) {
		t.Fatal("you wrote to the agent")
	}

	// An answer that left no trace: your next message ends the wait, and the
	// hook that follows the prompt with it.
	done := make(chan error, 1)
	go func() {
		done <- runWaitingHook(strings.NewReader(waitingInput(t, "PermissionRequest", "s1", repo, map[string]any{"tool_name": "New", "transcript_path": "/none"})))
	}()
	if !eventually(func() bool { return waits(dir) }) {
		t.Fatal("the prompt is open")
	}
	hook("UserPromptSubmit")
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the hook outlived your next message")
	}
}

// The wait goes to the runs its session works on. Another session in the same
// folder is not this run's agent.
func TestWaitingHook_OnlyItsSession(t *testing.T) {
	store, id, repo := waitingRun(t)
	if err := store.SetSession(id, "mine"); err != nil {
		t.Fatal(err)
	}
	if got := waitPlaces("another", repo); len(got) != 0 {
		t.Errorf("another session's wait goes to %v", got)
	}
	if got := waitPlaces("mine", t.TempDir()); len(got) != 1 || got[0] != store.Dir(id) {
		t.Errorf("its own session, from another folder: %v", got)
	}
}

// For a review, the session that reads its queue decides, then the one that
// opened it, then the folder.
func TestWaitingHook_ReviewSession(t *testing.T) {
	repo := execRepo(t)
	rv := t.TempDir()
	seedRecord(t, rv, serverRecord{PID: os.Getpid(), Addr: pidServer(t, os.Getpid())})
	record := func(session string) {
		rec, _ := json.Marshal(runningRecord{PID: os.Getpid(), Store: rv, Repo: repo, Ready: "http://127.0.0.1:1/?token=t", Session: session})
		mustWriteFile(t, runningPath(runningDir(), rv), rec)
	}
	is := func(what string, want bool, session, cwd string) {
		t.Helper()
		if got := waitPlaces(session, cwd); (len(got) == 1) != want {
			t.Errorf("%s: places %v, want one: %v", what, got, want)
		}
	}
	record("")
	is("no session known, its folder", true, "a", repo)
	is("no session known, another folder", false, "a", t.TempDir())
	record("opener")
	is("the session that opened it", true, "opener", t.TempDir())
	is("another session in its folder", false, "a", repo)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "reader")
	cursorStamper(rv)(review.AgentCursorDelivered, 1)
	is("the session that reads the queue", true, "reader", t.TempDir())
	is("the opener, once another reads", false, "opener", repo)
}

// With no review and no run, the hook ends at once, also for a prompt.
func TestWaitingHook_NothingOpen(t *testing.T) {
	t.Setenv("HANDCAR_LIBRARY_DIR", t.TempDir())
	for _, event := range []string{"PermissionRequest", "Elicitation", "ElicitationResult", "UserPromptSubmit", "Other"} {
		if err := runWaitingHook(strings.NewReader(waitingInput(t, event, "s", t.TempDir(), nil))); err != nil {
			t.Errorf("%s: %v", event, err)
		}
	}
	if err := runWaitingHook(strings.NewReader("not json")); err == nil {
		t.Error("bad input passes")
	}
}

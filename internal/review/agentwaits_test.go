package review

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A wait shows from the file alone, ends when its file or its process goes,
// and holds nothing of what the agent asked.
func TestAgentWaits(t *testing.T) {
	dir := t.TempDir()
	if _, ok := AgentWaits(dir, false); ok {
		t.Fatal("an empty store waits")
	}
	first, err := AddWait(dir, WaitPrompt, "../../evil", "1", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(first) != filepath.Join(dir, WaitingDirName) {
		t.Fatalf("a session id left the folder: %s", first)
	}
	if fi, err := os.Stat(first); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v err %v, want 0600", fi.Mode(), err)
	}
	since, ok := AgentWaits(dir, true)
	if !ok || time.Since(since) > time.Minute {
		t.Fatalf("an open prompt: since %v ok %v", since, ok)
	}

	// Two prompts can be open at once: the page waits until both are answered.
	second, _ := AddWait(dir, WaitPrompt, "../../evil", "2", os.Getpid())
	_ = os.Remove(first)
	if _, ok := AgentWaits(dir, false); !ok {
		t.Fatal("the second prompt is still open")
	}
	EndWaits(dir, "another session", 0, WaitPrompt, WaitForm, WaitTurn)
	EndWaits(dir, "../../evil", 0, WaitTurn, WaitForm)
	if _, err := os.Stat(second); err != nil {
		t.Fatal("another session, or another kind, ended the prompt")
	}
	EndWaits(dir, "../../evil", 0, WaitPrompt)
	if _, ok := AgentWaits(dir, false); ok {
		t.Fatal("the prompt was answered")
	}

	// A torn file is no wait.
	_ = os.WriteFile(filepath.Join(dir, WaitingDirName, "prompt-x.json"), []byte(`{"at":`), 0o600)
	if _, ok := AgentWaits(dir, false); ok {
		t.Fatal("a torn file counts as a wait")
	}
}

// A turn that ended does not wait for the chat while a watch listens: the
// next comment wakes the agent. An open prompt waits all the same.
func TestAgentWaits_TurnWhileListening(t *testing.T) {
	dir := t.TempDir()
	if _, err := AddWait(dir, WaitTurn, "s", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := AgentWaits(dir, false); !ok {
		t.Error("the turn ended and nothing listens: the agent waits")
	}
	if _, ok := AgentWaits(dir, true); ok {
		t.Error("a watch listens: a comment reaches the agent")
	}
}

// /clear gives the same agent process a new session id: its next message still
// ends the turn it left, and another agent's does not.
func TestAgentWaits_NewSessionID(t *testing.T) {
	dir := t.TempDir()
	if _, err := AddWait(dir, WaitTurn, "old", "", os.Getpid()); err != nil {
		t.Fatal(err)
	}
	EndWaits(dir, "new", os.Getppid(), WaitTurn)
	EndWaits(dir, "new", os.Getpid(), WaitForm)
	if _, ok := AgentWaits(dir, false); !ok {
		t.Fatal("another agent, or another kind, ended the turn's wait")
	}
	EndWaits(dir, "new", os.Getpid(), WaitTurn)
	if _, ok := AgentWaits(dir, false); ok {
		t.Error("the same agent goes on, and the notice stayed")
	}
}

func TestAgentWaits_DeadProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := AddWait(dir, WaitTurn, "s", "", cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if _, ok := AgentWaits(dir, false); ok {
		t.Error("the session is gone, and its notice stayed")
	}
}

// While the agent waits, no other phase or "working" message shows.
func TestAgentPhase_Waiting(t *testing.T) {
	s := HandcarState{AgentMode: true, AgentPaused: true, LLMState: LLMStateWorking, LLMMessage: "Applying", Agent: AgentPresence{Attached: true, WaitsSince: "2:03 PM"}}
	if got := s.AgentPhase(); got != AgentPhaseWaiting {
		t.Errorf("phase %q", got)
	}
	if l := s.AgentPhaseLabel(); !strings.Contains(l, "Answer in its chat") || s.AgentWorking() {
		t.Errorf("label %q working %v", l, s.AgentWorking())
	}
	// The batch is not finished, so nothing can be approved on it.
	if s.NextStepBlock() == "" {
		t.Error("a prompt in the middle of a batch unlocks the approval")
	}
	s.Agent.WaitsSince = ""
	if s.AgentWaits() || !s.AgentWorking() {
		t.Error("answered: the agent works again")
	}
}

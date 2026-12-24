package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/review"
)

// The agent is told once, with the command that hands it the work.
func TestStopHook_Reason(t *testing.T) {
	store := t.TempDir()
	rec := runningRecord{Store: store, Repo: "/work/app"}
	if got := stopReason(rec, time.Now()); got != "" {
		t.Fatalf("a review with no work held the stop: %q", got)
	}
	events := `{"event":"ready","seq":0}` + "\n" + `{"event":"snapshot","seq":7,"comments":[{"id":"a"}]}` + "\n"
	if err := os.WriteFile(filepath.Join(store, review.EventsFileName), []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	got := stopReason(rec, time.Now())
	for _, want := range []string{"/work/app", "1 item waits", "handcar watch --out", store, "--since 6"} {
		if !strings.Contains(got, want) {
			t.Errorf("the message lacks %q:\n%s", want, got)
		}
	}
}

// It never holds a stop it already held, a folder no review shows, or a
// session told to let the agent stop.
func TestStopHook_LetsTheTurnEnd(t *testing.T) {
	t.Setenv("HANDCAR_LIBRARY_DIR", t.TempDir())
	var stderr bytes.Buffer
	for name, in := range map[string]string{
		"already held": `{"cwd":"/x","stop_hook_active":true}`,
		"no review":    `{"cwd":"` + t.TempDir() + `"}`,
	} {
		if err := runStopHook(strings.NewReader(in), &stderr); err != nil || stderr.Len() != 0 {
			t.Errorf("%s: err %v stderr %q", name, err, stderr.String())
		}
	}
	t.Setenv("HANDCAR_STOP", "allow")
	if err := runStopHook(strings.NewReader("not json"), &stderr); err != nil {
		t.Errorf("HANDCAR_STOP=allow: %v", err)
	}
	t.Setenv("HANDCAR_STOP", "")
	if err := runStopHook(strings.NewReader("not json"), &stderr); err == nil || errors.Is(err, errHookAsked) {
		t.Errorf("bad input: %v", err)
	}
}

// The page says that the agent waits only when nothing is left to wake it.
// The review's server and the learner last as long as the review, so they do
// not count.
func TestStopHook_NothingLeftToWakeIt(t *testing.T) {
	store, id, repo := waitingRun(t)
	server := map[string]any{"type": "shell", "command": "cd /app && handcar --agent --next \"Commit\" . > /tmp/log 2>&1"}
	learner := map[string]any{"type": "subagent", "description": "Handcar learner"}
	if !strings.Contains(skillMD, "`"+learnerName+"`") {
		t.Error("the skill gives the learner another name")
	}
	for name, tc := range map[string]struct {
		more map[string]any
		want bool
	}{
		"nothing runs":           {nil, true},
		"the server and learner": {map[string]any{"background_tasks": []any{server, learner}}, true},
		"stopped a second time":  {map[string]any{"stop_hook_active": true}, true},
		"tests run":              {map[string]any{"background_tasks": []any{server, map[string]any{"type": "shell", "command": "go test ./..."}}}, false},
		"a watch runs":           {map[string]any{"background_tasks": []any{map[string]any{"type": "shell", "command": "handcar watch --out x"}}}, false},
		"a run goes on":          {map[string]any{"background_tasks": []any{map[string]any{"type": "shell", "command": "handcar exec resume --agent r-1"}}}, false},
		"another agent works":    {map[string]any{"background_tasks": []any{map[string]any{"type": "subagent", "description": "Review the diff"}}}, false},
		"another agent learns":   {map[string]any{"background_tasks": []any{map[string]any{"type": "subagent", "description": "Learn how the login works"}}}, false},
		"a wake-up is planned":   {map[string]any{"session_crons": []any{map[string]any{"id": "c"}}}, false},
	} {
		review.EndWaits(store.Dir(id), "s1", 0, review.WaitTurn)
		var stderr bytes.Buffer
		if err := runStopHook(strings.NewReader(waitingInput(t, "Stop", "s1", repo, tc.more)), &stderr); err != nil || stderr.Len() > 0 {
			t.Fatalf("%s: err %v stderr %q", name, err, stderr.String())
		}
		if got := waits(store.Dir(id)); got != tc.want {
			t.Errorf("%s: waits %v, want %v", name, got, tc.want)
		}
	}
}

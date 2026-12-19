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

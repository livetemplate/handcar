package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/review"
)

func readStatus(t *testing.T, dir string) review.LLMStatus {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ".handcar", review.LLMStatusFileName))
	if err != nil {
		t.Fatalf("read status: %v", err)
	}
	var s review.LLMStatus
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("parse status: %v", err)
	}
	return s
}

func TestRunStatus(t *testing.T) {
	dir := t.TempDir()

	// working + multi-word message (joined).
	if err := runStatus([]string{"--out", dir, "working", "Applying", "your", "review"}); err != nil {
		t.Fatalf("runStatus working: %v", err)
	}
	if s := readStatus(t, dir); s.State != "working" || s.Message != "Applying your review" {
		t.Errorf("got %+v, want working / \"Applying your review\"", s)
	}

	// done with no message (message omitted from JSON).
	if err := runStatus([]string{"--out", dir, "done"}); err != nil {
		t.Fatalf("runStatus done: %v", err)
	}
	if s := readStatus(t, dir); s.State != "done" || s.Message != "" {
		t.Errorf("got %+v, want done / empty message", s)
	}

	// an unknown state is rejected.
	if err := runStatus([]string{"--out", dir, "bogus"}); err == nil {
		t.Error("expected error for unknown state")
	}
	// no state is a usage error.
	if err := runStatus([]string{"--out", dir}); err == nil {
		t.Error("expected error when no state given")
	}
}

// TestRunStatus_FreeTextAndLateFlags: the message is free text (it doubles as the
// version changelog), so a dash-led line ("- fixed X") stays in it, and --out after the
// message is still honoured rather than swallowed into the text.
func TestRunStatus_FreeTextAndLateFlags(t *testing.T) {
	dir := t.TempDir()
	if err := runStatus([]string{"done", "- fixed X", "--out", dir}); err != nil {
		t.Fatalf("runStatus: %v", err)
	}
	if s := readStatus(t, dir); s.State != "done" || s.Message != "- fixed X" {
		t.Errorf("got %+v, want done / \"- fixed X\"", s)
	}
}

// With --for, the text is a note on that comment, and the status stays as it
// was. An unknown id, another kind of item and an empty note are refused.
func TestProgress_Command(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, ".handcar")
	mustWriteFile(t, filepath.Join(store, "suggestions.jsonl"), []byte(`{"id":"s1","file":"a.go","from_line":1,"to_line":1,"original":"a","proposed":"b"}`+"\n"))
	if err := csv.NewWriter(filepath.Join(store, review.CommentsFileName)).Write([]csv.Row{{ID: "c1", File: "a.go", FromLine: 1, ToLine: 1, Body: "rename"}}); err != nil {
		t.Fatal(err)
	}
	if err := runStatus([]string{"--out", dir, "--for", "c1", "Updating", "the callers."}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(store, review.ProgressFileName))
	if err != nil || !strings.Contains(string(data), `"target_id":"c1","body":"Updating the callers."`) {
		t.Fatalf("notes %q err %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(store, review.LLMStatusFileName)); !os.IsNotExist(err) {
		t.Error("a note changed the status")
	}
	for name, args := range map[string][]string{
		"unknown id":   {"--for", "nope", "x"},
		"a suggestion": {"--for", "s1", "x"},
		"no note":      {"--for", "c1"},
	} {
		if err := runStatus(append([]string{"--out", dir}, args...)); err == nil {
			t.Errorf("%s passes", name)
		}
	}
}

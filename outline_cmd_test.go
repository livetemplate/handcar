package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/review"
)

func TestRunOutline(t *testing.T) {
	repo := t.TempDir()
	doc := filepath.Join(repo, "doc.md")
	store := storeDirFor(repo, doc)
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"doc.md": "# Plan\n\nText.\n\n## Risks\n\nOne.\n", "other.md": "# Other\n", "code.go": "package x\n"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	csvPath := filepath.Join(store, review.CommentsFileName)
	if err := review.WriteSessionScope(csvPath, "doc.md"); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(t.TempDir(), "outline.json")
	send := func(text string) (string, error) {
		if err := os.WriteFile(payload, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		var err error
		out := captureStdout(t, func() { err = runOutline([]string{"--out", store, "--file", payload}) })
		return out, err
	}
	const good = `{"file":"doc.md","sections":[{"line":1,"says":"The plan in one line."},{"line":5,"says":"One thing can go wrong."}]}`
	if _, err := send(good); err == nil || !strings.Contains(err.Error(), "no review is open") {
		t.Errorf("with no review open: %v", err)
	}
	if err := writeServerRecord(filepath.Join(store, serverPIDFileName), store, serverRecord{PID: os.Getpid(), Repo: repo}); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		`{"file":"doc.md","sections":[]}`:                                     "no sections",
		`{"file":"doc.md","sections":[{"line":2,"says":"x"}]}`:                "not a heading",
		`{"file":"doc.md","sections":[{"line":1,"says":" "}]}`:                "is empty",
		`{"file":"other.md","sections":[{"line":1,"says":"x"}]}`:              "not in this review",
		`{"file":"code.go","sections":[{"line":1,"says":"x"}]}`:               "not a Markdown document",
		`{"file":"../doc.md","sections":[{"line":1,"says":"x"}]}`:             "not in this review",
		"[" + good + `,{"file":"doc.md","sections":[{"line":9,"says":"x"}]}]`: "not a heading",
	} {
		if _, err := send(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error with %q", text, err, want)
		}
	}
	if _, err := os.Stat(review.OutlinePath(csvPath)); !os.IsNotExist(err) {
		t.Errorf("a refused payload was saved (%v)", err)
	}
	out, err := send(good)
	if err != nil || !strings.Contains(out, "saved 2 lines for doc.md") {
		t.Fatalf("%q, %v", out, err)
	}
	if b, err := os.ReadFile(review.OutlinePath(csvPath)); err != nil || strings.Count(string(b), "\n") != 1 || !strings.Contains(string(b), "One thing can go wrong.") {
		t.Errorf("saved %q (%v)", b, err)
	}
}

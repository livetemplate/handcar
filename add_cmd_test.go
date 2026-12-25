package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/review"
)

func TestAdd(t *testing.T) {
	repo := t.TempDir()
	doc := filepath.Join(repo, "doc.md")
	store := storeDirFor(repo, doc)
	for _, dir := range []string{store, filepath.Join(repo, "sub"), filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "far.md")
	for _, f := range []string{doc, outside, filepath.Join(repo, "sub", "system.md"), filepath.Join(repo, ".git", "config")} {
		if err := os.WriteFile(f, []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	csvPath := filepath.Join(store, review.CommentsFileName)
	if err := review.WriteSessionScope(csvPath, "doc.md"); err != nil {
		t.Fatal(err)
	}
	system := filepath.Join(repo, "sub", "system.md")
	add := func(args ...string) error {
		var err error
		captureStdout(t, func() { err = runAdd(append([]string{"--out", store}, args...)) })
		return err
	}
	if err := add("--title", "System", system); err == nil || !strings.Contains(err.Error(), "no review is open") {
		t.Errorf("with no review open: %v", err)
	}
	if err := writeServerRecord(filepath.Join(store, serverPIDFileName), store, serverRecord{PID: os.Getpid(), Repo: repo}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"no title", "--title", []string{system}},
		{"a long title", "a button holds", []string{"--title", strings.Repeat("é", maxAddTitle+1), system}},
		{"no file", "one file", []string{"--title", "System"}},
		{"a missing file", "no such file", []string{"--title", "System", "nope.md"}},
		{"a folder", "not a file", []string{"--title", "System", filepath.Join(repo, "sub")}},
		{"outside the review", "outside this review", []string{"--title", "System", outside}},
		{"the document itself", "is what this review is of", []string{"--title", "System", doc}},
		{"git's own file", "own files", []string{"--title", "System", filepath.Join(repo, ".git", "config")}},
	} {
		if err := add(tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error with %q", tc.name, err, tc.want)
		}
	}
	if got := review.LoadAdded(csvPath); len(got) != 0 {
		t.Fatalf("a refused file was added: %+v", got)
	}
	// A path from the review's folder works from anywhere, and a second run
	// changes the title.
	for _, args := range [][]string{{"--title", "System", system}, {"--title", " System\n today ", "sub/system.md"}} {
		if err := add(args...); err != nil {
			t.Fatal(err)
		}
	}
	if got := review.LoadAdded(csvPath); len(got) != 1 || got[0].File != "sub/system.md" || got[0].Title != "System today" {
		t.Errorf("added %+v, want sub/system.md as \"System today\"", got)
	}
}

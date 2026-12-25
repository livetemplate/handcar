package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/review"
)

// combineFixture is a review of f, "one\ntwo\nthree\n", with two comments, and a
// function that writes a part file.
func combineFixture(t *testing.T) (dir string, part func(name, body string) string) {
	t.Helper()
	dir = t.TempDir()
	seedStore(t, dir, []csv.Row{row("c1"), row("c2")})
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	parts := t.TempDir()
	return dir, func(name, body string) string {
		path := filepath.Join(parts, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// checkID runs combine without --write and returns the id it prints.
func checkID(t *testing.T, args ...string) string {
	t.Helper()
	var err error
	out := captureStdout(t, func() { err = runCombine(args) })
	if err != nil {
		t.Fatalf("combine: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`(?m)^CHECK\s+(\S+)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no CHECK line in:\n%s", out)
	}
	return m[1]
}

// The files and the done marks both wait for --write, and come together.
func TestCombine_CheckThenWrite(t *testing.T) {
	dir, part := combineFixture(t)
	a := part("a", `{"comments":["c1"],"edits":[{"file":"f","from_line":1,"original":"one","proposed":"ONE"}]}`)
	b := part("b", `{"comments":["c2"],"edits":[{"file":"f","from_line":3,"original":"three","proposed":"THREE"}]}`)
	marks := filepath.Join(dir, ".handcar", review.ProcessedFileName)

	id := checkID(t, "--out", dir, a, b)
	if got := fileText(t, filepath.Join(dir, "f")); got != "one\ntwo\nthree\n" {
		t.Errorf("the check changed the file: %q", got)
	}
	if got := fileText(t, marks); got != "" {
		t.Errorf("the check marked comments done: %q", got)
	}
	copied := filepath.Join(dir, ".handcar", combinedDir, "f")
	if got := fileText(t, copied); got != "ONE\ntwo\nTHREE\n" {
		t.Errorf("combined copy = %q", got)
	}

	if err := runCombine([]string{"--out", dir, "--write", id, a, b}); err != nil {
		t.Fatalf("combine --write: %v", err)
	}
	if got := fileText(t, filepath.Join(dir, "f")); got != "ONE\ntwo\nTHREE\n" {
		t.Errorf("written = %q", got)
	}
	if got := fileText(t, marks); !strings.Contains(got, `"c1"`) || !strings.Contains(got, `"c2"`) {
		t.Errorf("marks = %q, want c1 and c2", got)
	}
	if _, err := os.Stat(filepath.Dir(copied)); !os.IsNotExist(err) {
		t.Errorf("the combined copies are left behind: %v", err)
	}
}

// A result nobody read is not written: an edit, or a file, changed after the check.
func TestCombine_WriteNeedsTheCheckedResult(t *testing.T) {
	body := `{"comments":["c1"],"edits":[{"file":"f","from_line":1,"original":"one","proposed":"ONE"}]}`
	for name, change := range map[string]func(t *testing.T, dir, path string){
		"the edit": func(t *testing.T, _, path string) {
			if err := os.WriteFile(path, []byte(strings.Replace(body, "ONE", "UNO", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"the comment": func(t *testing.T, dir, _ string) {
			r := row("c1")
			r.Body = "something else"
			seedStore(t, dir, []csv.Row{r, row("c2")})
		},
		"the file": func(t *testing.T, dir, _ string) {
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte("one\ntyped\nthree\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, part := combineFixture(t)
			a := part("a", body)
			id := checkID(t, "--out", dir, a)
			change(t, dir, a)
			before := fileText(t, filepath.Join(dir, "f"))
			err := runCombine([]string{"--out", dir, "--write", id, a})
			if err == nil || !strings.Contains(err.Error(), "changed since the result") {
				t.Errorf("err = %v, want a refusal", err)
			}
			if got := fileText(t, filepath.Join(dir, "f")); got != before {
				t.Errorf("a refused write changed the file: %q", got)
			}
			if got := fileText(t, filepath.Join(dir, ".handcar", review.ProcessedFileName)); got != "" {
				t.Errorf("a refused write marked comments done: %q", got)
			}
		})
	}
}

// Every part that has to go back is named, in one call.
func TestCombine_NamesPartsToSendBack(t *testing.T) {
	dir, part := combineFixture(t)
	a := part("a", `{"comments":["c1"],"edits":[{"file":"f","from_line":1,"original":"one\ntwo","proposed":"ONE"}]}`)
	b := part("b", `{"comments":["nope"],"edits":[{"file":"f","from_line":2,"original":"two","proposed":"TWO"}]}`)
	c := part("c", `{"edits":[{"file":"f","from_line":3,"original":"three","proposed":"THREE"}]}`)
	var err error
	out := captureStdout(t, func() { err = runCombine([]string{"--out", dir, a, b, c}) })
	if err == nil {
		t.Fatal("parts that clash should fail")
	}
	for _, want := range []string{"SEND BACK  b: f line 2 is also changed by part a", "SEND BACK  b: comment nope needs no work now", `SEND BACK  c: "comments" is empty`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// --in points at the files when the review shows a copy of them.
func TestCombine_InAnotherFolder(t *testing.T) {
	dir, part := combineFixture(t)
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "f"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := part("a", `{"comments":["c1"],"edits":[{"file":"f","from_line":1,"original":"one","proposed":"ONE"}]}`)
	id := checkID(t, "--out", dir, "--in", work, a)
	if err := runCombine([]string{"--out", dir, "--in", work, "--write", id, a}); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, filepath.Join(work, "f")); got != "ONE\n" {
		t.Errorf("work copy = %q", got)
	}
	if got := fileText(t, filepath.Join(dir, "f")); got != "one\ntwo\nthree\n" {
		t.Errorf("the review's copy changed: %q", got)
	}
}

package combine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func root(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func edit(file string, line int, original, proposed string) Edit {
	return Edit{File: file, FromLine: line, Original: original, Proposed: &proposed}
}

// openAll is the review's open comments: one for each part name the tests use.
var openAll = map[string]string{"c-x": "x", "c-y": "y", "c-z": "z"}

func part(name string, edits ...Edit) Part {
	return Part{Name: name, Comments: []string{"c-" + name}, Edits: edits}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The edits of all parts land in one result, whatever lines each adds or takes
// away, and no file changes before Write.
func TestCombine_LaysPartsTogether(t *testing.T) {
	for _, tc := range []struct {
		name, before, want string
		parts              []Part
	}{
		{"grow, delete and change", "a\nb\nc\nd\n", "a1\na2\nc\nD\n", []Part{
			part("x", edit("f", 4, "d", "D")),
			part("y", edit("f", 1, "a", "a1\na2\n"), edit("f", 2, "b", ""))}},
		{"touching lines do not overlap", "a\nb\n", "A\nB\n", []Part{
			part("x", edit("f", 1, "a", "A")), part("y", edit("f", 2, "b", "B"))}},
		{"a wrong line number, text that stands there once", "a\nb\nc\n", "a\nB\nc\n", []Part{
			part("x", edit("f", 9, "b\n", "B"))}},
		{"no line break at the end stays so", "a\nb", "a\nB\nC", []Part{
			part("x", edit("f", 2, "b", "B\nC\n"))}},
		{"windows line endings stay so", "a\r\nb\r\n", "a\r\nB\r\nC\r\n", []Part{
			part("x", edit("f", 2, "b", "B\nC"))}},
		{"windows line endings, no line break at the end", "a\r\nb", "a\r\nB\r\nC", []Part{
			part("x", edit("f", 2, "b", "B\nC"))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := root(t, map[string]string{"f": tc.before})
			res, problems, err := Combine(dir, openAll, tc.parts)
			if err != nil || len(problems) > 0 {
				t.Fatalf("Combine: %v %v", err, problems)
			}
			if got := string(res.Files[0].After); got != tc.want {
				t.Errorf("combined = %q, want %q", got, tc.want)
			}
			if got := read(t, filepath.Join(dir, "f")); got != tc.before {
				t.Errorf("Combine changed the file: %q", got)
			}
			if err := res.Write(); err != nil {
				t.Fatal(err)
			}
			if got := read(t, filepath.Join(dir, "f")); got != tc.want {
				t.Errorf("written = %q, want %q", got, tc.want)
			}
		})
	}
}

// Each problem names the part that has to change.
func TestCombine_Problems(t *testing.T) {
	outside := root(t, map[string]string{"secret": "s\n"})
	dir := root(t, map[string]string{"f": "a\nb\nc\nb\n", ".handcar/comments.csv": "id\n", ".git/config": "x\n"})
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ro"), []byte("a\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	settled, none := part("x", edit("f", 1, "a", "A")), part("x", edit("f", 1, "a", "A"))
	settled.Comments, none.Comments = []string{"c-done"}, nil
	same := part("y", edit("f", 3, "c", "D"))
	same.Comments = []string{"c-x"}
	for _, tc := range []struct {
		name, part, want string
		parts            []Part
	}{
		{"two parts change one line", "y", "also changed by part x", []Part{
			part("x", edit("f", 1, "a\nb\nc", "A")), part("y", edit("f", 3, "c", "C"))}},
		{"a long edit covers a later one", "z", "also changed by part x", []Part{
			part("x", edit("f", 1, "a\nb\nc\nb", "A")), part("z", edit("f", 4, "b", "B"))}},
		{"one part changes a line twice", "x", "two of its edits", []Part{
			part("x", edit("f", 1, "a", "A"), edit("f", 1, "a", "Z"))}},
		{"one comment in two parts", "y", "also in part x", []Part{part("x", edit("f", 1, "a", "A")), same}},
		{"the text is gone", "x", "not in the file", []Part{part("x", edit("f", 1, "gone", "A"))}},
		{"the text is there twice", "x", "more than once", []Part{part("x", edit("f", 3, "b", "B"))}},
		{"no original", "x", "is empty", []Part{part("x", edit("f", 1, "", "B"))}},
		{"no proposed", "x", "is missing", []Part{part("x", Edit{File: "f", FromLine: 1, Original: "a"})}},
		{"no edits", "x", "no edits", []Part{part("x")}},
		{"edits that change nothing", "x", "change nothing", []Part{part("x", edit("f", 1, "a", "a\n")), part("y", edit("f", 3, "c", "C"))}},
		{"a read-only copy", "x", "--in", []Part{part("x", edit("ro", 1, "a", "A"))}},
		{"a comment that is not open", "x", "needs no work now", []Part{settled}},
		{"no comments", "x", "is empty", []Part{none}},
		{"a new file", "x", "does not exist", []Part{part("x", edit("new", 1, "a", "A"))}},
		{"above the folder", "x", "not a path inside", []Part{part("x", edit("../f", 1, "a", "A"))}},
		{"a link that leads out", "x", "leads outside", []Part{part("x", edit("link", 1, "s", "A"))}},
		{"the review's store", "x", "not a reviewed file", []Part{part("x", edit(".handcar/comments.csv", 1, "id", "A"))}},
		{"git's folder", "x", "not a reviewed file", []Part{part("x", edit(".git/config", 1, "x", "A"))}},
		{"one name for two parts", "x", "same name", []Part{part("x", edit("f", 1, "a", "A")), part("x", edit("f", 3, "c", "C"))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems, err := Combine(dir, openAll, tc.parts)
			if err != nil {
				t.Fatal(err)
			}
			if len(problems) != 1 || problems[0].Part != tc.part || !strings.Contains(problems[0].Text, tc.want) {
				t.Errorf("problems = %v, want one for %s with %q", problems, tc.part, tc.want)
			}
		})
	}
}

// Two names of one file are one file: edits through a link and through the file
// itself still meet, and the link stays a link.
func TestCombine_LinkToAFile(t *testing.T) {
	dir := root(t, map[string]string{"f": "a\nb\n"})
	if err := os.Symlink("f", filepath.Join(dir, "l")); err != nil {
		t.Fatal(err)
	}
	if _, problems, _ := Combine(dir, openAll, []Part{part("x", edit("f", 1, "a", "A")), part("y", edit("l", 1, "a", "Z"))}); len(problems) != 1 {
		t.Errorf("problems = %v, want the two names seen as one file", problems)
	}
	res, problems, err := Combine(dir, openAll, []Part{part("y", edit("l", 1, "a", "Z"))})
	if err != nil || len(problems) > 0 {
		t.Fatal(err, problems)
	}
	if err := res.Write(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(dir, "l")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v %v", fi, err)
	}
	if got := read(t, filepath.Join(dir, "f")); got != "Z\nb\n" {
		t.Errorf("f = %q", got)
	}
}

// Write leaves every file alone when one of them changed.
func TestWrite_RefusesChangedFile(t *testing.T) {
	dir := root(t, map[string]string{"a": "a\n", "b": "b\n"})
	res, _, err := Combine(dir, openAll, []Part{part("x", edit("a", 1, "a", "A"), edit("b", 1, "b", "B"))})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b"), []byte("typed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := res.Write(); err == nil || !strings.Contains(err.Error(), "b changed just now") {
		t.Errorf("Write = %v, want a refusal that names b", err)
	}
	if a, b := read(t, filepath.Join(dir, "a")), read(t, filepath.Join(dir, "b")); a != "a\n" || b != "typed\n" {
		t.Errorf("a refused write changed a file: %q %q", a, b)
	}
}

// The id names the folder and what each comment asks for, not the edits alone.
func TestCombine_ID(t *testing.T) {
	files := map[string]string{"f": "a\n"}
	dir, other := root(t, files), root(t, files)
	parts := []Part{part("x", edit("f", 1, "a", "A"))}
	id := func(dir string, open map[string]string) string {
		t.Helper()
		res, problems, err := Combine(dir, open, parts)
		if err != nil || len(problems) > 0 {
			t.Fatal(err, problems)
		}
		return res.ID
	}
	first := id(dir, openAll)
	if again := id(dir, openAll); again != first {
		t.Errorf("the same input gave two ids: %s %s", first, again)
	}
	if id(other, openAll) == first {
		t.Error("another folder has the same id")
	}
	if id(dir, map[string]string{"c-x": "x, but shorter"}) == first {
		t.Error("a comment with new text has the same id")
	}
}

package skills

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/library"
)

// oldAndNew is a machine that used the tool under both names: each folder has
// learnings of its own, and the old one's sync installed the skills.
func oldAndNew(t *testing.T) (env Env, old string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	old = filepath.Join(root, "prereview")
	for _, l := range []library.Learning{
		{ID: "l000000000001", Text: "Lead with the point.", Scope: "Product docs", Status: library.StatusAccepted},
		{ID: "l000000000002", Text: "Say it once.", Status: library.StatusAccepted, Judge: "---\nkind: judge\nname: say-it-once\n---\nIs each thing said once?"},
		{ID: "l000000000003", Text: "Use emoji.", Status: library.StatusRejected},
		{ID: "l000000000004", Text: "Draw a picture.", Status: library.StatusAccepted},
		{ID: "l000000000005", Text: "Old words.", Status: library.StatusAccepted},
	} {
		l.CreatedAt, l.UpdatedAt, l.Machine = "2026-11-01T00:00:00Z", "2026-11-01T00:00:00Z", "m"
		appendLearning(t, old, l)
	}
	if err := CreateSkill(old, "Product docs", "Product docs"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(old, "checks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "checks", "mine.yml"), []byte("extends: existence\ntokens: [foo]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(Env{LibDir: old, Home: home}, library.LoadLearnings(old)); err != nil {
		t.Fatal(err)
	}
	env = Env{LibDir: filepath.Join(root, "handcar"), Home: home}
	for _, l := range []library.Learning{
		{ID: "l000000000005", Text: "Newer words.", Status: library.StatusAccepted},
		{ID: "l000000000006", Text: "draw a  picture", Status: library.StatusAccepted},
	} {
		l.CreatedAt, l.UpdatedAt, l.Machine = "2026-12-01T00:00:00Z", "2026-12-01T00:00:00Z", "m"
		appendLearning(t, env.LibDir, l)
	}
	return env, old
}

func appendLearning(t *testing.T, dir string, l library.Learning) {
	t.Helper()
	if err := library.Append(filepath.Join(dir, library.LearningsFile), l); err != nil {
		t.Fatal(err)
	}
}

// tree is every file under dir, by path, with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLibrary_OldRulesCopied(t *testing.T) {
	env, old := oldAndNew(t)
	before := tree(t, old)
	c, done, err := CopyOld(env, old)
	if err != nil || !done {
		t.Fatalf("CopyOld = %v, %v", done, err)
	}
	if len(c.IDs) != 3 {
		t.Errorf("copied %v, want the two new accepted rules and the rejected one", c.IDs)
	}
	if n := c.Approved(env.LibDir); n != 2 {
		t.Errorf("%d of them approved, want 2", n)
	}
	ls := library.LoadLearnings(env.LibDir)
	if _, err := Sync(env, ls); err != nil {
		t.Fatal(err)
	}

	// What an agent loads: the installed skills, not the library's records.
	writing := read(t, filepath.Join(env.Home, ".claude", "skills", "learned-writing", "SKILL.md"))
	for _, want := range []string{"Say it once.", "Newer words.", "draw a picture"} {
		if !strings.Contains(writing, want) {
			t.Errorf("the installed Writing skill lacks %q:\n%s", want, writing)
		}
	}
	for _, not := range []string{"Old words.", "Draw a picture.", "Use emoji."} {
		if strings.Contains(writing, not) {
			t.Errorf("the installed Writing skill has %q", not)
		}
	}
	if docs := read(t, filepath.Join(env.Home, ".claude", "skills", SlugID("Product docs"), "SKILL.md")); !strings.Contains(docs, "Lead with the point.") {
		t.Errorf("the skill the reviewer created is gone:\n%s", docs)
	}
	for _, p := range []string{filepath.Join(env.LearnedDir(), "learned-l000000000002.md"), filepath.Join(env.LibDir, "checks", "mine.yml")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("check not brought over: %v", err)
		}
	}

	after := tree(t, old)
	if len(after) != len(before) {
		t.Errorf("the old folder has %d files, had %d", len(after), len(before))
	}
	for p, was := range before {
		if after[p] != was {
			t.Errorf("the old folder's %s changed", p)
		}
	}

	// Once: a rule deleted here later does not come back at the next launch.
	if _, done, err := CopyOld(env, old); done || err != nil {
		t.Errorf("a second CopyOld = %v, %v; want nothing to do", done, err)
	}
}

func TestLibrary_RejectedStaysOut(t *testing.T) {
	env, old := oldAndNew(t)
	if _, _, err := CopyOld(env, old); err != nil {
		t.Fatal(err)
	}
	for _, l := range library.LoadLearnings(env.LibDir) {
		if l.ID == "l000000000003" {
			if l.Status != library.StatusRejected {
				t.Fatalf("the rejected rule came back as %s", l.Status)
			}
			return
		}
	}
	t.Fatal("the rejection is lost, so a learner could propose the rule again")
}

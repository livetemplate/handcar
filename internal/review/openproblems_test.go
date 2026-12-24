package review

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The box follows the document, and once closed it stays closed for the
// review: also on another tab and after a relaunch, until a launch finds
// something else.
func TestOpenProblems(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "doc.md")
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(doc, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stands := func(all []string) func(string) []string {
		return func(text string) []string {
			return slices.DeleteFunc(slices.Clone(all), func(p string) bool { return !strings.Contains(text, p) })
		}
	}
	launch := func(all ...string) *HandcarController {
		return &HandcarController{RepoPath: dir, SingleFile: "doc.md", CSVPath: filepath.Join(dir, ".handcar", "comments.csv"),
			OpenProblems: NewOpenProblems(all, stands(all))}
	}
	if err := os.MkdirAll(filepath.Join(dir, ".handcar"), 0o755); err != nil {
		t.Fatal(err)
	}
	shows := func(c *HandcarController, want ...string) {
		t.Helper()
		var st HandcarState
		c.applyOpenProblems(&st)
		if !slices.Equal(st.OpenProblems, want) {
			t.Errorf("the page shows %q, want %q", st.OpenProblems, want)
		}
	}
	put("one two")
	c := launch("one", "two")
	shows(c, "one", "two")
	put("two, longer")
	shows(c, "two")
	var tab HandcarState
	c.applyOpenProblems(&tab)
	st, err := c.DismissOpenProblems(tab, regionCtx("dismissOpenProblems", nil))
	if err != nil || len(st.OpenProblems) != 0 {
		t.Fatalf("dismissed: %q %v", st.OpenProblems, err)
	}
	shows(c)
	shows(launch("one", "two"))
	shows(launch("longer"), "longer")
	// What a later check finds comes in while the page is open.
	late := launch()
	shows(late)
	late.ShowOpenProblems([]string{"two", "gone"}, stands([]string{"two", "gone"}))
	shows(late, "two")
	// Dismiss closes what the tab shows, not a list that came in since then.
	tab = HandcarState{}
	late.applyOpenProblems(&tab)
	late.ShowOpenProblems([]string{"longer"}, stands([]string{"longer"}))
	if st, err = late.DismissOpenProblems(tab, regionCtx("dismissOpenProblems", nil)); err != nil || !slices.Equal(st.OpenProblems, []string{"longer"}) {
		t.Errorf("after a late Dismiss the page shows %q %v", st.OpenProblems, err)
	}
	shows(late, "longer")
	shows(&HandcarController{RepoPath: dir})
}

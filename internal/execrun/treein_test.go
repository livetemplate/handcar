package execrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
)

// TestTreeIn_StoreLeftOut makes the tree of a folder that holds a review's
// store, with .gitignore matching it and without. Git exits 1 on an exclude
// pathspec that names an ignored folder that is there, so the tree must come
// out with neither an error nor the store.
func TestTreeIn_StoreLeftOut(t *testing.T) {
	for _, ignored := range []bool{true, false} {
		repo := execruntest.GitRepo(t)
		if ignored {
			if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".handcar/\n.prereview/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			execruntest.Git(t, repo, "add", ".gitignore")
			execruntest.Git(t, repo, "commit", "-q", "-m", "ignore")
		}
		for _, dir := range []string{".handcar", ".prereview"} {
			if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, dir, "comments.csv"), []byte("id\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("two\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		tree, err := treeIn(t.Context(), repo, filepath.Join(t.TempDir(), "index"))
		if err != nil {
			t.Fatalf("ignored=%v: %v", ignored, err)
		}
		files := execruntest.Git(t, repo, "ls-tree", "-r", "--name-only", tree)
		if strings.Contains(files, ".handcar") || strings.Contains(files, ".prereview") {
			t.Errorf("ignored=%v: the store is in the tree:\n%s", ignored, files)
		}
		if !strings.Contains(files, "b.txt") {
			t.Errorf("ignored=%v: the new file is not in the tree:\n%s", ignored, files)
		}
	}
}

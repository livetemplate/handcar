//go:build browser

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// A document whose tries are used opens with what is still open at its top, on
// a phone too.
func TestE2E_DocumentShownWithOpenProblems(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "doc.md")
	if err := os.WriteFile(doc, []byte("# The login\n\nIn order to help, a failed login is tried once more.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for try := 1; try <= 2; try++ {
		cmd := exec.Command(prereviewBinary(t), "--agent", "--port", "0", "--host", "127.0.0.1", "--no-update", doc)
		cmd.Env = prefsIsolatedEnv(doc)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "HELD") {
			t.Fatalf("try %d was not held: %v\n%s", try, err, out)
		}
	}
	p := bootChromeAgainstRepo(t, doc, 390, 844, "--agent", "--no-update")
	diag := captureDiag(t, p)
	var notice string
	var overflow bool
	if err := chromedp.Run(p.ctx); err != nil { // starts the browser, which then outlives the wait below
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(p.ctx, 20*time.Second)
	defer stop()
	if err := chromedp.Run(ctx,
		chromedp.EmulateViewport(390, 844),
		chromedp.Navigate(p.url),
		chromedp.WaitVisible(".open-problems", chromedp.ByQuery),
		chromedp.Text(".open-problems", &notice, chromedp.ByQuery),
		chromedp.Evaluate("document.documentElement.scrollWidth > window.innerWidth", &overflow),
	); err != nil {
		t.Fatalf("%v%s", err, diag())
	}
	if !strings.Contains(notice, "Shown with open problems") || !strings.Contains(notice, "stock phrase") {
		t.Errorf("the notice says %q%s", notice, diag())
	}
	if overflow {
		t.Error("the page is wider than the phone")
	}
}

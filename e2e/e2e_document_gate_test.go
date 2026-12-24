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

// A document whose tries are used opens with one line that says how much is
// still open, on a phone too. A tap opens the list. A problem goes when the
// agent fixes it, and Dismiss closes the box for good.
func TestE2E_DocumentShownWithOpenProblems(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "doc.md")
	if err := os.WriteFile(doc, []byte(openText(24)), 0o644); err != nil {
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
	if err := chromedp.Run(p.ctx); err != nil { // starts the browser, which then outlives the wait below
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(p.ctx, 20*time.Second)
	defer stop()
	if err := chromedp.Run(ctx,
		chromedp.EmulateViewport(390, 844),
		chromedp.Navigate(p.url),
		chromedp.WaitVisible(".open-problems", chromedp.ByQuery),
	); err != nil {
		t.Fatalf("%v%s", err, diag())
	}
	waitLive(t, p, "the document", diag)
	summary := `document.querySelector('.open-problems summary').textContent.trim()`
	height := `Math.round(document.querySelector('.open-problems').getBoundingClientRect().height)`
	if got := evalStr(t, p, summary); got != "24 open problems in this document" {
		t.Errorf("the line says %q%s", got, diag())
	}
	if h := evalInt(t, p, height); h > 60 {
		t.Errorf("closed, the box is %dpx tall, want one line%s", h, diag())
	}
	captureShot(t, p.ctx, "open-problems-closed")
	if err := chromedp.Run(p.ctx, chromedp.Click(".open-problems summary", chromedp.ByQuery), chromedp.WaitVisible(".open-problems li", chromedp.ByQuery)); err != nil {
		t.Fatalf("a tap does not open the list: %v%s", err, diag())
	}
	if notice := evalStr(t, p, `document.querySelector('.open-problems ul').innerText`); !strings.Contains(notice, "stock phrase") {
		t.Errorf("the list says %q%s", notice, diag())
	}
	if h := evalInt(t, p, height); h > 844/2 {
		t.Errorf("open, the box is %dpx of 844%s", h, diag())
	}
	if evalInt(t, p, "document.documentElement.scrollWidth > window.innerWidth ? 1 : 0") != 0 {
		t.Error("the page is wider than the phone")
	}
	captureShot(t, p.ctx, "open-problems-open")

	// The agent fixes all but two: the list follows, and stays open.
	if err := os.WriteFile(doc, []byte(openText(2)), 0o644); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, summary+` === '2 open problems in this document' && document.querySelectorAll('.open-problems li').length === 2 && document.querySelector('.open-problems details').open`, "the fixed problems to go", diag)

	const gone = `!document.querySelector('.open-problems')`
	if err := chromedp.Run(p.ctx, chromedp.Click(`.open-problems button[name="dismissOpenProblems"]`, chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, gone, "the box to close", diag)
	if err := chromedp.Run(p.ctx, chromedp.Reload(), chromedp.WaitVisible(".md-view", chromedp.ByQuery)); err != nil {
		t.Fatal(err)
	}
	waitLive(t, p, "the page again", diag)
	if evalInt(t, p, gone+` ? 1 : 0`) != 1 {
		t.Errorf("a reload brought the box back%s", diag())
	}
}

// openText is a document with n sentences that the checks hold it for.
func openText(n int) string {
	return "# The login\n\n" + strings.Repeat("In order to help, a failed login is tried once more.\n\n", n) + "The end.\n"
}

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

// A document the agent wrote, whose tries are used, opens with what is still
// open among its checks, and with no box above the text, on a phone too. A
// problem goes when the agent fixes it.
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
		cmd := exec.Command(prereviewBinary(t), "--agent", "--port", "0", "--host", "127.0.0.1", "--no-update", "--draft", doc)
		cmd.Env = prefsIsolatedEnv(doc)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "HELD") {
			t.Fatalf("try %d was not held: %v\n%s", try, err, out)
		}
	}
	p := bootChromeAgainstRepo(t, doc, 390, 844, "--agent", "--no-update", "--draft")
	diag := captureDiag(t, p)
	if err := chromedp.Run(p.ctx); err != nil { // starts the browser, which then outlives the wait below
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(p.ctx, 20*time.Second)
	defer stop()
	if err := chromedp.Run(ctx,
		chromedp.EmulateViewport(390, 844),
		chromedp.Navigate(p.url),
		openCheckStrip(),
	); err != nil {
		t.Fatalf("%v%s", err, diag())
	}
	waitLive(t, p, "the document", diag)
	pick := `document.querySelector('.ck-strip-list')?.innerText`
	if got := strings.Join(strings.Fields(evalStr(t, p, pick)), " "); !strings.Contains(got, "Plain words 24") {
		t.Errorf("the failing checks are %q%s", got, diag())
	}
	if n := evalInt(t, p, `document.querySelector('.banner-slot').innerText.trim().length`); n != 0 {
		t.Errorf("a banner is above the document%s", diag())
	}
	captureShot(t, p.ctx, "document-checks")
	clickStripPick(t, p, "Plain words", diag)
	waitJSDiag(t, p, `document.querySelectorAll('.finding-card').length === 24`, "a card at each place", diag)
	if evalInt(t, p, "document.documentElement.scrollWidth > window.innerWidth ? 1 : 0") != 0 {
		t.Error("the page is wider than the phone")
	}
	captureShot(t, p.ctx, "document-checks-open")

	// The agent fixes all but two.
	if err := os.WriteFile(doc, []byte(openText(2)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Run(p.ctx, chromedp.Reload()); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, `document.querySelectorAll('.finding-card').length === 2`, "the fixed problems to go", diag)
}

// An existing document opens at once, with what handcar counts among its checks.
// What a reader finds joins them later, on the open page.
func TestE2E_ExistingDocumentIsReadWhileOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc, read, claude := filepath.Join(dir, "doc.md"), filepath.Join(t.TempDir(), "read"), filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(doc, []byte(openText(1)), 0o644); err != nil {
		t.Fatal(err)
	}
	// This reader answers when the test says so.
	script := "#!/bin/sh\nid=$(grep -m1 '^TEXT ')\nwhile [ ! -e '" + read + "' ]; do sleep 0.1; done\n" +
		`printf '{"result":"%s\\nBIG document: the user may expect three tries\\nNOT CLEAR","is_error":false,"subtype":"success"}\n' "$id"` + "\n"
	if err := os.WriteFile(claude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HANDCAR_EXEC_CLAUDE", claude)
	p := bootChromeAgainstRepo(t, doc, 390, 844, "--agent", "--no-update")
	diag := captureDiag(t, p)
	if err := chromedp.Run(p.ctx,
		chromedp.EmulateViewport(390, 844),
		chromedp.Navigate(p.url),
		openCheckStrip(),
	); err != nil {
		t.Fatalf("%v%s", err, diag())
	}
	waitLive(t, p, "the document", diag)
	picks := `document.querySelector('.ck-strip-list')?.innerText ?? ''`
	if got := evalStr(t, p, picks); !strings.Contains(got, "Plain words") || strings.Contains(got, "New reader") {
		t.Errorf("before the reader is done the failing checks are %q%s", got, diag())
	}
	if err := os.WriteFile(read, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, `(`+picks+`).includes('New reader')`, "what the reader found", diag)
	clickStripPick(t, p, "New reader", diag)
	waitJSDiag(t, p, `[...document.querySelectorAll('.finding-card')].some(c => c.innerText.includes('the user may expect three tries'))`, "the reader's problem on its card", diag)
}

// openText is a document with n sentences that the checks hold it for.
func openText(n int) string {
	return "# The login\n\n" + strings.Repeat("In order to help, a failed login is tried once more.\n\n", n) + "The end.\n"
}

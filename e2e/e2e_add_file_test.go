//go:build browser

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// The agent adds a diagram to the review of one document. Its button comes with
// no reload and no banner, the diagram takes a comment, and the comment reaches
// the agent with the document's. It fits a phone, and a relaunch keeps it.
func TestE2E_AddFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "design.md")
	files := map[string]string{
		"design.md": "# The design\n\nThe web server calls the queue.\n",
		"system.md": "# System today\n\n```mermaid\ngraph TD\n  Web --> Database\n```\n\nFrom web/main.go.\n",
		"costs.md":  "# Costs\n\nOne server.\n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--agent", "--as-is", "--no-update", "--next", "Start building"}
	p := bootChromeAgainstRepo(t, doc, 390, 844, args...)
	diag := captureDiag(t, p)
	open := func() {
		t.Helper()
		if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844), chromedp.Navigate(p.url)); err != nil {
			t.Fatalf("%v%s", err, diag())
		}
		waitLive(t, p, "the document", diag)
	}
	open()
	if n := evalInt(t, p, "document.querySelectorAll('.added-toggle').length"); n != 0 {
		t.Fatalf("a button before anything was added%s", diag())
	}
	comment := func(block, body string) {
		t.Helper()
		if err := chromedp.Run(p.ctx,
			chromedp.Evaluate("document.querySelector("+fmt.Sprintf("%q", block)+").click()", nil),
			chromedp.WaitVisible(".composer textarea", chromedp.ByQuery),
			chromedp.SendKeys(".composer textarea", body, chromedp.ByQuery),
			chromedp.Click("button[name='addComment']", chromedp.ByQuery),
			chromedp.WaitVisible(".inline-comment", chromedp.ByQuery),
		); err != nil {
			t.Fatalf("comment on %s: %v%s", block, err, diag())
		}
	}
	tap := func(js string) {
		t.Helper()
		if err := chromedp.Run(p.ctx, chromedp.Evaluate(js+".click()", nil)); err != nil {
			t.Fatalf("%s: %v%s", js, err, diag())
		}
	}
	comment(".md-rendered[data-from='3']", "which queue?")

	button := "document.querySelector('header.bar .added-toggle')"
	mustCLI(t, p, "add", "--out", p.store, "--title", "System today", filepath.Join(dir, "system.md"))
	waitJSDiag(t, p, button+"?.textContent === 'System today'", "the button, live", diag)
	time.Sleep(1500 * time.Millisecond) // longer than the watcher's poll
	if got := evalStr(t, p, "document.querySelector('.banner-slot').innerText.trim()"); got != "" {
		t.Errorf("a banner came with the button: %q%s", got, diag())
	}
	fits := func(what string) {
		t.Helper()
		for _, w := range []int64{360, 390, 900, 1000, 1100, 1240, 1440, 1920} {
			var problems []string
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(w, 844), chromedp.Sleep(150*time.Millisecond),
				chromedp.Evaluate(fmt.Sprintf("%s(%t)", layoutProblemsJS, w >= 900), &problems)); err != nil {
				t.Fatalf("%s at %dpx: %v%s", what, w, err, diag())
			}
			if w < 390 { // the narrowest phone cuts the title, and nothing else
				problems = slices.DeleteFunc(problems, func(s string) bool { return strings.HasPrefix(s, "toggleAdded: its content is cut off") })
			}
			problems = append(problems, barOverlaps(t, p)...)
			if len(problems) > 0 {
				t.Errorf("%s at %dpx:\n  %s", what, w, strings.Join(problems, "\n  "))
			}
			if w == 390 || w == 1440 {
				captureShot(t, p.ctx, fmt.Sprintf("add-file-%s-%d", strings.ReplaceAll(what, " ", "-"), w))
			}
		}
		if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844), chromedp.Sleep(150*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	fits("the document")

	tap(button)
	waitJSDiag(t, p, "document.querySelector('.md-mermaid svg')?.textContent.includes('Database')", "the diagram", diag)
	if got := evalStr(t, p, button+".getAttribute('aria-pressed')"); got != "true" {
		t.Errorf("the button of the open file is pressed=%q%s", got, diag())
	}
	comment(".md-rendered:has(.md-mermaid)", "the queue is missing here")
	fits("the diagram")
	out, errOut, code := runCLI(t, 10*time.Second, p.binary, "comments", "--out", p.store, "--json")
	if code != 0 || !strings.Contains(out, "which queue?") || !strings.Contains(out, "the queue is missing here") {
		t.Errorf("the agent's list (exit %d %s) lacks a comment:\n%s%s", code, errOut, out, diag())
	}
	waitEvent := time.Now().Add(10 * time.Second)
	for {
		log, _ := os.ReadFile(filepath.Join(p.store, "events.jsonl"))
		lines := strings.Split(strings.TrimSpace(string(log)), "\n")
		if last := lines[len(lines)-1]; strings.Contains(last, "which queue?") && strings.Contains(last, "the queue is missing here") {
			break
		}
		if time.Now().After(waitEvent) {
			t.Fatalf("no snapshot holds both comments:\n%s%s", log, diag())
		}
		time.Sleep(100 * time.Millisecond)
	}
	tap(button)
	waitJSDiag(t, p, "document.querySelector('.md-view')?.innerText.includes('calls the queue')", "the document again", diag)

	// A second file: one button with a menu.
	mustCLI(t, p, "add", "--out", p.store, "--title", "Costs", filepath.Join(dir, "costs.md"))
	waitJSDiag(t, p, button+"?.textContent.trim() === '2 more'", "the menu, live", diag)
	fits("two files")
	tap(button)
	waitJSDiag(t, p, "document.querySelector('.added-menu .tb-dropdown-panel')?.offsetHeight > 0", "the open menu", diag)
	if evalInt(t, p, "(r => r.left < 0 || r.right > innerWidth ? 1 : 0)(document.querySelector('.added-menu .tb-dropdown-panel').getBoundingClientRect())") != 0 {
		t.Errorf("the menu leaves the phone's screen%s", diag())
	}
	captureShot(t, p.ctx, "add-file-menu")
	tap("[...document.querySelectorAll('.added-menu .menu-item')].find(b => b.textContent.includes('Costs'))")
	waitJSDiag(t, p, "document.querySelector('.md-view')?.innerText.includes('One server')", "the second file", diag)

	// The next launch still has both, and their comments.
	_ = p.cmd.Process.Kill()
	_, _ = p.cmd.Process.Wait()
	p = bootChromeAgainstRepo(t, doc, 390, 844, args...)
	diag = captureDiag(t, p)
	open()
	waitJSDiag(t, p, button+"?.textContent.trim() === '2 more'", "the menu after a relaunch", diag)
	if rows := p.readCSV(); len(rows) != 3 {
		t.Errorf("want 2 comments after a relaunch, got %v%s", rows, diag())
	}
}

// barOverlaps names the toolbar's controls that leave the screen or lie on the
// one before them.
func barOverlaps(t *testing.T, p *runningPrereview) []string {
	t.Helper()
	var out []string
	if err := chromedp.Run(p.ctx, chromedp.Evaluate(`(() => {
		const seen = [...document.querySelectorAll('header.bar :is(button, a.tb-btn)')]
			.filter(b => !b.closest('.tb-dropdown-panel') && b.offsetWidth > 0)
			.map(b => ({ name: b.name || b.className, r: b.getBoundingClientRect() })).sort((a, b) => a.r.left - b.r.left);
		return seen.flatMap((c, i) => [
			...(c.r.left < 0 || c.r.right > innerWidth + 0.5 ? [c.name + ' leaves the screen: ' + c.r.left + '-' + c.r.right] : []),
			...(i > 0 && c.r.left < seen[i - 1].r.right - 0.5 && Math.abs(c.r.top - seen[i - 1].r.top) < 10 ? [c.name + ' lies on ' + seen[i - 1].name] : []),
		]);
	})()`, &out)); err != nil {
		t.Fatal(err)
	}
	return out
}

// With a live site in the review too, a phone's bar has no room for the added
// files: the ⋯ menu has them there. A desktop shows both.
func TestE2E_AddFileBesideLive(t *testing.T) {
	repo := setupFixtureRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "system.md"), []byte("# System\n\nOne box.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := newLiveApp(t)
	p := bootChromeCombined(t, repo, app.srv.URL, 390, 844, "--agent", "--next", "Start building")
	diag := captureDiag(t, p)
	pickSurface(t, p, true, diag)
	mustCLI(t, p, "add", "--out", p.store, "--title", "System today", filepath.Join(repo, "system.md"))
	waitJSDiag(t, p, "!!document.querySelector('.added-toggle')", "the added file", diag)
	for _, w := range []int64{390, 412, 900, 1100, 1240, 1460, 1920} {
		if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(w, 844), chromedp.Sleep(150*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if got := barOverlaps(t, p); len(got) > 0 {
			t.Errorf("at %dpx:\n  %s", w, strings.Join(got, "\n  "))
		}
		if shown := evalInt(t, p, "document.querySelector('.added-toggle').offsetWidth > 0 ? 1 : 0") == 1; shown != (w >= 900) {
			t.Errorf("at %dpx the button shows = %v%s", w, shown, diag())
		}
	}
	if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844), chromedp.Evaluate("document.querySelector('button[name=toggleMoreMenu]').click()", nil)); err != nil {
		t.Fatal(err)
	}
	item := "document.querySelector('.more-menu button[name=toggleAdded]')"
	waitJSDiag(t, p, item+"?.innerText.trim() === 'System today'", "the file in the menu", diag)
	captureShot(t, p.ctx, "add-file-live-menu")
	if err := chromedp.Run(p.ctx, chromedp.Evaluate(item+".click()", nil)); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, "document.querySelector('.md-view')?.innerText.includes('One box') && !document.querySelector('.more-menu button[name=toggleAdded]')?.offsetHeight", "the file, with the menu closed", diag)
}

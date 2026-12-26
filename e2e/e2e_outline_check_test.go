//go:build browser

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// After a batch of the agent's edits a reader compares each section with the
// reviewer's line. The section that does not say it is marked in the Outline and
// fails a check, and the reviewer sends it back from there. A script plays the
// agent, and the suite's own reader answers (execruntest.ClearReader).
func TestE2E_OutlineCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   int64
		folder bool
	}{{"desktop", 1300, 900, false}, {"phone", 390, 844, false}, {"folder", 1300, 900, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HANDCAR_EDIT_SETTLE", "1s")
			dir := filepath.Join(t.TempDir(), "docs")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := filepath.Join(dir, "plan.md")
			write := func(risks string) {
				t.Helper()
				if err := os.WriteFile(doc, []byte("# Plan\n\nEmail goes to a queue.\n\n## Design\n\nWorkers take one job.\n\n## Risks\n\n"+risks+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("The queue can be full.")
			target := doc
			if tc.folder {
				target = dir
				if err := os.WriteFile(filepath.Join(dir, "other.md"), []byte("# Other\n\nText.\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"--agent", "--no-update"}
			if !tc.folder {
				args = append(args, "--as-is")
			}
			p := bootChromeAgainstRepo(t, target, int(tc.w), int(tc.h), args...)
			diag := captureDiag(t, p)
			phone := tc.name == "phone"
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(tc.w, tc.h), chromedp.Navigate(p.url)); err != nil {
				t.Fatal(err)
			}
			waitLive(t, p, "the document", diag)
			if tc.folder {
				p.clickFile("plan.md")
			}
			wait := func(what, js string) { t.Helper(); waitJSDiag(t, p, js, what, diag) }
			click := func(js string) {
				t.Helper()
				wait(js, "!!("+js+") && !("+js+").disabled")
				if err := chromedp.Run(p.ctx, chromedp.Evaluate("("+js+").click()", nil)); err != nil {
					t.Fatalf("%s: %v%s", js, err, diag())
				}
				time.Sleep(120 * time.Millisecond)
			}
			button := func(where, text string) string {
				return fmt.Sprintf("[...document.querySelectorAll('%s button')].find(b => b.textContent.trim() === %q)", where, text)
			}
			agent := func(args ...string) string {
				t.Helper()
				out, errOut, code := runCLI(t, 20*time.Second, p.binary, args...)
				if code != 0 {
					t.Fatalf("handcar %v: exit %d\n%s%s", args, code, out, errOut)
				}
				return out
			}
			type item struct{ ID, Body, Request, Check string }
			open := func() []item {
				t.Helper()
				var all []item
				if err := json.Unmarshal([]byte(agent("comments", "--out", p.store, "--json")), &all); err != nil {
					t.Fatal(err)
				}
				return all
			}
			// batch is what the agent does with the first open comment: it edits, marks it
			// done and says that it is done. The reviewer then refreshes.
			batch := func(risks string) {
				t.Helper()
				id := ""
				for end := time.Now().Add(8 * time.Second); id == "" && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
					if all := open(); len(all) > 0 {
						id = all[0].ID
					}
				}
				if id == "" {
					t.Fatalf("the agent has nothing to do%s", diag())
				}
				write(risks)
				agent("done", "--out", p.store, id)
				agent("status", "--out", p.store, "done", "Changed Risks")
				click("document.querySelector('.refresh-prompt button[name=refreshDiff]')")
			}
			// row is what the Outline shows of a section.
			row := func(heading string) string {
				return fmt.Sprintf("[...document.querySelectorAll('.md-block')].find(b => b.querySelector('.md-rendered')?.innerText.trim() === %q)?.querySelector('.outline-row')", heading)
			}

			// The reviewer writes two lines and sends them.
			if phone {
				click("document.querySelector('button[name=toggleMoreMenu]')")
				click(button(".more-menu", "Outline"))
			} else {
				click(button(".file-head-view", "Outline"))
			}
			click(button(".outline-bar", "Edit the outline"))
			wait("the list", "document.querySelectorAll('.oe-row').length === 3")
			for i, line := range []string{1: "One worker, one job.", 2: "A MISSING point."} {
				if line == "" {
					continue
				}
				f := fmt.Sprintf("document.querySelectorAll('.oe-says')[%d]", i)
				if err := chromedp.Run(p.ctx, chromedp.Evaluate(f+".focus(); "+f+".select()", nil), chromedp.KeyEvent(line)); err != nil {
					t.Fatal(err)
				}
				time.Sleep(400 * time.Millisecond)
			}
			click(button(".oe-end", "Ask your agent to make the document match"))
			batch("The queue can be full. Then mail waits.")

			wait("the mark on Risks", row("Risks")+"?.querySelector('.outline-mark.is-no')?.textContent === 'does not say this'")
			wait("the reason", row("Risks")+"?.querySelector('.outline-why')?.dataset.note === 'The point is not there.'")
			wait("the line of the reviewer", row("Risks")+"?.querySelector('.outline-lead')?.textContent === 'A MISSING point.'")
			wait("Design says its line", row("Design")+"?.querySelector('.outline-mark.is-yes')?.textContent === 'says this'")
			wait("no mark on the title", "!"+row("Plan")+"?.querySelector('.outline-mark')")
			wait("the page as wide as the screen", "document.documentElement.scrollWidth <= innerWidth")
			captureShot(t, p.ctx, "outline-check-"+tc.name)
			if n := len(open()); n != 0 {
				t.Errorf("the check sent the agent %d comments", n)
			}

			// From Checks it goes to the agent, which puts it right.
			if err := chromedp.Run(p.ctx, chromedp.Evaluate("document.querySelector('button[name=openChecks]').click()", nil)); err != nil {
				t.Fatalf("no way to Checks: %v%s", err, diag())
			}
			find := "[...document.querySelectorAll('button[name=expandCheck], [name=expandCheck]')].find(b => b.textContent.includes('Your outline'))"
			click(find)
			wait("the finding", "document.body.innerText.includes('must say: A MISSING point.')")
			captureShot(t, p.ctx, "outline-check-page-"+tc.name)
			click("[...document.querySelectorAll('button[name=queueFinding]')].find(b => b.closest('li, tr, div').innerText.includes('MISSING'))")
			var queued []item
			for end := time.Now().Add(8 * time.Second); len(queued) == 0 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
				queued = open()
			}
			if len(queued) != 1 || queued[0].Check != "your-outline" || !strings.Contains(queued[0].Body, "“Risks” must say: A MISSING point.") {
				t.Fatalf("queued: %+v%s", queued, diag())
			}
			p.clickFile("plan.md")
			batch("The point is NOT MISSING any more.")
			wait("Risks says its line", row("Risks")+"?.querySelector('.outline-mark.is-yes')")
			wait("no mark is left", "!document.querySelector('.outline-mark.is-no')")
		})
	}
}

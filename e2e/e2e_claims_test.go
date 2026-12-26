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

// The reviewer has the claims of a document listed, comments on one, queues one and
// ignores one. A batch of the agent's edits then has the list made again. The
// suite's own reader answers (execruntest.ClearReader).
func TestE2E_Claims(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   int64
		folder bool
	}{{"desktop", 1300, 900, false}, {"small", 960, 700, false}, {"phone", 390, 844, false}, {"folder", 1300, 900, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HANDCAR_EDIT_SETTLE", "1s")
			dir := filepath.Join(t.TempDir(), "docs")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := filepath.Join(dir, "plan.md")
			write := func(cost string) {
				t.Helper()
				if err := os.WriteFile(doc, []byte("# Plan\n\nEmail goes to a queue.\n\n## Numbers\n\nThere are 60 in all.\n\n| What | How long |\n|---|---|\n| A MEASURED send | 2 seconds |\n\nA LONELY 7 of them fail, see https://example.com/a/very/long/address/that/has/no/place/to/break/at/all/on/a/phone.html\n\n## Costs\n\n"+cost+"\n\n- DISAGREES: 50 in all.\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("An UNSOURCED 40 dollars.")
			target := doc
			args := []string{"--agent", "--no-update"}
			if tc.folder {
				target = dir
				if err := os.WriteFile(filepath.Join(dir, "other.md"), []byte("# Other\n\nText.\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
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
			row := func(text string) string {
				return fmt.Sprintf("[...document.querySelectorAll('.claim')].find(b => b.querySelector('.claim-quote').textContent.includes(%q))", text)
			}
			inRow := func(text, label string) string {
				return fmt.Sprintf("[...(%s?.querySelectorAll('button') || [])].find(b => b.textContent.trim() === %q)", row(text), label)
			}
			agent := func(args ...string) string {
				t.Helper()
				out, errOut, code := runCLI(t, 20*time.Second, p.binary, args...)
				if code != 0 {
					t.Fatalf("handcar %v: exit %d\n%s%s", args, code, out, errOut)
				}
				return out
			}
			type item struct {
				ID, Body, Check, Text string
				From                  int `json:"from_line"`
			}
			open := func(n int) []item {
				t.Helper()
				var all []item
				for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
					all = nil
					if err := json.Unmarshal([]byte(agent("comments", "--out", p.store, "--json")), &all); err != nil {
						t.Fatal(err)
					}
					if len(all) == n {
						return all
					}
				}
				t.Fatalf("%d comments, want %d: %+v%s", len(all), n, all, diag())
				return nil
			}
			view := func(name string) {
				t.Helper()
				if phone {
					click("document.querySelector('button[name=toggleMoreMenu]')")
					click(button(".more-menu", name))
				} else {
					click(button(".file-head-view", name))
				}
			}

			view("Claims")
			wait("nothing is read yet", "document.querySelector('.claims .outline-bar-text')?.textContent.includes('uses your Claude Code account') && !document.querySelector('.claim')")
			wait("the header holds the fourth view", "[...document.querySelectorAll('.file-head button')].every(b => { const r = b.getBoundingClientRect(); return !r.width || (r.left >= 0 && r.right <= innerWidth + 1) })")
			click(button(".claims", "List the claims"))
			wait("three with a problem, the worst first", "[...document.querySelectorAll('.claims > .claims-list .outline-mark')].map(m => m.textContent).join() === 'disagrees,no source,no comparison'")
			wait("the other is folded", "document.querySelector('.claims-rest summary')?.textContent === 'The others · 1' && !document.querySelector('.claims-rest').open")
			wait("both places", row("DISAGREES")+".querySelector('.claim-other q').textContent === 'There are 60 in all.'")
			wait("what it says", "document.querySelector('.claims .outline-bar-text').textContent === '4 claims found, 3 with a problem. The reader can miss some.'")
			wait("the page as wide as the screen", "[document.documentElement, document.querySelector('.viewer')].every(e => e.scrollWidth <= e.clientWidth)")
			captureShot(t, p.ctx, "claims-"+tc.name)
			open(0) // the list sends the agent nothing

			// A comment lands on the words, also those in a table.
			click("document.querySelector('.claims-rest summary')")
			click(inRow("MEASURED", "Comment"))
			wait("the box", "document.querySelector('.claims .composer .selection-snippet')?.textContent.includes('A MEASURED send')")
			if err := chromedp.Run(p.ctx, chromedp.SendKeys(".claims .composer textarea", "Which run?", chromedp.ByQuery)); err != nil {
				t.Fatalf("%v%s", err, diag())
			}
			captureShot(t, p.ctx, "claims-comment-"+tc.name)
			click("document.querySelector('.claims .composer button[name=addComment]')")
			wait("the row counts it", row("MEASURED")+"?.querySelector('.claim-facts').textContent.includes('1 comment')")
			if all := open(1); all[0].From != 11 || !strings.Contains(all[0].Text, "A MEASURED send") {
				t.Errorf("the comment: %+v", all[0])
			}

			// One goes to the agent, one is fine.
			click(inRow("UNSOURCED", "Queue"))
			wait("queued", row("UNSOURCED")+"?.innerText.includes('Queued') && !"+inRow("UNSOURCED", "Queue"))
			click(inRow("LONELY", "Ignore"))
			wait("ignored, with the others", row("LONELY")+"?.closest('.claims-rest') && document.querySelectorAll('.claims > .claims-list .claim').length === 2")
			all := open(2)
			if all[1].Check != "claims" || !strings.Contains(all[1].Body, "no source") {
				t.Errorf("queued: %+v", all[1])
			}

			// The agent changes that sentence, and the list is made again.
			write("It costs 40 MEASURED dollars.")
			agent("done", "--out", p.store, all[0].ID, all[1].ID)
			agent("status", "--out", p.store, "done", "Named the source")
			click("document.querySelector('.refresh-prompt button[name=refreshDiff]')")
			wait("the new sentence", row("It costs 40 MEASURED")+" && !"+row("UNSOURCED"))
			wait("the fold stays open", "document.querySelector('.claims-rest').open")
			wait("the others stay", row("LONELY")+"?.innerText.includes('ignored') && document.querySelectorAll('.claims > .claims-list .claim').length === 1")

			// Both places are one tap away.
			click(inRow("DISAGREES", "Show the other place"))
			wait("the other place in the Preview", "!document.querySelector('.claims') && [...document.querySelectorAll('.md-block')].some(b => { const r = b.getBoundingClientRect(); return b.innerText.includes('There are 60 in all.') && r.top >= 0 && r.bottom <= innerHeight })")
			view("Claims")
			click(button(".claims", "Stop"))
			wait("stopped", "!"+button(".claims", "Stop")+" && document.querySelectorAll('.claim').length === 4")
		})
	}
}

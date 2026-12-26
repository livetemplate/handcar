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

// The reviewer edits the outline, and the agent changes the document to match. A
// script plays the agent, with the commands that an agent runs.
func TestE2E_OutlineEdit(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int64
	}{{"desktop", 1300, 900}, {"phone", 390, 844}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HANDCAR_EDIT_SETTLE", "1s")
			dir := filepath.Join(t.TempDir(), "docs")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := filepath.Join(dir, "plan.md")
			writeDoc := func(text string) {
				t.Helper()
				if err := os.WriteFile(doc, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			const plan, design, retries = "# Plan\n\n| a |\n|---|\n| b |\n\n", "## Design\n\nWorkers take one job.\n\n", "### Retries\n\nFive tries.\n\n"
			const costs, risks = "## Costs\n\nOne server.\n\n", "## Risks\n\nThe queue can be full.\n\n"
			writeDoc(plan + design + retries + costs + risks)
			p := bootChromeAgainstRepo(t, doc, int(tc.w), int(tc.h), "--agent", "--as-is", "--no-update")
			diag := captureDiag(t, p)
			phone := tc.name == "phone"
			open := func() {
				t.Helper()
				if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(tc.w, tc.h), chromedp.Navigate(p.url)); err != nil {
					t.Fatal(err)
				}
				waitLive(t, p, "the document", diag)
			}
			open()
			click := func(js string) {
				t.Helper()
				waitJSDiag(t, p, "!!("+js+") && !("+js+").disabled", js, diag)
				if err := chromedp.Run(p.ctx, chromedp.Evaluate("("+js+").click()", nil)); err != nil {
					t.Fatalf("%s: %v%s", js, err, diag())
				}
				time.Sleep(120 * time.Millisecond) // livetemplate takes about ten actions a second
			}
			button := func(where, text string) string {
				return fmt.Sprintf("[...document.querySelectorAll('%s button')].find(b => b.textContent.trim() === %q)", where, text)
			}
			wait := func(what, js string) { t.Helper(); waitJSDiag(t, p, js, what, diag) }
			barSays := func(text string) {
				t.Helper()
				wait("the bar to say "+text, fmt.Sprintf("document.querySelector('.outline-bar-text')?.textContent === %q", text))
			}
			// request is the open request of a kind: its ID and its text.
			request := func(kind string) (id, body string) {
				t.Helper()
				for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
					out, _, _ := runCLI(t, 10*time.Second, p.binary, "comments", "--out", p.store, "--json")
					var all []struct{ ID, Body, Request string }
					if err := json.Unmarshal([]byte(out), &all); err != nil {
						t.Fatalf("%v:\n%s", err, out)
					}
					for _, c := range all {
						if c.Request == kind {
							return c.ID, c.Body
						}
					}
				}
				t.Fatalf("no %s request%s", kind, diag())
				return "", ""
			}
			agent := func(args ...string) {
				t.Helper()
				if out, errOut, code := runCLI(t, 20*time.Second, p.binary, args...); code != 0 {
					t.Fatalf("handcar %v: exit %d\n%s%s", args, code, out, errOut)
				}
			}

			// The agent writes the lines.
			if phone {
				click("document.querySelector('button[name=toggleMoreMenu]')")
				click(button(".more-menu", "Outline"))
			} else {
				click(button(".file-head-view", "Outline"))
			}
			barSays("Your agent can write one line for each section.")
			click(button(".outline-bar", "Ask your agent to write them"))
			barSays("Your agent is writing one line for each section.")
			id, body := request("outline")
			if !strings.Contains(body, "- line 1: Plan") || !strings.Contains(body, "- line 19: Risks") {
				t.Errorf("the request for the lines:\n%s", body)
			}
			lines := filepath.Join(t.TempDir(), "lines.json")
			if err := os.WriteFile(lines, []byte(`{"file":"plan.md","sections":[{"line":1,"says":"Email goes to a queue."},{"line":7,"says":"One worker, one job."},{"line":11,"says":"A worker tries a job five times."},{"line":15,"says":"One server is enough."},{"line":19,"says":"It can fill up."}]}`), 0o644); err != nil {
				t.Fatal(err)
			}
			agent("outline", "--out", p.store, "--file", lines)
			agent("done", "--out", p.store, id)
			barSays("Edit the outline, and your agent changes the document to match.")
			wait("the agent's line on the section with a table", "document.querySelector('.outline-lead')?.textContent === 'Email goes to a queue.' && !document.querySelector('.file-comments .inline-comment')")

			// The reviewer edits.
			click(button(".outline-bar", "Edit the outline"))
			row := func(heading string) string {
				return fmt.Sprintf("[...document.querySelectorAll('.oe-row')].find(r => r.querySelector('.oe-heading').value === %q)", heading)
			}
			in := func(heading, text string) string {
				return fmt.Sprintf("[...(%s)?.querySelectorAll('button') ?? []].find(b => (b.getAttribute('aria-label') || b.textContent.trim()) === %q)", row(heading), text)
			}
			wait("the list", "document.querySelectorAll('.oe-row').length === 5")
			order := func(want string) {
				t.Helper()
				wait("the order "+want, fmt.Sprintf("[...document.querySelectorAll('.oe-row')].map(r => r.querySelector('.oe-heading').value + (r.querySelector('.oe-changes') ? ' [' + r.querySelector('.oe-changes').textContent + ']' : '')).join(', ') === %q", want))
			}
			// With the keyboard, after a field was used: the button keeps the focus, and
			// the page stays where it is.
			if err := chromedp.Run(p.ctx, chromedp.Evaluate("("+row("Plan")+").querySelector('.oe-says').focus()", nil), chromedp.Evaluate("("+in("Risks", "Move up")+").focus()", nil), chromedp.KeyEvent("\r")); err != nil {
				t.Fatal(err)
			}
			order("Plan, Design, Retries, Risks [moved], Costs")
			wait("the focus on the button", "document.activeElement === "+in("Risks", "Move up")+" && (r => r.top >= 0 && r.bottom <= innerHeight)(document.activeElement.getBoundingClientRect())")
			time.Sleep(200 * time.Millisecond)
			if err := chromedp.Run(p.ctx, chromedp.KeyEvent("\r")); err != nil {
				t.Fatal(err)
			}
			order("Plan, Risks [moved], Design, Retries, Costs")
			wait("the focus in the row, where up is off now", "document.activeElement === "+in("Risks", "Move down"))
			click(in("Costs", "Join above"))
			order("Plan, Risks [moved], Design, Retries, Costs [joined to “Design”]")
			click(in("Retries", "Cut"))
			order("Plan, Risks [moved], Design, Retries [cut], Costs [joined to “Design”]")

			// Typing keeps its place while the page answers.
			says := "(" + row("Design") + ").querySelector('.oe-says')"
			if err := chromedp.Run(p.ctx, chromedp.Evaluate(says+".focus(); "+says+".select()", nil), chromedp.KeyEvent("A worker takes")); err != nil {
				t.Fatal(err)
			}
			wait("the first words to be saved", "("+row("Design")+").querySelector('.oe-changes')?.textContent === 'new line'")
			if err := chromedp.Run(p.ctx, chromedp.KeyEvent(" one job.")); err != nil {
				t.Fatal(err)
			}
			if got := evalStr(t, p, says+".value + (document.activeElement === "+says+" ? '' : ' (lost the cursor)')"); got != "A worker takes one job." {
				t.Errorf("typed %q%s", got, diag())
			}
			if evalInt(t, p, "document.documentElement.scrollWidth > innerWidth ? 1 : 0") != 0 {
				t.Errorf("the page is wider than the screen%s", diag())
			}
			if phone {
				if n := evalInt(t, p, "[...document.querySelectorAll('.outline-edit button')].filter(b => b.offsetHeight < 44 || b.offsetWidth < 44).length"); n != 0 {
					t.Errorf("%d buttons are small for a finger%s", n, diag())
				}
			}
			captureShot(t, p.ctx, "outline-edit-"+tc.name)
			// A button right after the last letter does not lose it.
			if err := chromedp.Run(p.ctx, chromedp.KeyEvent(" Then it stops."), chromedp.Evaluate("("+button(".oe-end", "Add a section")+").click()", nil)); err != nil {
				t.Fatal(err)
			}
			order("Plan, Risks [moved], Design [new line], Retries [cut], Costs [joined to “Design”], New section [new]")
			if got := evalStr(t, p, says+".value"); got != "A worker takes one job. Then it stops." {
				t.Errorf("after the button the line is %q%s", got, diag())
			}
			click(in("New section", "Cut"))
			order("Plan, Risks [moved], Design [new line], Retries [cut], Costs [joined to “Design”]")
			open()
			if got := evalStr(t, p, "("+row("Design")+")?.querySelector('.oe-says').value ?? ''"); got != "A worker takes one job. Then it stops." {
				t.Errorf("after a reload the line is %q%s", got, diag())
			}
			order("Plan, Risks [moved], Design [new line], Retries [cut], Costs [joined to “Design”]")

			// Typed, and sent at once.
			says = "(" + row("Risks") + ").querySelector('.oe-says')"
			if err := chromedp.Run(p.ctx, chromedp.Evaluate(says+".focus(); "+says+".select()", nil), chromedp.KeyEvent("Say what can go wrong."),
				chromedp.Evaluate("document.querySelector('button[name=sendOutline]').click()", nil)); err != nil {
				t.Fatal(err)
			}
			barSays("Your agent is changing the document to match your outline.")
			id, body = request("restructure")
			for _, want := range []string{"Move “Risks” (line 19)", "Cut “Retries” (line 11)", "Join “Costs” (line 15) into “Design” (line 7)", "Rewrite “Design” (line 7) so that it says: A worker takes one job. Then it stops.", "Rewrite “Risks” (line 19) so that it says: Say what can go wrong."} {
				if !strings.Contains(body, want) {
					t.Errorf("the request does not say %q:\n%s", want, body)
				}
			}
			if b, _ := os.ReadFile(doc); string(b) != plan+design+retries+costs+risks {
				t.Errorf("the document changed before the agent did it:\n%s", b)
			}

			// The agent forgets one thing, and the page says which.
			refresh := func() {
				t.Helper()
				waitJSTrueDiag(t, p.ctx, refreshBtnVisibleJS, 15*time.Second, "the refresh nudge", diag)
				if err := chromedp.Run(p.ctx, chromedp.Click(`.refresh-prompt button[name="refreshDiff"]`, chromedp.ByQuery)); err != nil {
					t.Fatal(err)
				}
			}
			const now = plan + "## Risks\n\nThe queue can fill up.\n\n" + "## Design\n\nA worker takes one job. One server is enough.\n\n"
			writeDoc(now + retries)
			agent("done", "--out", p.store, id)
			barSays("The document changed. Refresh to compare it with your outline.")
			refresh()
			barSays("3 of 3 sections are where you put them.")
			wait("what is left", "document.querySelector('.outline-notes')?.textContent === '“Retries” is still in the document.'")
			captureShot(t, p.ctx, "outline-result-"+tc.name)
			click(button(".outline-bar", "Ask again"))
			barSays("Your agent is changing the document to match your outline.")
			id, _ = request("restructure")
			writeDoc(now)
			agent("done", "--out", p.store, id)
			refresh()
			barSays("The headings match your outline.")
			captureShot(t, p.ctx, "outline-match-"+tc.name)
		})
	}
}

//go:build browser

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// The agent moves a section, adds one, removes one and changes a line. After
// Refresh the Preview says so: in the notice, above the headings, on the changed
// paragraphs, and in the contents list.
func TestE2E_StructureChanges(t *testing.T) {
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
			write := func(text string) {
				t.Helper()
				if err := os.WriteFile(doc, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			const design = "## Design\n\nThe queue holds the work.\n\n### Retries\n\n%s tries.\n\n"
			const costs, risks = "## Costs\n\nOne server.\n\n", "## Risks\n\nThe queue can be full.\n\n"
			write("# Plan\n\nWhat we build.\n\n" + fmt.Sprintf(design, "Three") + costs + risks)
			p := bootChromeAgainstRepo(t, doc, int(tc.w), int(tc.h), "--agent", "--as-is", "--no-update")
			diag := captureDiag(t, p)
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(tc.w, tc.h), chromedp.Navigate(p.url)); err != nil {
				t.Fatal(err)
			}
			waitLive(t, p, "the document", diag)
			if n := evalInt(t, p, "document.querySelectorAll('.md-since, .since-note, .toc-since, .since-look').length"); n != 0 {
				t.Fatalf("a first look has news%s", diag())
			}

			write("# Plan\n\nWhat we build.\n\n" + risks + fmt.Sprintf(design, "Five") + "## Tests\n\nAll of them.\n\n")
			waitJSTrueDiag(t, p.ctx, refreshBtnVisibleJS, 15*time.Second, "the refresh nudge", diag)
			if err := chromedp.Run(p.ctx, chromedp.Click(`.refresh-prompt button[name="refreshDiff"]`, chromedp.ByQuery)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "document.querySelector('.since-look span')?.textContent.startsWith('3 lines changed, “Risks” moved, “Costs” removed since')", "the notice", diag)
			if got, want := evalStr(t, p, "[...document.querySelectorAll('.since-note')].map(n => n.dataset.note + ' / ' + n.nextElementSibling.textContent.trim()).join()"),
				"Moved here, was after “Costs” / Risks"; got != want {
				t.Errorf("above the headings: %q, want %q%s", got, want, diag())
			}
			// The words above a heading are not text of the document: a phrase selected
			// across them is quoted to the agent.
			if got := evalStr(t, p, "(() => { const r = document.createRange(); r.selectNodeContents(document.querySelector('.md-view')); return r.toString() })()"); strings.Contains(got, "Moved here") {
				t.Errorf("a selection holds the note: %q%s", got, diag())
			}
			if got, want := evalStr(t, p, "[...document.querySelectorAll('.md-block.md-since > .md-rendered')].map(n => n.textContent.trim()).join()"),
				"Five tries.,Tests,All of them."; got != want {
				t.Errorf("marked: %q, want %q%s", got, want, diag())
			}
			if got := evalStr(t, p, "getComputedStyle(document.querySelector('.md-block.md-since > .md-rendered')).boxShadow"); got == "none" {
				t.Errorf("a changed paragraph looks like any other%s", diag())
			}
			list := ".toc-sidebar"
			if tc.name == "phone" {
				list = ".toc-modal"
			}
			if got, want := evalStr(t, p, "[...document.querySelectorAll('"+list+" .toc-row')].map(r => r.querySelector('a').textContent + ' ' + (r.querySelector('.toc-since')?.textContent ?? '-')).join()"),
				"Plan -,Risks moved,Design -,Retries changed,Tests new"; got != want {
				t.Errorf("the list: %q, want %q%s", got, want, diag())
			}
			captureShot(t, p.ctx, "structure-"+tc.name)
			if tc.name == "phone" {
				if evalInt(t, p, "document.documentElement.scrollWidth > window.innerWidth ? 1 : 0") != 0 {
					t.Error("the page is wider than the phone")
				}
				for _, js := range []string{"document.querySelector('button[name=toggleMoreMenu]')", "document.querySelector('.more-menu button[name=openTOC]')"} {
					waitJSDiag(t, p, "!!"+js, "a menu button", diag)
					if err := chromedp.Run(p.ctx, chromedp.Evaluate(js+".click()", nil)); err != nil {
						t.Fatal(err)
					}
				}
				waitJSDiag(t, p, "document.querySelector('.toc-modal.is-open')?.getBoundingClientRect().left === 0", "the contents list", diag)
				captureShot(t, p.ctx, "structure-list-phone")
				if err := chromedp.Run(p.ctx, chromedp.Evaluate("document.querySelector('.toc-modal button[name=closeTOC]').click()", nil)); err != nil {
					t.Fatal(err)
				}
			}
			if err := chromedp.Run(p.ctx, chromedp.Evaluate("document.querySelector('.since-look button[name=dismissSinceLook]').click()", nil)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "document.querySelectorAll('.md-since, .since-note, .toc-since, .since-look').length === 0", "Dismiss to clear it all", diag)
		})
	}
}

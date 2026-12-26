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

// A whole section takes a comment, from the contents list and from its heading.
// The page marks what the section holds, and the agent reads it.
func TestE2E_SectionComment(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int64
	}{{"desktop", 1300, 900}, {"phone", 390, 844}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "docs")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := filepath.Join(dir, "plan.md")
			design := "## Design\n\nThe queue holds the work.\n\n### Retries\n\nThree tries.\n\n"
			risks := "## Risks that we accept for the first version of this\n\nThe queue can be full.\n\n"
			if err := os.WriteFile(doc, []byte("# Plan\n\nWhat we build.\n\n"+design+risks), 0o644); err != nil {
				t.Fatal(err)
			}
			p := bootChromeAgainstRepo(t, doc, int(tc.w), int(tc.h), "--agent", "--as-is", "--no-update")
			diag := captureDiag(t, p)
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(tc.w, tc.h), chromedp.Navigate(p.url)); err != nil {
				t.Fatal(err)
			}
			waitLive(t, p, "the document", diag)
			phone := tc.name == "phone"
			click := func(js string) {
				t.Helper()
				if err := chromedp.Run(p.ctx, chromedp.Evaluate(js+".click()", nil)); err != nil {
					t.Fatalf("%s: %v%s", js, err, diag())
				}
			}
			list := ".toc-sidebar"
			contents := func() {
				t.Helper()
				if !phone {
					return
				}
				click("document.querySelector('button[name=toggleMoreMenu]')")
				waitJSDiag(t, p, "!!document.querySelector('.more-menu button[name=openTOC]')", "the menu", diag)
				click("document.querySelector('.more-menu button[name=openTOC]')")
				waitJSDiag(t, p, "document.querySelector('.toc-modal.is-open')?.getBoundingClientRect().left === 0", "the contents list", diag)
			}
			if phone {
				list = ".toc-modal"
			}
			// The button beside the entry whose text starts so.
			entry := func(text string) string {
				return "[...document.querySelectorAll('" + list + " .toc-row')].find(r => r.innerText.startsWith('" + text + "')).querySelector('.toc-comment')"
			}

			contents()
			// The button is beside its link, which keeps its width on a narrow list,
			// and it is large enough for a finger.
			if got := evalStr(t, p, `(() => {
				const bad = [];
				for (const row of document.querySelectorAll('`+list+` .toc-row')) {
					const a = row.querySelector('a').getBoundingClientRect(), b = row.querySelector('button').getBoundingClientRect(), r = row.getBoundingClientRect();
					if (b.left < a.right - 0.5 || b.right > r.right + 0.5 || b.right > innerWidth) bad.push(row.innerText + ': the button is out of place');
					if (`+fmt.Sprint(phone)+` && (b.width < 44 || b.height < 44)) bad.push(row.innerText + ': ' + b.width + 'x' + b.height + ' is small for a finger');
				}
				return bad.join('\\n');
			})()`); got != "" {
				t.Errorf("%s%s", got, diag())
			}
			captureShot(t, p.ctx, "section-contents-"+tc.name)
			click(entry("Design"))
			waitJSDiag(t, p, "document.querySelector('.composer .selection-snippet')?.textContent === 'Design' && document.querySelector('.composer').innerText.includes('L5-L11')", "a box for the section", diag)
			waitJSDiag(t, p, "document.querySelectorAll('.md-block.in-section').length === 4", "the marked blocks: two headings and two paragraphs", diag)
			if phone {
				waitJSDiag(t, p, "!document.querySelector('.toc-modal.is-open')", "the list to close", diag)
				if got := evalStr(t, p, "getComputedStyle(document.querySelector('.toc-modal')).pointerEvents"); got != "none" {
					t.Errorf("the list takes taps while it slides away (%s)%s", got, diag())
				}
			}
			waitJSDiag(t, p, "(r => r.top >= 0 && r.bottom <= innerHeight)(document.querySelector('.composer').getBoundingClientRect())", "the box in view", diag)
			waitJSDiag(t, p, "document.activeElement?.matches('.composer textarea')", "the cursor in the box", diag)
			if got := evalStr(t, p, "[...document.querySelectorAll('.composer .sc-chip')].map(b => b.innerText).join()"); !strings.Contains(got, "Move to the appendix") {
				t.Errorf("the box offers %q%s", got, diag())
			}
			captureShot(t, p.ctx, "section-picked-"+tc.name)
			store := func(body string) {
				t.Helper()
				if err := chromedp.Run(p.ctx, chromedp.SendKeys(".composer textarea", body, chromedp.ByQuery), chromedp.Click("button[name='addComment']", chromedp.ByQuery)); err != nil {
					t.Fatalf("%v%s", err, diag())
				}
				waitJSDiag(t, p, fmt.Sprintf("[...document.querySelectorAll('.inline-comment')].some(c => c.textContent.includes(%q))", body), "the comment", diag)
			}
			store("move this to the end")
			waitJSDiag(t, p, "document.querySelectorAll('.md-block.in-section').length === 0 && document.querySelector('.inline-comment').innerText.includes('section L5-L11')", "the card", diag)
			waitJSDiag(t, p, entry("Design")+".innerText.trim() === '1' && "+entry("Risks")+".innerText.trim() === ''", "the count in the list", diag)

			// The link beside it only scrolls.
			contents()
			click("document.querySelector('" + list + " .toc-link[href=\"#retries\"]')")
			time.Sleep(300 * time.Millisecond)
			if n := evalInt(t, p, "document.querySelectorAll('.composer').length"); n != 0 {
				t.Errorf("a link of the contents list opened a box%s", diag())
			}

			// From the heading: the box for the heading offers the whole section.
			click("[...document.querySelectorAll('.md-rendered')].find(e => e.innerText.startsWith('Risks'))")
			waitJSDiag(t, p, "document.querySelector('.composer .whole-offer')?.textContent === 'Whole section · L13-L15'", "the offer", diag)
			if err := chromedp.Run(p.ctx, chromedp.SendKeys(".composer textarea", "too short", chromedp.ByQuery)); err != nil {
				t.Fatal(err)
			}
			if n := evalInt(t, p, "document.querySelectorAll('[data-lvt-text-caret]').length"); n != 0 {
				t.Errorf("the keyboard caret of the code view is on the Preview%s", diag())
			}
			captureShot(t, p.ctx, "section-offer-"+tc.name)
			click("document.querySelector('.composer .whole-offer')")
			waitJSDiag(t, p, "document.querySelector('.composer .selection-snippet')?.textContent.startsWith('Risks that') && !document.querySelector('.composer .whole-offer')", "a box for the other section", diag)
			if got := evalStr(t, p, "document.querySelector('.composer textarea').value"); got != "too short" {
				t.Errorf("the typed text is %q after the change%s", got, diag())
			}
			if err := chromedp.Run(p.ctx, chromedp.Click("button[name='addComment']", chromedp.ByQuery)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "document.querySelectorAll('.inline-comment').length === 2", "the second comment", diag)

			// With a comment on it, an entry opens the thread.
			contents()
			click(entry("Design"))
			waitJSDiag(t, p, "!!document.querySelector('.reply-composer textarea, .inline-comment textarea') && !document.querySelector('.composer .selection-snippet')", "the thread", diag)

			// The agent moves the section and changes it: the comment goes along.
			if err := os.WriteFile(doc, []byte("# Plan\n\nWhat we build.\n\n"+risks+strings.Replace(design, "Three tries.", "Five tries.\n\nThen it stops.", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			type section struct {
				Heading  string
				Path     []string
				FromLine int `json:"from_line"`
				ToLine   int `json:"to_line"`
			}
			var agent []struct {
				Body    string
				Section *section
			}
			if err := chromedp.Run(p.ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "document.querySelector('.inline-comment') && [...document.querySelectorAll('.inline-comment')].some(c => c.innerText.includes('section L9-L17'))", "the card at its new place", diag)
			out, _, code := runCLI(t, 10*time.Second, p.binary, "comments", "--out", p.store, "--json")
			if err := json.Unmarshal([]byte(out), &agent); err != nil || code != 0 || len(agent) != 2 {
				t.Fatalf("exit %d, %v:\n%s", code, err, out)
			}
			if s := agent[0].Section; s == nil || s.Heading != "Design" || s.FromLine != 9 || s.ToLine != 17 || len(s.Path) != 1 {
				t.Errorf("the agent reads %+v\n%s", s, out)
			}
		})
	}
}

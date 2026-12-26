//go:build browser

package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
)

// The Outline shows the shape of a document: a tap on a heading comments on its
// section, a tap on its first sentence reads it.
func TestE2E_Outline(t *testing.T) {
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
			text := "# Send emails in the background\n\nThe web app sends email while the user waits. This plan moves that work to a queue.\n\n" +
				"## Design\n\nWorkers take one job at a time from the queue. A job that fails goes back.\n\n### Retries\n\nA worker tries a failed job five times. Then it stops.\n\n### Parts\n\n| Part | Job |\n|---|---|\n| Queue | Holds work |\n\n" +
				"## Risks\n\nThe queue can fill up when the workers are slow, and then new jobs wait until one of the workers is free again. We accept that.\n\n## Costs\n\n### Servers\n\nOne small server.\n"
			if err := os.WriteFile(doc, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			p := bootChromeAgainstRepo(t, doc, int(tc.w), int(tc.h), "--agent", "--as-is", "--no-update")
			diag := captureDiag(t, p)
			phone := tc.name == "phone"
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(tc.w, tc.h), chromedp.Navigate(p.url)); err != nil {
				t.Fatal(err)
			}
			waitLive(t, p, "the document", diag)
			click := func(js string) {
				t.Helper()
				if err := chromedp.Run(p.ctx, chromedp.Evaluate("("+js+").click()", nil)); err != nil {
					t.Fatalf("%s: %v%s", js, err, diag())
				}
			}
			view := func(name string) {
				t.Helper()
				where := ".file-head-view"
				if phone {
					where = ".more-menu"
					click("document.querySelector('button[name=toggleMoreMenu]')")
					waitJSDiag(t, p, "!!document.querySelector('.more-menu.is-open')", "the menu", diag)
				}
				click("[...document.querySelectorAll('" + where + " button[name=setMarkdownView]')].find(b => b.innerText.trim() === '" + name + "')")
			}
			const visible = "[...document.querySelectorAll('.md-block')].filter(b => b.offsetHeight > 0)"

			view("Outline")
			waitJSDiag(t, p, "!!document.querySelector('.md-view.is-outline')", "the outline", diag)
			got := evalStr(t, p, visible+".map(b => b.querySelector('.md-rendered').innerText.trim() + ' | ' + (b.querySelector('.outline-lead').innerText.trim() || b.querySelector('.outline-lead').dataset.note) + ' | ' + b.querySelector('.outline-size [data-note]').dataset.note).join('\\n')")
			want := `Send emails in the background | The web app sends email while the user waits. | 78 words
Design | Workers take one job at a time from the queue. | 32 words · 41%
Retries | A worker tries a failed job five times. | 11 words · 14%
Parts | Starts with a table | 5 words · 6%
Risks | The queue can fill up when the workers are slow, and then new jobs wait until one of the workers is free again. | 26 words · 33%
Costs | No text before its first part | 3 words · 3%
Servers | One small server. | 3 words · 3%`
			if got != want {
				t.Errorf("the outline:\n%s\nwant\n%s%s", got, want, diag())
			}
			if evalInt(t, p, "document.documentElement.scrollWidth > innerWidth ? 1 : 0") != 0 {
				t.Errorf("the page is wider than the screen%s", diag())
			}
			if n := evalInt(t, p, visible+".filter(b => b.querySelector('.outline-row').getBoundingClientRect().height < "+map[bool]string{true: "44", false: "18"}[phone]+").length"); n != 0 {
				t.Errorf("%d sentences are too small to tap%s", n, diag())
			}
			if evalInt(t, p, "getComputedStyle(document.querySelector('.outline-lead')).color === getComputedStyle(document.querySelector('.md-rendered p')).color ? 1 : 0") != 1 {
				t.Errorf("the sentences do not look like the text of the document%s", diag())
			}
			captureShot(t, p.ctx, "outline-"+tc.name)

			heading := func(name string) string {
				return visible + ".find(b => b.querySelector('.md-rendered').innerText.trim() === '" + name + "')"
			}
			click(heading("Risks") + ".querySelector('.md-rendered')")
			waitJSDiag(t, p, "document.querySelector('.composer .selection-snippet')?.textContent === 'Risks' && document.querySelector('.composer').innerText.includes('section')", "a box for the section", diag)
			captureShot(t, p.ctx, "outline-comment-"+tc.name)
			if err := chromedp.Run(p.ctx, chromedp.SendKeys(".composer textarea", "put this before the design", chromedp.ByQuery), chromedp.Click("button[name='addComment']", chromedp.ByQuery)); err != nil {
				t.Fatalf("%v%s", err, diag())
			}
			waitJSDiag(t, p, "("+heading("Risks")+").querySelector('.inline-comment')?.innerText.includes('put this before the design')", "the comment under its heading", diag)

			click("(" + heading("Costs") + ").querySelector('.outline-lead')")
			waitJSDiag(t, p, "!document.querySelector('.md-view.is-outline') && (r => r.top >= 0 && r.bottom <= innerHeight)(document.querySelector('#costs').getBoundingClientRect())", "the Preview at the section", diag)
			waitJSDiag(t, p, visible+".length === document.querySelectorAll('.md-block').length && document.querySelectorAll('.outline-row').length === 0", "all of the text", diag)

			// The key, and Raw in the header.
			key := "document.dispatchEvent(new KeyboardEvent('keydown', { key: 'o', bubbles: true }))"
			if err := chromedp.Run(p.ctx, chromedp.Evaluate("document.activeElement?.blur(); "+key, nil)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "!!document.querySelector('.md-view.is-outline')", "the outline from the key", diag)
			view("Raw")
			waitJSDiag(t, p, "!document.querySelector('.md-view') && !!document.querySelector('.code')", "the source", diag)
			view("Preview")
			waitJSDiag(t, p, "!!document.querySelector('.md-view:not(.is-outline)')", "the Preview", diag)
		})
	}
}

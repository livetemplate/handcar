//go:build browser

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// The owner shares a review with Sara from the Settings menu. Her browser opens
// the link on the private network, though the review itself listens on this
// machine only. Each sees the other's comment live and named, the agent gets
// both, and Sara's page has no way to edit a file or reach the Library.
func TestE2E_ShareReview(t *testing.T) {
	owner := bootChromeAgainstRepo(t, setupFixtureRepo(t), 1200, 800, "--agent")
	ownerDiag := captureDiag(t, owner)
	sara := &runningPrereview{t: t, repo: owner.repo, store: owner.store, binary: owner.binary,
		cmd: owner.cmd, stderr: owner.stderr, ctx: freshBrowser(t)}
	for _, p := range []*runningPrereview{owner, sara} {
		ctx, cancel := within(p, 3*time.Minute) // a stuck wait fails with diagnostics
		t.Cleanup(cancel)
		p.ctx = ctx
	}
	saraDiag := captureDiag(t, sara)
	diag := func() string { return "\n=== owner ===" + ownerDiag() + "\n=== Sara ===" + saraDiag() }
	run := func(p *runningPrereview, what string, actions ...chromedp.Action) {
		t.Helper()
		if err := chromedp.Run(p.ctx, actions...); err != nil {
			t.Fatalf("%s: %v%s", what, err, diag())
		}
	}
	waitFor := func(p *runningPrereview, js, what string) {
		t.Helper()
		waitJSTrueDiag(t, p.ctx, js, 15*time.Second, what, diag)
	}

	owner.waitReady()
	owner.clickFile("edited.go")
	run(owner, "open Share",
		chromedp.Click(`.tb-prefs .tb-menu-trigger`, chromedp.ByQuery),
		chromedp.WaitVisible(`.tb-prefs button[name="openShare"]`, chromedp.ByQuery),
		chromedp.Click(`.tb-prefs button[name="openShare"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.share-modal.is-open #share-name`, chromedp.ByQuery),
	)
	waitFor(owner, `document.activeElement && document.activeElement.id === 'share-name'`, "the name box has the focus")

	// A name that is taken is refused, and what was typed stays.
	run(owner, "type a taken name", chromedp.SendKeys(`#share-name`, "agent", chromedp.ByQuery),
		chromedp.Click(`button[name="shareReview"]`, chromedp.ByQuery))
	waitFor(owner, `(document.querySelector('#share-error')?.textContent || '').includes('already names') && document.querySelector('#share-name').value === 'agent'`, "the refusal shows")
	run(owner, "type the name", chromedp.Evaluate(`document.querySelector('#share-name').select()`, nil),
		chromedp.SendKeys(`#share-name`, "Sara", chromedp.ByQuery),
		chromedp.Click(`button[name="shareReview"]`, chromedp.ByQuery))
	waitFor(owner, `document.querySelector('.share-person strong')?.textContent === 'Link for Sara' && !document.querySelector('#share-error')`, "Sara's link shows")
	var link string
	run(owner, "read the link", chromedp.Text(`.share-link code`, &link, chromedp.ByQuery))
	if !strings.HasPrefix(link, "http://") || strings.Contains(link, "127.0.0.1") || !strings.Contains(link, "token=") || strings.Contains(link, readyToken(owner.url)) {
		t.Fatalf("Sara's link is %q: want a private address and a token of her own%s", link, diag())
	}
	shareShot(t, owner, "share-dialog-desktop.png")
	var fits bool
	run(owner, "the dialog on a phone", chromedp.EmulateViewport(390, 844),
		chromedp.Evaluate(`(() => { const r = document.querySelector('.share-modal').getBoundingClientRect();
			return r.left >= 0 && r.right <= 390 && document.querySelector('.share-modal').scrollWidth <= Math.ceil(r.width); })()`, &fits))
	if !fits {
		t.Errorf("the dialog does not fit a phone%s", diag())
	}
	shareShot(t, owner, "share-dialog-phone.png")
	// Copy, on a page over plain http: the clipboard API is not there.
	plain := strings.Split(link, "?")[0] + "?token=" + readyToken(owner.url)
	var copied struct {
		Secure bool
		Text   string
	}
	run(owner, "open the owner's page at the private address", chromedp.EmulateViewport(1200, 800), chromedp.Navigate(plain),
		chromedp.WaitVisible(`#files-drawer button.file-btn`, chromedp.ByQuery))
	waitLive(t, owner, "the owner's page at the private address", diag)
	run(owner, "open Share there", chromedp.Click(`.tb-prefs .tb-menu-trigger`, chromedp.ByQuery),
		chromedp.WaitVisible(`.tb-prefs button[name="openShare"]`, chromedp.ByQuery),
		chromedp.Click(`.tb-prefs button[name="openShare"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.share-copy`, chromedp.ByQuery),
		chromedp.Evaluate(`document.addEventListener('copy', () => { window.copiedText = document.activeElement.value }); 0`, nil),
		chromedp.Click(`.share-copy`, chromedp.ByQuery),
		// A render in the same moment: it must leave the mark alone.
		chromedp.Evaluate(`document.querySelector('.tb-prefs button[name="cycleTheme"]').click()`, nil))
	waitFor(owner, `!!document.querySelector('.theme-root[data-mode]') && !!document.querySelector('.share-copy[data-copied]')`, "the button says copied, across a render")
	shareShot(t, owner, "share-copied.png")
	run(owner, "read what was copied", chromedp.Evaluate(`({Secure: isSecureContext, Text: window.copiedText || ''})`, &copied))
	if copied.Secure || copied.Text != link {
		t.Errorf("copied %+v; want %q from a page that is not a secure context%s", copied, link, diag())
	}
	run(owner, "close it", chromedp.EmulateViewport(1200, 800), chromedp.KeyEvent("\x1b"))
	waitFor(owner, `!document.querySelector('.share-modal.is-open')`, "Esc closes the dialog")

	// Sara's page.
	sara.url = link
	sara.waitReady()
	sara.clickFile("edited.go")
	var saraPage struct {
		Who                             string
		Edit, Library, Share, IDE, Keys bool
		QueueLast                       bool
		Loc                             string
	}
	run(sara, "read Sara's page", chromedp.Evaluate(`({
		Who: document.querySelector('.tb-prefs .menu-person')?.textContent || '',
		Edit: !!document.querySelector('[name="toggleEditing"]'),
		Library: !!document.querySelector('[name="toggleLibrary"], [name="openChecks"]'),
		Share: !!document.querySelector('[name="openShare"]'),
		IDE: !!document.querySelector('.file-head-open'),
		Keys: [...document.querySelectorAll('.kbd-bindings span')].some(s => s.getAttribute('lvt-on:window:keydown') === 'toggleEditing'),
		QueueLast: document.querySelector('.queue-trigger').getBoundingClientRect().left > document.querySelector('.tb-prefs').getBoundingClientRect().right,
		Loc: location.href})`, &saraPage))
	if saraPage.Who != "You comment as Sara" || saraPage.Edit || saraPage.Library || saraPage.Share || saraPage.IDE || saraPage.Keys || !saraPage.QueueLast || strings.Contains(saraPage.Loc, "token=") {
		t.Errorf("Sara's page: %+v; want her name, none of the owner's controls, and no token in the address%s", saraPage, diag())
	}

	// Comments cross, live and named.
	comment := func(p *runningPrereview, line int, body string) {
		t.Helper()
		p.clickLine(line, line)
		run(p, "comment "+body, chromedp.WaitVisible(`.composer textarea`, chromedp.ByQuery),
			chromedp.SendKeys(`.composer textarea`, body, chromedp.ByQuery),
			chromedp.Click(`.composer button[name="addComment"]`, chromedp.ByQuery),
			chromedp.WaitNotPresent(`.composer`, chromedp.ByQuery))
	}
	card := func(body, author string, mine bool) string {
		return `[...document.querySelectorAll('.inline-comment')].some(c => c.textContent.includes(` + jsStr(body) + `) &&
			(c.querySelector('.comment-author')?.textContent || '') === ` + jsStr(author) + ` && !!c.querySelector('[name="editComment"]') === ` + map[bool]string{true: "true", false: "false"}[mine] + `)`
	}
	comment(sara, 3, "a question from Sara")
	waitFor(sara, card("a question from Sara", "Sara", true), "Sara sees her own comment under her name")
	waitFor(owner, card("a question from Sara", "Sara", false), "the owner sees it live, named, with no Edit")
	shareShot(t, owner, "share-owner-sees-sara.png")
	comment(owner, 1, "a note from the owner")
	waitFor(owner, card("a note from the owner", "", true), "the owner's own comment has no name on it")
	waitFor(sara, card("a note from the owner", "owner", false), "Sara sees the owner's comment live")
	shareShot(t, sara, "share-sara-sees-owner.png")

	// The agent gets both, Sara's with her name, and its reply reaches both.
	out, err := exec.Command(owner.binary, "comments", "--out", owner.store, "--json").Output()
	var sent []struct{ ID, Body, Author string }
	if err != nil || json.Unmarshal(out, &sent) != nil || len(sent) != 2 {
		t.Fatalf("handcar comments: %v\n%s%s", err, out, diag())
	}
	by := map[string]string{}
	for _, c := range sent {
		by[c.Body] = c.Author
		if c.Author == "Sara" {
			if out, err := exec.Command(owner.binary, "reply", "--out", owner.store, c.ID, "--body", "Answered for both of you.").CombinedOutput(); err != nil {
				t.Fatalf("reply: %v\n%s", err, out)
			}
		}
	}
	if by["a question from Sara"] != "Sara" || by["a note from the owner"] != "" {
		t.Errorf("the agent got %v; want Sara's comment under her name and the owner's under none", by)
	}
	for who, p := range map[string]*runningPrereview{"owner": owner, "Sara": sara} {
		waitFor(p, `document.body.textContent.includes('Answered for both of you.')`, "the agent's reply reaches "+who)
	}

	// Sara may end the review. The owner's page says who did.
	run(sara, "end the review", chromedp.Click(`.queue-trigger`, chromedp.ByQuery),
		chromedp.WaitVisible(`.queue-end-btn`, chromedp.ByQuery), chromedp.Click(`.queue-end-btn`, chromedp.ByQuery),
		chromedp.WaitVisible(`#confirm-end-session button[name="endSession"]`, chromedp.ByQuery),
		chromedp.Click(`#confirm-end-session button[name="endSession"]`, chromedp.ByQuery))
	waitFor(owner, `(document.querySelector('.banner-stopping')?.textContent || '').includes('Session ended by Sara')`, "the owner is told who ended it")
}

// A review of a live site alone, shared: the site runs on this machine's
// loopback, and Sara reaches it, clicks around in it and comments on it through
// her link.
func TestE2E_ShareLiveSite(t *testing.T) {
	app := newLiveApp(t)
	owner := bootChromeExternal(t, app.srv.URL, 1200, 900, "--agent")
	ownerDiag := captureDiag(t, owner)
	sara := &runningPrereview{t: t, repo: owner.repo, store: owner.store, binary: owner.binary,
		cmd: owner.cmd, stderr: owner.stderr, ctx: freshBrowser(t)}
	ctx, cancel := within(sara, 90*time.Second)
	t.Cleanup(cancel)
	sara.ctx = ctx
	saraDiag := captureDiag(t, sara)
	diag := func() string { return "\n=== owner ===" + ownerDiag() + "\n=== Sara ===" + saraDiag() }
	run := func(p *runningPrereview, what string, actions ...chromedp.Action) {
		t.Helper()
		if err := chromedp.Run(p.ctx, actions...); err != nil {
			t.Fatalf("%s: %v%s", what, err, diag())
		}
	}
	waitFor := func(p *runningPrereview, js, what string) {
		t.Helper()
		waitJSTrueDiag(t, p.ctx, js, 15*time.Second, what, diag)
	}

	annotateRegion(t, owner, "the owner's box", diag)
	var link string
	run(owner, "share", chromedp.Click(`.bar-external button[name="openShare"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#share-name`, chromedp.ByQuery),
		chromedp.SendKeys(`#share-name`, "Sara", chromedp.ByQuery),
		chromedp.Click(`button[name="shareReview"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.share-link code`, chromedp.ByQuery),
		chromedp.Text(`.share-link code`, &link, chromedp.ByQuery))
	if strings.Contains(link, "127.0.0.1") {
		t.Fatalf("Sara's link is this machine's own: %q", link)
	}
	waitFor(owner, `document.querySelector('#share-name').value === ''`, "the name box is empty for the next person")
	shareShot(t, owner, "share-live-dialog.png")
	run(owner, "close it", chromedp.Click(`button[name="closeShare"]`, chromedp.ByQuery))
	waitFor(owner, `!document.querySelector('.share-modal.is-open')`, "the dialog closes")

	// Sara's frame shows the site, at the address she reached.
	sara.url = link
	before := app.hitCount("/")
	annotateRegion(t, sara, "a box from Sara", diag)
	if app.hitCount("/") == before {
		t.Errorf("Sara's page never reached the site%s", diag())
	}
	var page struct {
		Host, Frame, Who string
		Share            bool
	}
	run(sara, "read Sara's page", chromedp.Evaluate(`({Host: location.hostname, Frame: new URL(document.querySelector('.ext-frame').src).hostname,
		Who: document.querySelector('.ext-person')?.textContent || '', Share: !!document.querySelector('[name="openShare"]')})`, &page))
	if page.Frame != page.Host || page.Who != "Sara" || page.Share {
		t.Errorf("Sara's page: %+v; want the site at her page's host, her name, no Share%s", page, diag())
	}

	// Each sees both boxes, named, and may change only their own.
	card := func(body, author string, mine bool) string {
		return `[...document.querySelectorAll('.ext-anno')].some(c => c.textContent.includes(` + jsStr(body) + `) &&
			(c.querySelector('.comment-author')?.textContent || '') === ` + jsStr(author) + ` &&
			!!c.querySelector('[name="editComment"]') === ` + map[bool]string{true: "true", false: "false"}[mine] + ` &&
			!!c.querySelector('[name="deleteComment"]') === ` + map[bool]string{true: "true", false: "false"}[mine] + `)`
	}
	waitFor(owner, card("a box from Sara", "Sara", false), "the owner sees Sara's box live, named")
	waitFor(owner, card("the owner's box", "", true), "the owner's own box has no name")
	waitFor(sara, card("the owner's box", "owner", false), "Sara sees the owner's box")
	waitFor(sara, card("a box from Sara", "Sara", true), "Sara's own box")
	shareShot(t, owner, "share-live-owner.png")

	// The marker of someone else's box shows it; it opens no editor.
	run(owner, "tap Sara's marker", chromedp.Evaluate(`[...document.querySelectorAll('.pin-btn')].find(b => b.title.includes('a box from Sara')).click()`, nil))
	waitFor(owner, `!!document.querySelector('.pin-layer .area-overlay.is-focused') && !document.querySelector('.composer')`, "the box is shown, with no editor")
	waitFor(owner, `(document.querySelector('.ext-sidebar.is-open .ext-anno.is-focused')?.textContent || '').includes('a box from Sara')`, "and its comment beside it")
	shareShot(t, owner, "share-live-marker.png")

	// The page of a box opens inside the site as the owner: a page of the site
	// does, and a script or another host does not.
	focus := func(url string) chromedp.Action {
		return chromedp.Evaluate(`document.querySelector('.ext-frame').contentWindow.postMessage({__handcarFocus: true, url: `+jsStr(url)+`, y: 0}, '*')`, nil)
	}
	run(owner, "open bad pages", focus("javascript:void fetch('/ran-as-owner')"), focus("//127.0.0.1:1/"), chromedp.Sleep(500*time.Millisecond), focus("/page2"))
	waitFor(owner, `document.querySelector('.ext-page')?.textContent === '/page2'`, "a page of the site opens")
	if n := app.hitCount("/ran-as-owner"); n != 0 {
		t.Errorf("a script stored as a page ran in the owner's site%s", diag())
	}

	run(sara, "a phone", chromedp.EmulateViewport(390, 844), chromedp.Sleep(300*time.Millisecond))
	shareShot(t, sara, "share-live-phone-guest.png")
	run(owner, "a phone", chromedp.EmulateViewport(390, 844), chromedp.Sleep(300*time.Millisecond))
	shareShot(t, owner, "share-live-phone-owner.png")
	for who, p := range map[string]*runningPrereview{"owner": owner, "Sara": sara} {
		var wide bool
		run(p, "measure the bar", chromedp.Evaluate(`[...document.querySelectorAll('.bar-external button, .ext-person')].some(b => { const r = b.getBoundingClientRect(); return r.width > 0 && (r.right > innerWidth + 1 || r.left < 0); })`, &wide))
		if wide {
			t.Errorf("%s: a control is off a phone's screen%s", who, diag())
		}
	}

	run(sara, "end the review", chromedp.Click(`button[commandfor="confirm-end-session"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`#confirm-end-session button[name="endSession"]`, chromedp.ByQuery),
		chromedp.Click(`#confirm-end-session button[name="endSession"]`, chromedp.ByQuery))
	waitFor(owner, `(document.querySelector('.banner-stopping')?.textContent || '').includes('Session ended by Sara')`, "the owner is told who ended it")
}

// On a phone, Share is in the ⋮ menu.
func TestE2E_SharePhoneMenu(t *testing.T) {
	p := bootChromeAgainstRepo(t, setupFixtureRepo(t), 390, 844)
	diag := captureDiag(t, p)
	ctx, cancel := within(p, time.Minute)
	defer cancel()
	p.ctx = ctx
	if err := chromedp.Run(ctx, chromedp.EmulateViewport(390, 844), chromedp.Navigate(p.url),
		chromedp.WaitVisible(`button.more-trigger`, chromedp.ByQuery)); err != nil {
		t.Fatalf("open: %v%s", err, diag())
	}
	waitLive(t, p, "phone", diag)
	if err := chromedp.Run(ctx, chromedp.Click(`button.more-trigger`, chromedp.ByQuery),
		chromedp.WaitVisible(`.more-menu button[name="openShare"]`, chromedp.ByQuery),
		chromedp.Click(`.more-menu button[name="openShare"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.share-modal.is-open #share-name`, chromedp.ByQuery)); err != nil {
		t.Fatalf("Share from the menu: %v%s", err, diag())
	}
	waitJSTrueDiag(t, ctx, `!document.querySelector('.more-menu.is-open')`, 5*time.Second, "the menu closes under the dialog", diag)
}

// shareShot saves a screenshot when HANDCAR_SHOTS names a folder.
func shareShot(t *testing.T, p *runningPrereview, name string) {
	t.Helper()
	dir := os.Getenv("HANDCAR_SHOTS")
	if dir == "" {
		return
	}
	var png []byte
	if err := chromedp.Run(p.ctx, chromedp.CaptureScreenshot(&png)); err != nil {
		t.Logf("screenshot %s: %v", name, err)
		return
	}
	_ = os.WriteFile(filepath.Join(dir, name), png, 0o644)
}

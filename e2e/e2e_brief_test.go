//go:build browser

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/review"
)

// TestE2E_ExecBrief: the code review carries the decisions brief. A line
// that turns a lint check off gets a card on that line, at phone width; it
// holds the approval until answered, and Fine as is lets the work go on. The
// agent's decisions that name no high line are listed on one digest card.
func TestE2E_ExecBrief(t *testing.T) {
	e := newExecRun(t)
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- `a.txt` stays as it is.\n"
	out := e.start("--no-watch", "--no-plan", "--repo", e.repo, "retry the login once")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, settingsCard, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     build") {
		t.Fatalf("build not handed out:\n%s", out)
	}
	r := e.listed()
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nfunc Login() { //nolint:errcheck\n}\n")
	mustWrite(t, filepath.Join(e.runs, e.id), "decisions.md", "- Kept the name Login. login.go:3\n- Chose a map over a slice.\n- Rounded the lifetime up.\n")
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     code-review") {
		t.Fatalf("code review not opened:\n%s", out)
	}
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844)); err != nil {
		t.Fatal(err)
	}
	p.clickFile("login.go")
	const card = `[id^="qs-exec-page-brief-"]`
	ctx, cancel := within(p, 30*time.Second)
	defer cancel()
	var cards string
	if err := chromedp.Run(ctx, chromedp.WaitVisible(card, chromedp.ByQuery), chromedp.Evaluate(`[...document.querySelectorAll('`+card+`')].map(c => c.innerText.replace(/\n/g, ' ')).join(' | ')`, &cards)); err != nil {
		t.Fatalf("no brief card on the review: %v%s", err, diag())
	}
	// The decision on the suppressed line is high with it: the agent cannot
	// lower what a rule found there.
	if !strings.Contains(cards, "lint suppression: This line turns a lint check off.") || !strings.Contains(cards, "The agent decided: Kept the name Login.") || !strings.Contains(cards, "L3") {
		t.Errorf("cards: %s", cards)
	}
	// The other decisions are one digest card.
	if !strings.Contains(cards, ". Fine as is?") || strings.Contains(cards, "decisions without asking") || !strings.Contains(cards, "Look through them (2)") {
		t.Errorf("no digest card: %s%s", cards, diag())
	}
	// Approved with the high card unanswered: the review opens again, saying why.
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "BRIEF  2 marked cards still to answer") {
		t.Fatalf("the approval counted with a card unanswered:\n%s", out)
	}
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	p.clickFile("login.go")
	high := card + `:not(.is-sent)`
	if err := chromedp.Run(ctx, chromedp.WaitVisible(high, chromedp.ByQuery)); err != nil {
		t.Fatalf("the card is not on the reopened review: %v%s", err, diag())
	}
	// Answer each card Fine as is (the digest and the two high ones), allow
	// the commit, approve: the work goes on.
	for i := 0; i < 3; i++ {
		tapIn(t, p, high+` .question-option-form:nth-of-type(1) button[name='pickQuestionOption']`, "Fine as is", diag)
		_ = chromedp.Run(ctx, chromedp.Sleep(400*time.Millisecond))
	}
	p.clickFile("done.txt")
	e.approveOnHeader(p, "Commit", diag)
	if out = e.exec("next", e.id); strings.Contains(out, "BRIEF ") || !strings.Contains(out, "CODE   approved") {
		t.Fatalf("after answering:\n%s", out)
	}
}

// TestE2E_LateDecisionOneTap: the agent adds a high decision while the code
// review is open, on code the reviewer then approves as it is. One approval
// is enough: the review does not open again. The late decision is asked
// alone on the run's page, and one answer there moves the run on.
func TestE2E_LateDecisionOneTap(t *testing.T) {
	e := newExecRun(t)
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- `a.txt` stays as it is.\n"
	out := e.start("--no-watch", "--no-plan", "--repo", e.repo, "retry the login once")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, settingsCard, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     build") {
		t.Fatalf("build not handed out:\n%s", out)
	}
	r := e.listed()
	runDir := filepath.Join(e.runs, e.id)
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 1\n")
	mustWrite(t, runDir, "decisions.md", "- [high user] The login retries once; not twice. login.go:3\n")
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     code-review") {
		t.Fatalf("code review not opened:\n%s", out)
	}
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	p.clickFile("login.go")
	const card = `[id^="qs-exec-page-brief-"]:not(.is-sent)`
	ctx, cancel := within(p, 30*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.WaitVisible(card, chromedp.ByQuery)); err != nil {
		t.Fatalf("no card on the review: %v%s", err, diag())
	}
	tapIn(t, p, card+` .question-option-form:nth-of-type(1) button[name='pickQuestionOption']`, "Fine as is", diag)
	waitJSDiag(t, p, `!document.querySelector(`+jsQuote(card)+`)`, "the card answered", diag)

	// While the review is open, the agent adds a decision. The code stays.
	mustWrite(t, runDir, "decisions.md", "- [high user] The login retries once; not twice. login.go:3\n- [high user] A failed retry signs the user out; not a second try. login.go:1\n")
	p.clickFile("done.txt")
	e.approveOnHeader(p, "Commit", diag)

	ask, url := e.execAsking("next", e.id)
	page, pdiag := e.runPage(url)
	all := func() string { return diag() + pdiag() }
	if err := chromedp.Run(page.ctx, chromedp.Navigate(url), chromedp.WaitVisible(`form.ask`, chromedp.ByQuery)); err != nil {
		t.Fatalf("no question on the run's page: %v%s", err, all())
	}
	question := evalStr(t, page, `document.querySelector('form.ask').innerText`)
	for _, want := range []string{"Added after you opened the review, at login.go:1.", "A failed retry signs the user out", "Fine as is"} {
		if !strings.Contains(question, want) {
			t.Errorf("the page question has no %q: %q%s", want, question, all())
		}
	}
	if strings.Contains(question, "The login retries once") {
		t.Errorf("the page asks again about a card already answered: %q", question)
	}
	// exec stops while the question waits, and the reviewer answers then.
	ask.kill()
	if err := chromedp.Run(page.ctx,
		chromedp.Click(`//form[contains(@class,"ask")]//label[.//input[@value="Fine as is"]]`, chromedp.BySearch),
		chromedp.Click(`form.ask button[type=submit]`, chromedp.ByQuery),
		chromedp.WaitNotPresent(`form.ask`, chromedp.ByQuery)); err != nil {
		t.Fatalf("send the answer: %v%s", err, all())
	}
	// The next call takes the answer given meanwhile: no review opens again.
	if out = e.exec("next", e.id); !strings.Contains(out, "CODE   approved") || strings.Contains(out, "DO     code-review") || strings.Contains(out, "The work changed during the review") {
		t.Fatalf("one approval and one answer did not move the run on:\n%s%s", out, all())
	}
	// The review ended once: one approval, never asked for again.
	events, err := os.ReadFile(filepath.Join(p.store, review.EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(events), `"event":"end"`); n != 1 {
		t.Errorf("the code review ended %d times, want 1%s", n, all())
	}
}

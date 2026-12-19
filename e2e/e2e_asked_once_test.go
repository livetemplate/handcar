//go:build browser

package e2e

import (
	"context"
	"github.com/chromedp/cdproto/runtime"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
)

const (
	keptCard   = `[id^="qs-exec-page-kept-"]`
	choiceCard = `[id^="qs-exec-page-choice-"]`
)

// TestE2E_ExecSecondRunAsksNoSettings: the first run on a repository asks
// whether the goal's commands run and whether to use a dev stack. A second
// run there shows the kept answers on one card, asks neither again, and goes
// on with them when the reviewer approves without touching the card.
func TestE2E_ExecSecondRunAsksNoSettings(t *testing.T) {
	e := newExecRun(t)
	out := e.start("--no-watch", "--repo", e.repo, "sign the user out when a refresh fails")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, checksCard, diag)
	if n := evalInt(t, p, `document.querySelectorAll('`+keptCard+`').length`); n != 0 {
		t.Fatalf("the first run shows a kept card%s", diag())
	}
	answerGoalQuestion(t, p, 1, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "1 check(s) will be run") || !strings.Contains(out, "DO     build") {
		t.Fatalf("the first run after approval:\n%s", out)
	}

	out = e.start("--no-watch", "--repo", e.repo, "show the sign-in page after a sign-out")
	p, diag = e.review(out, "goal-review-2.log")
	e.open(p, keptCard, diag)
	phoneWidth(t, p, diag)
	captureShot(t, p.ctx, "exec-kept-settings")
	got := evalStr(t, p, `document.querySelector('`+keptCard+`').innerText`)
	for _, want := range []string{"Kept from the last run here", "go test ./auth/...", "Dev stack: none", "Keep them", "Ask me again"} {
		if !strings.Contains(got, want) {
			t.Errorf("the kept card has no %q: %q%s", want, got, diag())
		}
	}
	if n := evalInt(t, p, `document.querySelectorAll('`+checksCard+`').length`); n != 0 {
		t.Errorf("the second run asks about the commands again%s", diag())
	}
	if w := evalInt(t, p, `Math.round(Math.max(...[...document.querySelectorAll('`+keptCard+` *')].map(n => n.getBoundingClientRect().right)))`); w > 390 {
		t.Errorf("the kept card reaches %dpx on a 390px screen%s", w, diag())
	}
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
	// Approved with the card untouched: the kept answers stand.
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "1 check(s) will be run") || !strings.Contains(out, "DO     build") {
		t.Fatalf("the second run after approval:\n%s%s", out, diag())
	}
}

// TestE2E_ExecExpectedChoices: the plan lists a choice the agent expects.
// The goal and plan page asks it on its line; the reviewer picks the option
// the agent did not recommend. The build task carries that answer, and the
// code review lists the decision with their answer, with no card of its own.
func TestE2E_ExecExpectedChoices(t *testing.T) {
	e := newExecRun(t)
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- `a.txt` stays as it is.\n"
	e.plan = "# Plan\n\nRetry in `login.go`.\n\n## Choices\n\n- [high] How often does the login retry? | Twice (recommended) | Three times\n"
	out := e.start("--no-watch", "--repo", e.repo, "retry the login")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, choiceCard, diag)
	phoneWidth(t, p, diag)
	if got := evalStr(t, p, `document.querySelector('`+choiceCard+`').innerText`); !strings.Contains(got, "How often does the login retry?") || !strings.Contains(got, "Twice") || !strings.Contains(got, "Three times") {
		t.Fatalf("the choice card reads %q%s", got, diag())
	}
	captureShot(t, p.ctx, "exec-plan-choices")
	tapUntil(t, p, choiceCard+` .question-option-form:nth-of-type(2) button[name='pickQuestionOption']`,
		`document.querySelector('`+choiceCard+`').classList.contains('is-sent')`, "pick Three times", diag)
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "choice 1: How often does the login retry? The reviewer chose: Three times") || !strings.Contains(out, "DO     build") {
		t.Fatalf("the build task:\n%s", out)
	}

	r := e.listed()
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 3\n")
	mustWrite(t, e.runs+"/"+e.id, "decisions.md", "- [choice 1] The login retries three times. login.go:3\n- [low] Kept the package name. login.go:1\n")
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     code-review") {
		t.Fatalf("code review not opened:\n%s", out)
	}
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	phoneWidth(t, p, diag)
	p.clickFile("login.go")
	waitJSDiag(t, p, `!!document.querySelector('`+digestCard+`')`, "the digest", diag)
	// The choice is not asked again: no card of its own.
	if n := evalInt(t, p, `document.querySelectorAll('`+highCard+`').length`); n != 0 {
		t.Errorf("%d cards beside the digest, want none%s", n, diag())
	}
	if got := evalStr(t, p, `document.querySelector('`+digestCard+`').innerText`); !strings.Contains(got, "The agent made 1 decision without asking.") || !strings.Contains(got, "the 1 you chose with the plan") {
		t.Errorf("the digest reads %q%s", got, diag())
	}
	tapIn(t, p, digestCard+` button[name='toggleDigest']`, "open the list", diag)
	waitJSDiag(t, p, `document.querySelectorAll('`+digestCard+` .digest-entry').length === 2`, "two entries", diag)
	captureShot(t, p.ctx, "exec-digest-chosen")
	chosen := evalStr(t, p, `(() => { const e = [...document.querySelectorAll('`+digestCard+` .digest-entry')].find(e => e.innerText.includes('retries three times')); return e ? e.className + ' | ' + e.innerText : ''; })()`)
	// The agent's mark settles nothing: the entry shows the plan's question
	// and the reviewer's answer beside what the agent says it built.
	if strings.Contains(chosen, "is-settled") || !strings.Contains(chosen, "The plan asked: How often does the login retry? You chose: Three times.") {
		t.Errorf("the chosen entry = %q%s", chosen, diag())
	}
	if got := evalStr(t, p, `document.querySelector('`+digestCard+`').innerText`); !strings.Contains(got, "You chose with the plan") {
		t.Errorf("the list has no heading for what the reviewer chose: %q", got)
	}
}

// phoneWidth sets a phone's viewport and waits for the page to lay out at it:
// a tap sent while the page still reflows lands where the control was.
func phoneWidth(t *testing.T, p *runningPrereview, diag func() string) {
	t.Helper()
	if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844)); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, `window.innerWidth === 390 && document.documentElement.clientWidth <= 390`, "the page at phone width", diag)
	if err := chromedp.Run(p.ctx, chromedp.Evaluate(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))`, nil, func(ep *runtime.EvaluateParams) *runtime.EvaluateParams { return ep.WithAwaitPromise(true) })); err != nil {
		t.Fatal(err)
	}
}

// tapUntil taps sel until done holds. A change of viewport makes the page
// report what it shows, and the server's answer can move the control between
// the moment chromedp reads its place and the click, so one tap can miss.
func tapUntil(t *testing.T, p *runningPrereview, sel, done, what string, diag func() string) {
	t.Helper()
	for try := 0; try < 5; try++ {
		tapIn(t, p, sel, what, diag)
		ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
		err := chromedp.Run(ctx, chromedp.Poll(done, nil, chromedp.WithPollingInterval(50*time.Millisecond)))
		cancel()
		if err == nil {
			return
		}
	}
	t.Fatalf("%s: never took effect%s", what, diag())
}

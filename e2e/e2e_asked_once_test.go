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

// TestE2E_SettingsCardDecided: the card that shows what the page decided says
// what it decided and fits a 390px screen.
func TestE2E_SettingsCardDecided(t *testing.T) {
	e := newExecRun(t)
	out := e.start("--no-watch", "--repo", e.repo, "sign the user out when a refresh fails")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, keptCard, diag)
	if n := evalInt(t, p, `document.querySelectorAll('`+checksCard+`').length`); n != 0 {
		t.Fatalf("the page asks about the commands%s", diag())
	}
	phoneWidth(t, p, diag)
	captureShot(t, p.ctx, "exec-kept-settings")
	got := evalStr(t, p, `document.querySelector('`+keptCard+`').innerText`)
	for _, want := range []string{"Settings for this run", "go test ./auth/...", "Dev stack: none", "Go ahead", "Ask me again"} {
		if !strings.Contains(got, want) {
			t.Errorf("the card has no %q: %q%s", want, got, diag())
		}
	}
	if w := evalInt(t, p, `Math.round(Math.max(...[...document.querySelectorAll('`+keptCard+` *')].map(n => n.getBoundingClientRect().right)))`); w > 390 {
		t.Errorf("the card reaches %dpx on a 390px screen%s", w, diag())
	}
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
}

// TestE2E_ExecSettingsDecided: the goal and plan page does not ask whether the
// goal's commands run or whether to use a dev stack. It decides, and shows the
// result on one card that fits a phone. Approving with the card untouched goes
// on with it. Ask me again opens the page with the questions; what the
// reviewer answers there is kept, and a later run shows it as kept.
func TestE2E_ExecSettingsDecided(t *testing.T) {
	e := newExecRun(t)
	out := e.start("--no-watch", "--repo", e.repo, "sign the user out when a refresh fails")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, keptCard, diag)
	if n := evalInt(t, p, `document.querySelectorAll('`+checksCard+`').length`); n != 0 {
		t.Fatalf("the first run asks about the commands%s", diag())
	}
	// Approved with the card untouched: the decision stands, and the commands run.
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "1 check(s) will be run") || !strings.Contains(out, "DO     build") {
		t.Fatalf("the first run after approval:\n%s%s", out, diag())
	}
	if kept := keptRepos(t, e.repo)[e.repo]; kept["no_checks"] != nil || kept["checks"] != nil {
		t.Errorf("a decision was kept as an answer: %v", kept)
	}

	// Ask me again: the page opens again with the commands question.
	out = e.start("--no-watch", "--repo", e.repo, "show the sign-in page after a sign-out")
	p, diag = e.review(out, "goal-review-2.log")
	e.open(p, keptCard, diag)
	tapIn(t, p, keptCard+` .question-option-form:nth-of-type(2) button[name='pickQuestionOption']`, "ask me again", diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	out = e.exec("next", e.id)
	if !strings.Contains(out, "opens again") {
		t.Fatalf("Ask me again did not open the page again:\n%s%s", out, diag())
	}
	p, diag = e.review(out, "goal-review-3.log")
	e.open(p, checksCard, diag)
	answerGoalQuestion(t, p, 2, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "no command will be run") {
		t.Fatalf("the answer was not used:\n%s%s", out, diag())
	}

	// The next run shows what was answered as kept.
	out = e.start("--no-watch", "--repo", e.repo, "show the sign-out time")
	p, diag = e.review(out, "goal-review-4.log")
	e.open(p, keptCard, diag)
	if got := evalStr(t, p, `document.querySelector('`+keptCard+`').innerText`); !strings.Contains(got, "no command is run") {
		t.Errorf("the kept answer is not shown: %q%s", got, diag())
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
	if got := evalStr(t, p, `document.querySelector('`+digestCard+`').innerText`); !strings.Contains(got, "Kept the package name. Plus 1 you chose with the plan. Fine as is?") {
		t.Errorf("the digest reads %q%s", got, diag())
	}
	openDigest(t, p, digestCard, diag)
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
		if try > 0 && evalInt(t, p, `(`+done+`) ? 1 : 0`) == 1 {
			return // the last tap took effect late, and its control can be gone
		}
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

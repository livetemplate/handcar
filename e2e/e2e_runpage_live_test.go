//go:build browser

// End-to-end for the run page's live updates (#360): the timeline updates by
// itself on every device that has it open, keeps what the reviewer types in
// its question, shows the plan's steps, and still opens a review by itself.
// Run with: go test -tags=browser -run 'TestE2E_RunPage' ./e2e/...

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
	rq "github.com/livetemplate/handcar/internal/review"
)

const livePlan = "# Plan\n\nRetry inside the refresh call.\n\n## Progress\n\n- [ ] Retry inside the refresh call\n- [ ] Test the retry\n"

// toBuild drives a run to its build, with nothing waiting for the reviewer,
// and returns the run's address.
func toBuild(t *testing.T, e *execRun) string {
	t.Helper()
	e.plan = livePlan
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- The login still works.\n"
	out := e.start("--repo", e.repo, "retry the login once")
	p, diag := e.review(out, "goal-review.log")
	if err := chromedp.Run(p.ctx, chromedp.Navigate(p.url)); err != nil {
		t.Fatal(err)
	}
	answerGoalQuestion(t, p, 1, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     build") {
		t.Fatalf("build not handed out:\n%s", out)
	}
	return p.url
}

// openOnDevice opens the run's address in a browser of its own, with its own
// cookies, as a second phone would.
func openOnDevice(t *testing.T, e *execRun, address string) (*runningPrereview, func() string) {
	t.Helper()
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(findChromium(t)), chromedp.Flag("headless", true), chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true), chromedp.WindowSize(390, 844))...)
	ctx, cancel := chromedp.NewContext(allocCtx)
	t.Cleanup(func() { cancel(); allocCancel() })
	p := &runningPrereview{t: t, url: address, repo: filepath.Join(e.runs, e.id), binary: e.binary, stderr: newBytesBuf(), ctx: ctx}
	page := captureDiag(t, p)
	statuses := wsHandshakes(t, ctx)
	diag := func() string {
		b, _ := os.ReadFile(filepath.Join(e.runs, e.id, "page.log"))
		return page() + "\nrun page log:\n" + string(b)
	}
	if err := chromedp.Run(ctx, chromedp.EmulateViewport(390, 844), chromedp.Navigate(address), chromedp.WaitVisible(`main.rp ol`, chromedp.ByQuery)); err != nil {
		t.Fatalf("open the timeline: %v%s", err, diag())
	}
	waitUpgraded(t, statuses, "the run page's socket", diag)
	// A reload would clear this: a push must not.
	if err := chromedp.Run(ctx, chromedp.Evaluate(`window.__notReloaded = true`, nil)); err != nil {
		t.Fatal(err)
	}
	return p, diag
}

// setPlan writes the run's plan, as the agent does when it ticks a step.
func setPlan(t *testing.T, e *execRun, plan string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.runs, e.id, "plan.md"), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestE2E_RunPageLive: two devices with the run's page open both get each
// update without a reload: a ticked step, a step the agent added, and then
// the review that opens, which each device opens by itself.
func TestE2E_RunPageLive(t *testing.T) {
	e := newExecRun(t)
	address := toBuild(t, e)
	a, diagA := openOnDevice(t, e, address)
	b, diagB := openOnDevice(t, e, address)
	both := func() string { return "\n=== device A ===" + diagA() + "\n=== device B ===" + diagB() }
	if n := evalInt(t, a, `document.querySelectorAll('meta[http-equiv="refresh"], script:not([src])').length`); n != 0 {
		t.Errorf("the timeline reloads itself on a timer, or runs a script of its own%s", both())
	}
	for _, p := range []*runningPrereview{a, b} {
		if got := evalStr(t, p, `document.querySelector('.rp-steps summary').innerText`); !strings.Contains(got, "Plan: 0 of 2 steps done") {
			t.Errorf("the plan's count = %q%s", got, both())
		}
	}

	// The agent ticks its first step and adds one, with its reason.
	setPlan(t, e, strings.Replace(livePlan, "- [ ] Retry", "- [x] Retry", 1)+"- [ ] Make the button bigger (added: you asked for it)\n")
	for name, p := range map[string]*runningPrereview{"A": a, "B": b} {
		waitJSDiag(t, p, `(document.querySelector('.rp-steps summary') || {innerText: ''}).innerText.includes('Plan: 1 of 3 steps done') && window.__notReloaded === true`, "device "+name+": the ticked step, with no reload", both)
		steps := evalStr(t, p, `[...document.querySelectorAll('.rp-steps li')].map(li => li.className + ' ' + li.textContent.replace(/\s+/g, ' ')).join(' | ')`)
		for _, want := range []string{"ok ✓Retry inside the refresh call", "now ●Test the retry", "+ Make the button bigger", "added: you asked for it"} {
			if !strings.Contains(steps, want) {
				t.Errorf("device %s: the plan's steps do not show %q: %s%s", name, want, steps, both())
			}
		}
	}
	if n := evalInt(t, a, `document.querySelectorAll('.rp-round').length`); n != 1 {
		t.Errorf("rounds = %d, want 1 before any move back%s", n, both())
	}

	// Device B loses its socket, as a phone that sleeps does, and stays off
	// until its client gave up on the socket.
	setOffline(t, b, true)
	for deadline := time.Now().Add(40 * time.Second); !consoleShows(diagB, "falling back to HTTP"); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			setOffline(t, b, false)
			t.Fatalf("device B never lost its socket%s", both())
		}
	}

	// The checks pass and the code review opens: device A opens it, and
	// device B opens it once it is back on the network.
	r := e.listed()
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	if out := e.exec("next", e.id); !strings.Contains(out, "DO     code-review") {
		t.Fatalf("code review not handed out:\n%s", out)
	}
	for _, name := range []string{"A", "B"} {
		p := map[string]*runningPrereview{"A": a, "B": b}[name]
		if name == "B" {
			setOffline(t, b, false)
		}
		ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
		err := chromedp.Run(ctx, chromedp.WaitVisible(`header.bar .next-step-go`, chromedp.ByQuery))
		cancel()
		if err != nil {
			t.Fatalf("device %s did not open the code review by itself: %v%s", name, err, both())
		}
		if path := evalStr(t, p, `location.pathname`); !strings.HasPrefix(path, "/s/") {
			t.Errorf("device %s is at %q, not the review%s", name, path, both())
		}
	}
}

// TestE2E_RunPageAnswerKept: what the reviewer typed in the page's question
// stays when the page updates under it. A new question replaces the form.
func TestE2E_RunPageAnswerKept(t *testing.T) {
	e := newExecRun(t)
	address := toBuild(t, e)
	p, diag := openOnDevice(t, e, address)
	ask := func(id string) {
		q := rq.QuestionSet{ID: id, Steps: []rq.QuestionStep{{ID: "next", Prompt: "How should the retry wait?",
			Options: []rq.QuestionOption{{Label: "One second"}, {Label: "Back off"}}}}}
		data, _ := json.Marshal(q)
		if err := os.WriteFile(filepath.Join(e.runs, e.id, execrun.QuestionFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ask("exec-ask-1")
	waitJSDiag(t, p, `!!document.querySelector('form.ask[data-key="ask-exec-ask-1"]') && window.__notReloaded === true`, "the question, with no reload", diag)
	const typed = "Wait two seconds, then give up."
	if err := chromedp.Run(p.ctx,
		chromedp.Click(`//form[contains(@class,"ask")]//label[.//input[@value="Back off"]]`, chromedp.BySearch),
		chromedp.SendKeys(`form.ask textarea`, typed, chromedp.ByQuery)); err != nil {
		t.Fatalf("answer: %v%s", err, diag())
	}
	// A push while the reviewer types: the ticked step shows, the answer stays.
	setPlan(t, e, strings.Replace(livePlan, "- [ ] Retry", "- [x] Retry", 1))
	waitJSDiag(t, p, `document.querySelector('.rp-steps summary').innerText.includes('Plan: 1 of 2 steps done')`, "the push", diag)
	if got := evalStr(t, p, `document.querySelector('form.ask textarea').value + ' / ' + ((document.querySelector('form.ask input:checked') || {}).value || 'none')`); got != typed+" / Back off" {
		t.Errorf("after the push the answer is %q, want what was typed%s", got, diag())
	}
	if evalInt(t, p, `window.__notReloaded === true ? 1 : 0`) != 1 {
		t.Errorf("the page reloaded%s", diag())
	}
	// A new question takes the old one's place, empty.
	ask("exec-ask-2")
	waitJSDiag(t, p, `!!document.querySelector('form.ask[data-key="ask-exec-ask-2"]') && !document.querySelector('form.ask[data-key="ask-exec-ask-1"]')`, "the new question", diag)
	if got := evalStr(t, p, `document.querySelector('form.ask textarea').value`); got != "" {
		t.Errorf("the new question kept the old answer %q%s", got, diag())
	}
}

//go:build browser

// End-to-end for the run page's status line and plan progress (exec-flow,
// decisions 26, 27 and 43).
// Run with: go test -tags=browser -run 'TestE2E_RunPageStatus' ./e2e/...

package e2e

import (
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
)

// TestE2E_RunPageStatus: above the timeline, the run's page says who the run
// waits on, the round and for how long, and how far the plan is. On a phone
// the line is on the first screen with no sideways scroll, in each state: the
// agent working, CI and reviewers, a release, and the reviewer.
func TestE2E_RunPageStatus(t *testing.T) {
	w := startPaceRun(t)
	e := w.e
	p, diag := w.page, w.diag
	origin := p.url[:strings.Index(p.url, "/?")]
	store := execrun.Store{Root: e.runs}
	mustWrite(t, w.runDir(), "plan.md", "# Plan\n\n## Progress\n- [x] Read the login code\n- [x] Add the retry\n- [ ] Test it\n- [ ] Update the docs\n")
	pr := "https://git.example/acme/app/pull/605"
	states := []struct {
		name, who, head, detail string
		set                     func(r *execrun.Run)
	}{
		{"agent", "agent", "The agent is working · Build", "nothing for you to do", func(r *execrun.Run) {}},
		{"ci", "others", "Waiting on CI and reviewers · pull request 605", "round 2", func(r *execrun.Run) {
			r.Stage, r.PR, r.Rounds = execrun.StageWatch, pr, 1
		}},
		{"release", "others", "Waiting on a release of core · pull request 605", "the agent updates the dependency once it is out", func(r *execrun.Run) {
			r.WaitRelease = &execrun.ReleaseWait{Repo: "app", PR: pr, Merged: []string{"core"}}
		}},
		{"you", "you", "Waiting on you · the run is paused", "the run goes on when you are done", func(r *execrun.Run) {
			r.WaitRelease = nil
			r.Stage, r.PausedAt, r.PausedReason = execrun.StagePaused, execrun.StageWatch, "The pull request has had 5 rounds of fixes."
		}},
	}
	for _, s := range states {
		r, err := store.Load(e.id)
		if err != nil {
			t.Fatal(err)
		}
		s.set(r)
		if err := store.Save(r); err != nil {
			t.Fatal(err)
		}
		if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844), chromedp.Navigate(origin+"/_run/")); err != nil {
			t.Fatal(err)
		}
		waitJSDiag(t, p, "!!document.querySelector('.rp-status.is-"+s.who+"')", "the status line of "+s.name, diag)
		text := evalStr(t, p, "document.querySelector('.rp-status').innerText")
		if !strings.Contains(text, s.head) || !strings.Contains(text, s.detail) || !strings.Contains(text, "so far") {
			t.Errorf("%s: the status reads %q, want %q and %q%s", s.name, text, s.head, s.detail, diag())
		}
		if plan := evalStr(t, p, "(document.querySelector('.rp-plan') || {innerText: ''}).innerText"); !strings.Contains(plan, "Plan: 2 of 4 steps done") {
			t.Errorf("%s: the plan's progress reads %q%s", s.name, plan, diag())
		}
		if now := evalInt(t, p, "Number(document.querySelector('.rp-prog').getAttribute('aria-valuenow'))"); now != 2 {
			t.Errorf("%s: the progress bar says %d, want 2%s", s.name, now, diag())
		}
		// On the first screen of a phone, with nothing to scroll sideways.
		if bottom := evalInt(t, p, "Math.round(document.querySelector('.rp-plan').getBoundingClientRect().bottom)"); bottom > 844 {
			t.Errorf("%s: the status and the plan end at %dpx, below a phone's first screen%s", s.name, bottom, diag())
		}
		if wide := evalInt(t, p, "Math.max(document.documentElement.scrollWidth, ...[...document.querySelectorAll('.rp-status, .rp-status *, .rp-plan, .rp-plan *')].map(el => Math.round(el.getBoundingClientRect().right)))"); wide > 390 {
			t.Errorf("%s: the status reaches %dpx on a 390px screen%s", s.name, wide, diag())
		}
		// The line under the timeline agrees with the status above it.
		body := evalStr(t, p, "document.body.innerText")
		if needs := strings.Contains(body, "Nothing needs you"); needs != (s.name == "agent" || s.name == "ci") {
			t.Errorf("%s: \"Nothing needs you\" shown = %v%s", s.name, needs, diag())
		}
		captureShot(t, p.ctx, "exec-run-page-status-"+s.name)
	}
}

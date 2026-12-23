//go:build browser

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/review"
)

const (
	digestCard = `[id^="qs-exec-page-brief-digest-"]`
	// highCard is a brief card that stands alone.
	highCard = `[id^="qs-exec-page-brief-"]:not([id^="qs-exec-page-brief-digest-"])`
)

// toCodeReview takes a run with the goal approved to its code review, with
// the work and the decisions file write makes.
func toCodeReview(t *testing.T, e *execRun, write func(worktree, runDir string)) (*runningPrereview, func() string) {
	t.Helper()
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- `a.txt` stays as it is.\n"
	out := e.start("--no-watch", "--no-plan", "--repo", e.repo, "retry the login once")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, settingsCard, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     build") {
		t.Fatalf("build not handed out:\n%s", out)
	}
	write(e.listed().Worktree, filepath.Join(e.runs, e.id))
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     code-review") {
		t.Fatalf("code review not opened:\n%s", out)
	}
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	return p, diag
}

// TestE2E_ExecDigest: a change with 12 skipped tests and 20 decisions asks
// two things, at phone width: one high card for the skipped tests, and one
// "Decided for you" card for the decisions. The list opens, an entry pulled
// out gets a card of its own, "You should have asked" is recorded, and Fine
// as is settles every entry.
func TestE2E_ExecDigest(t *testing.T) {
	e := newExecRun(t)
	p, diag := toCodeReview(t, e, func(wt, run string) {
		mustWrite(t, wt, "done.txt", "ok\n")
		var tests, decisions strings.Builder
		tests.WriteString("package login\n\nimport \"testing\"\n")
		for i := 1; i <= 12; i++ {
			fmt.Fprintf(&tests, "\nfunc TestCase%d(t *testing.T) {\n\tt.Skip(\"flaky %d\")\n}\n", i, i)
		}
		mustWrite(t, wt, "login_test.go", tests.String())
		mustWrite(t, wt, "login.go", "package login\n\nvar retries = 2\n")
		decisions.WriteString("- Retry twice; not three times (10 minutes to redo). login.go:3\n")
		for i := 2; i <= 20; i++ {
			fmt.Fprintf(&decisions, "- [low] Decision number %d.\n", i)
		}
		mustWrite(t, run, "decisions.md", decisions.String())
	})
	if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844)); err != nil {
		t.Fatal(err)
	}
	p.clickFile("login_test.go")
	waitJSDiag(t, p, `!!document.querySelector('`+digestCard+`') && !!document.querySelector('`+highCard+`')`, "the two cards", diag)
	if n := evalInt(t, p, `document.querySelectorAll('`+highCard+`').length`); n != 1 {
		t.Errorf("%d high cards for 12 skipped tests, want one%s", n, diag())
	}
	// Twelve lines are too long for a card: it links to them in full.
	if got := evalStr(t, p, `document.querySelector('`+highCard+` .question-prompt').innerText`); !strings.Contains(got, "skipped test: 12 places.") || !strings.Contains(got, "Read it in full") {
		t.Errorf("the high card reads %q", got)
	}
	if got := evalStr(t, p, `document.querySelector('`+digestCard+`').innerText`); !strings.Contains(got, "Retry twice. Decision number 2. ") || !strings.Contains(got, " more in the list. Fine as is?") || strings.Contains(got, "Read it in full") || !strings.Contains(got, "Look through them (20)") {
		t.Errorf("the digest card reads %q", got)
	}
	// The list, by heading, with what was not built under the entry.
	captureShot(t, p.ctx, "exec-digest")
	openDigest(t, p, digestCard, diag)
	waitJSDiag(t, p, `document.querySelectorAll('`+digestCard+` .digest-entry').length === 20`, "20 entries listed", diag)
	first := digestCard + ` .digest-entry:first-child`
	if got := evalStr(t, p, `document.querySelector('`+first+`').innerText`); !strings.Contains(got, "Retry twice; not three times") || !strings.Contains(got, "Not built: three times (10 minutes to redo)") || !strings.Contains(got, "login.go:3") {
		t.Errorf("the first entry reads %q", got)
	}
	captureShot(t, p.ctx, "exec-digest-open")
	// Nothing in the list overflows a phone.
	if w := evalInt(t, p, `Math.round(Math.max(...[...document.querySelectorAll('`+digestCard+` *')].map(n => n.getBoundingClientRect().right)))`); w > 390 {
		t.Errorf("the list reaches %dpx on a 390px screen%s", w, diag())
	}
	// "You should have asked" is recorded for whoever sets the levels.
	second := digestCard + ` .digest-entry:nth-child(2)`
	tapIn(t, p, second+` button[name='shouldHaveAsked']`, "You should have asked", diag)
	waitJSDiag(t, p, `document.querySelector(`+jsQuote(second+` button[name='shouldHaveAsked']`)+`).getAttribute('aria-pressed') === 'true'`, "the mark shows", diag)
	marks := review.LoadShouldHaveAsked(filepath.Join(p.store, review.CommentsFileName))
	if len(marks) != 1 || marks[0].Text != "Decision number 2." || marks[0].Level != review.LevelLow {
		t.Errorf("marks = %+v", marks)
	}
	// Pull out: the entry gets a card of its own on its line, with what was
	// built and what was not.
	tapIn(t, p, first+` button[name='pullOutDigestEntry']`, "Pull out", diag)
	pulled := highCard + `:not(.is-sent)`
	waitJSDiag(t, p, `(() => { const c = [...document.querySelectorAll('`+pulled+`')].find(c => c.innerText.includes('Retry twice')); return !!c && c.innerText.includes('Three times') && c.innerText.includes('10 minutes to redo'); })()`, "the pulled-out card with both options", diag)
	captureShot(t, p.ctx, "exec-digest-pulled")
	// Fine as is on the digest, and on the two cards: the work goes on, and
	// every entry is settled.
	p.clickFile("login_test.go")
	waitJSDiag(t, p, `!!document.querySelector('`+digestCard+`')`, "back on the digest", diag)
	tapIn(t, p, digestCard+` button[name='pickQuestionOption']`, "Fine as is on the digest", diag)
	waitJSDiag(t, p, `document.querySelector('`+digestCard+`').classList.contains('is-sent')`, "the digest answered", diag)
	tapIn(t, p, highCard+`:not(.is-sent) .question-option-form:nth-of-type(1) button[name='pickQuestionOption']`, "Fine as is on the skipped tests", diag)
	waitJSDiag(t, p, `!document.querySelector('`+highCard+`:not(.is-sent)')`, "the high card answered", diag)
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
	p.clickFile("done.txt")
	e.approveOnHeader(p, "Commit", diag)
	if out := e.exec("next", e.id); strings.Contains(out, "BRIEF ") || !strings.Contains(out, "CODE   approved") {
		t.Fatalf("after answering:\n%s", out)
	}
	// The 20 decisions, the answered card for the skipped tests, and each of the
	// 12 tests on it: a later round does not stop the run for one already
	// answered.
	if r := e.listed(); len(r.BriefSettled) != 33 {
		t.Errorf("%d entries settled, want 33: %v", len(r.BriefSettled), r.BriefSettled)
	}
}

// TestE2E_ExecReverseDecision: the reviewer pulls a decision out of the
// digest and picks what the agent did not build. The work goes back once,
// with that answer. The next review marks the redone decision as new and
// changed at the reviewer's word, and the other answers stand.
func TestE2E_ExecReverseDecision(t *testing.T) {
	e := newExecRun(t)
	const decisions = "- Retry twice; not three times (10 minutes to redo). login.go:3\n- [low] Kept the package name. login.go:1\n"
	p, diag := toCodeReview(t, e, func(wt, run string) {
		mustWrite(t, wt, "done.txt", "ok\n")
		mustWrite(t, wt, "login.go", "package login\n\nvar retries = 2\n")
		mustWrite(t, run, "decisions.md", decisions)
	})
	p.clickFile("login.go")
	waitJSDiag(t, p, `!!document.querySelector('`+digestCard+`')`, "the digest", diag)
	openDigest(t, p, digestCard, diag)
	tapIn(t, p, digestCard+` .digest-entry:first-child button[name='pullOutDigestEntry']`, "Pull out", diag)
	pulled := highCard + `:not(.is-sent)`
	waitJSDiag(t, p, `!!document.querySelector(`+jsQuote(pulled+` .question-option-form:nth-of-type(2) button[name='pickQuestionOption']`)+`)`, "the pulled-out card", diag)
	tapIn(t, p, pulled+` .question-option-form:nth-of-type(2) button[name='pickQuestionOption']`, "Three times", diag)
	waitJSDiag(t, p, `!document.querySelector('`+pulled+`')`, "the reversal is noted", diag)
	tapIn(t, p, digestCard+` button[name='pickQuestionOption']`, "Fine as is on the rest", diag)
	waitJSDiag(t, p, `document.querySelector('`+digestCard+`').classList.contains('is-sent')`, "the digest answered", diag)
	p.clickFile("done.txt")
	e.approveOnHeader(p, "Commit", diag)
	out := e.exec("next", e.id)
	if !strings.Contains(out, "BRIEF  1 change(s) asked; back to the build") || !strings.Contains(out, "They chose what you did not build: Three times.") {
		t.Fatalf("the reversal did not send the work back with the answer:\n%s", out)
	}
	// The agent rebuilds that one decision. The next review asks about it
	// alone: it is new, and the other entry is still settled.
	r := e.listed()
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 3\n")
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     code-review") || !strings.Contains(out, "BRIEF  1 new since the last round") {
		t.Fatalf("the next review:\n%s", out)
	}
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	p.clickFile("login.go")
	waitJSDiag(t, p, `!!document.querySelector('`+digestCard+`:not(.is-closed)')`, "the new digest", diag)
	open := digestCard + `:not(.is-closed)`
	openDigest(t, p, open, diag)
	waitJSDiag(t, p, `document.querySelectorAll('`+open+` .digest-entry').length === 2`, "the entries", diag)
	got := evalStr(t, p, `[...document.querySelectorAll('`+open+` .digest-entry')].map(li => li.innerText.replace(/\n/g, ' ')).join(' | ')`)
	entries := strings.Split(got, " | ")
	if !strings.HasPrefix(entries[0], "new Retry twice") || !strings.Contains(entries[0], "Changed at your word.") {
		t.Errorf("the redone entry reads %q%s", entries[0], diag())
	}
	if strings.HasPrefix(entries[1], "new") || evalInt(t, p, `document.querySelectorAll('`+open+` .digest-entry.is-settled').length`) != 1 {
		t.Errorf("the other entry did not stay settled: %q%s", entries[1], diag())
	}
}

// openDigest opens the list of decisions on card and waits for it to show
// open. Many of these tests have just changed the viewport, and the page's
// answer to that can move the button under one tap (see tapUntil).
func openDigest(t *testing.T, p *runningPrereview, card string, diag func() string) {
	t.Helper()
	tapUntil(t, p, card+` button[name='toggleDigest']`,
		`document.querySelector(`+jsQuote(card+` button[name='toggleDigest']`)+`)?.getAttribute('aria-expanded') === 'true'`, "open the list", diag)
}

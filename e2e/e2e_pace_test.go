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
	"github.com/livetemplate/handcar/internal/execrun"
)

const (
	paceFastCard = `[id^="qs-exec-page-pace-fast-"]`
	paceSlowCard = `[id^="qs-exec-page-pace-slow-"]`
)

// paceRun is an exec run that goes on by itself, with a fake host. Each
// comment a person leaves on its pull request starts a round, and a round
// stops only for a card the reviewer must answer.
type paceRun struct {
	t        *testing.T
	e        *execRun
	tools    string
	r        execrun.Run
	comments []string
	page     *runningPrereview // the browser the goal was approved in
	diag     func() string
}

// startPaceRun takes a run through its goal's approval.
func startPaceRun(t *testing.T, args ...string) *paceRun {
	t.Helper()
	e := newExecRun(t)
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- The login works.\n"
	tools, bare, _ := fakeHost(t, e)
	e.sendsByPR(bare)
	out := e.start(append([]string{"--review", "before-merge"}, append(args, "--no-plan", "--repo", e.repo, "retry the login once")...)...)
	p, diag := e.review(out, "goal-review.log")
	e.open(p, settingsCard, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	e.exec("next", e.id)
	return &paceRun{t: t, e: e, tools: tools, r: e.listed(), page: p, diag: diag}
}

func (w *paceRun) runDir() string { return filepath.Join(w.e.runs, w.e.id) }

// decide adds the agent's decisions, a line each.
func (w *paceRun) decide(lines ...string) {
	w.t.Helper()
	old, _ := os.ReadFile(filepath.Join(w.runDir(), "decisions.md"))
	mustWrite(w.t, w.runDir(), "decisions.md", string(old)+strings.Join(lines, "\n")+"\n")
}

// codeReview opens the code review exec printed, on file.
func (w *paceRun) codeReview(out, file string) (*runningPrereview, func() string) {
	w.t.Helper()
	if !strings.Contains(out, "DO     code-review") {
		w.t.Fatalf("no code review:\n%s", out)
	}
	p, diag := w.e.review(out, "code-review.log")
	w.e.open(p, `#files-drawer button.file-btn`, diag)
	p.clickFile(file)
	return p, diag
}

// fineAll answers each card of its own that waits with Fine as is.
func fineAll(t *testing.T, p *runningPrereview, n int, diag func() string) {
	t.Helper()
	waiting := highCard + `:not(.is-sent)`
	waitJSDiag(t, p, `!!document.querySelector(`+jsQuote(waiting)+`)`, "a card to answer", diag)
	if got := evalInt(t, p, `document.querySelectorAll(`+jsQuote(waiting)+`).length`); got != n {
		t.Fatalf("%d cards wait for an answer, want %d%s", got, n, diag())
	}
	for i := n; i > 0; i-- {
		left := fmt.Sprintf(`document.querySelectorAll(%s).length < %d`, jsQuote(waiting), i)
		tapUntil(t, p, waiting+` .question-option-form:nth-of-type(1) button[name='pickQuestionOption']`, left, "Fine as is", diag)
	}
}

// firstPush approves the first code review and takes the run to its draft
// pull request.
func (w *paceRun) firstPush(p *runningPrereview, diag func() string) {
	w.t.Helper()
	w.e.approveOnHeader(p, "Commit and push", diag)
	if out := w.e.exec("next", w.e.id); !strings.Contains(out, "DO     commit") {
		w.t.Fatalf("no commit task:\n%s%s", out, diag())
	}
	runCmd(w.t, w.r.Worktree, "git", "add", "-A")
	runCmd(w.t, w.r.Worktree, "git", "commit", "-q", "-m", "Retry the login once")
	mustWrite(w.t, w.runDir(), "pr.md", "Retry the login once\n\nA failed login now retries.\n")
	if out := w.e.exec("next", w.e.id); !strings.Contains(out, "DO     watch") {
		w.t.Fatalf("not watching:\n%s", out)
	}
}

// round is a person's comment and the agent's fix for it: file is written,
// with the decisions the agent made. It returns what exec printed after the
// fix, which is the next watch or a code review.
func (w *paceRun) round(file, content string, decisions ...string) string {
	w.t.Helper()
	n := len(w.comments) + 1
	w.comments = append(w.comments, fmt.Sprintf(`{"id":%d,"body":"Please change it, part %d.","updated_at":"2026-12-07T1%d:00:00Z","user":{"login":"sam","type":"User"}}`, 10+n, n, n))
	mustWrite(w.t, w.tools, "comments.json", "[["+strings.Join(w.comments, ",")+"]]")
	if out := w.e.exec("next", w.e.id); !strings.Contains(out, "DO     fix") {
		w.t.Fatalf("no fix task for comment %d:\n%s", n, out)
	}
	mustWrite(w.t, w.r.Worktree, file, content)
	mustWrite(w.t, w.runDir(), "commit.txt", fmt.Sprintf("Change it, part %d\n", n))
	w.decide(decisions...)
	return w.e.exec("next", w.e.id)
}

// pushRound approves a round's code review, which commits and pushes it.
func (w *paceRun) pushRound(p *runningPrereview, diag func() string) string {
	w.t.Helper()
	w.e.approveOnHeader(p, "Commit and push", diag)
	// A learning task can come first; the run goes on at the next call.
	all := w.e.exec("next", w.e.id)
	for i := 0; i < 3 && !strings.Contains(all, "DO     watch"); i++ {
		all += w.e.exec("next", w.e.id)
	}
	if !strings.Contains(all, "DO     watch") {
		w.t.Fatalf("the round was not pushed:\n%s%s", all, diag())
	}
	return all
}

// keptAsk is what the test's library keeps for the run's repository.
func (w *paceRun) kept() map[string]any {
	w.t.Helper()
	for _, s := range keptRepos(w.t, w.e.repo) {
		return s
	}
	return nil
}

// TestE2E_PaceOffer: a reviewer who is asked everything takes the answer as
// it is eight times in a row, quickly. The next review offers to ask less,
// once. Yes, saved for the repository, sets the run to ask only what matters
// and is kept for the next run there.
func TestE2E_PaceOffer(t *testing.T) {
	w := startPaceRun(t, "--ask", "all")
	e, r := w.e, w.r
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar a = 1\nvar b = 2\nvar c = 3\nvar d = 4\n")
	w.decide("- [low] Name a. login.go:3", "- [low] Name b. login.go:4", "- [low] Name c. login.go:5", "- [low] Name d. login.go:6")
	p, diag := w.codeReview(e.exec("next", e.id), "login.go")
	// Asked everything: each decision is a card of its own, and no list.
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(highCard)+`).length`); n != 4 {
		t.Fatalf("%d cards of their own, want 4%s", n, diag())
	}
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(digestCard)+`).length`); n != 0 {
		t.Errorf("a Decided for you list on a run that asks everything%s", diag())
	}
	fineAll(t, p, 4, diag)
	w.firstPush(p, diag)
	if got := e.listed(); got.Pace.Streak != 4 || got.Ask != execrun.AskAll {
		t.Fatalf("after four answers: streak %d ask %q", got.Pace.Streak, got.Ask)
	}

	// Four more, in a round.
	out := w.round("more.go", "package login\n\nvar e = 5\nvar f = 6\nvar g = 7\nvar h = 8\n",
		"- [low] Name e. more.go:3", "- [low] Name f. more.go:4", "- [low] Name g. more.go:5", "- [low] Name h. more.go:6")
	p, diag = w.codeReview(out, "more.go")
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(paceFastCard)+`).length`); n != 0 {
		t.Fatalf("offered after four answers%s", diag())
	}
	fineAll(t, p, 4, diag)
	w.pushRound(p, diag)
	if got := e.listed(); got.Pace.Streak != 8 || got.Ask != execrun.AskAll {
		t.Fatalf("after eight answers: streak %d ask %q: the level is the reviewer's to lower", got.Pace.Streak, got.Ask)
	}

	// The next review carries the offer.
	out = w.round("last.go", "package login\n\nvar i = 9\n", "- [low] Name i. last.go:3")
	p, diag = w.codeReview(out, "last.go")
	waitJSDiag(t, p, `!!document.querySelector(`+jsQuote(paceFastCard)+`)`, "the offer to ask less", diag)
	phoneWidth(t, p, diag)
	text := evalStr(t, p, `document.querySelector(`+jsQuote(paceFastCard)+`).innerText`)
	for _, want := range []string{"You accepted 8 recommendations in a row", "Yes, ask me only what matters", "No, keep asking me these"} {
		if !strings.Contains(text, want) {
			t.Errorf("the offer has no %q:\n%s%s", want, text, diag())
		}
	}
	if wide := evalInt(t, p, `Math.max(...[...document.querySelectorAll('.question-card, .question-card *')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("a card reaches %dpx on a 390px screen%s", wide, diag())
	}
	captureShot(t, p.ctx, "exec-pace-offer")
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
	opt := func(n int) string {
		return fmt.Sprintf(paceFastCard+` .question-option-form:nth-of-type(%d) button[name='pickQuestionOption']`, n)
	}
	tapUntil(t, p, opt(1), `document.querySelector(`+jsQuote(paceFastCard)+`).innerText.includes('For this repository, or this run only?')`, "Yes, ask me only what matters", diag)
	submit := paceFastCard + ` button[name='sendQuestionAnswers']:not([disabled])`
	tapUntil(t, p, opt(1), `!!document.querySelector(`+jsQuote(submit)+`)`, "Save for this repository", diag)
	tapUntil(t, p, submit, `!!document.querySelector(`+jsQuote(paceFastCard+".is-sent")+`)`, "submit the offer's answers", diag)
	fineAll(t, p, 1, diag)
	out = w.pushRound(p, diag)
	if !strings.Contains(out, "PACE   You chose to be asked only what matters. Kept for this repository.") {
		t.Fatalf("the answer was not taken:\n%s", out)
	}
	if got := e.listed(); got.Ask != execrun.AskHigh {
		t.Errorf("the run asks %q", got.Ask)
	}
	if kept := w.kept(); kept["ask"] != execrun.AskHigh {
		b, _ := json.Marshal(kept)
		t.Errorf("kept for the repository: %s", b)
	}
	// From here a low decision is listed, not asked, and the round goes on.
	if out = w.round("after.go", "package login\n\nvar j = 10\n", "- [low] Name j. after.go:3"); !strings.Contains(out, "DO     watch") {
		t.Fatalf("a low decision still stops the run:\n%s", out)
	}
}

// TestE2E_SlowRunAsksHighKinds: at its fourth stop a run asks which kinds of
// decision should stop it, with how each went so far. The reviewer leaves the
// public API out. The next API decision is listed, not asked, and a skipped
// test still stops the run.
func TestE2E_SlowRunAsksHighKinds(t *testing.T) {
	w := startPaceRun(t)
	e, r := w.e, w.r
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 1\n")
	w.decide("- [high api] Login returns an error value; not a panic. login.go:3")
	p, diag := w.codeReview(e.exec("next", e.id), "login.go") // stop 2
	fineAll(t, p, 1, diag)
	w.firstPush(p, diag)

	out := w.round("logout.go", "package login\n\nvar out = 1\n", "- [high api] Logout returns an error value; not a panic. logout.go:3")
	p, diag = w.codeReview(out, "logout.go") // stop 3
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(paceSlowCard)+`).length`); n != 0 {
		t.Fatalf("asked about kinds at the third stop%s", diag())
	}
	fineAll(t, p, 1, diag)
	w.pushRound(p, diag)

	out = w.round("reset.go", "package login\n\nvar reset = 1\n", "- [high api] Reset returns an error value; not a panic. reset.go:3")
	p, diag = w.codeReview(out, "reset.go") // stop 4
	waitJSDiag(t, p, `!!document.querySelector(`+jsQuote(paceSlowCard)+`)`, "the question about kinds", diag)
	phoneWidth(t, p, diag)
	text := evalStr(t, p, `document.querySelector(`+jsQuote(paceSlowCard)+`).innerText`)
	for _, want := range []string{"This run is slowing down: 4 stops so far.", "What should stop a run for you?", "A change to what a user can do", "Stored data and its format", "Public API", "Asked twice in this run. You took the answer as it was twice.", "Architecture", "Always asked, whatever you tick: a skipped test"} {
		if !strings.Contains(text, want) {
			t.Errorf("the question has no %q:\n%s%s", want, text, diag())
		}
	}
	if wide := evalInt(t, p, `Math.max(...[...document.querySelectorAll('.question-card, .question-card *')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("a card reaches %dpx on a 390px screen%s", wide, diag())
	}
	captureShot(t, p.ctx, "exec-pace-slow")
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}
	// Everything but the public API, for the repository.
	opt := func(n int) string {
		return fmt.Sprintf(paceSlowCard+` .question-option-form:nth-of-type(%d) button[name='pickQuestionOption']`, n)
	}
	picked := func(n int) string {
		return fmt.Sprintf(`document.querySelectorAll(%s).length >= %d`, jsQuote(paceSlowCard+" .question-option.is-picked"), n)
	}
	tapUntil(t, p, opt(1), picked(1), "A change to what a user can do", diag)
	tapUntil(t, p, opt(2), picked(2), "Stored data and its format", diag)
	tapUntil(t, p, opt(4), picked(3), "Architecture", diag)
	tapUntil(t, p, paceSlowCard+` .question-steps form:nth-of-type(2) button[name='questionStepTo']`,
		`document.querySelector(`+jsQuote(paceSlowCard)+`).innerText.includes('For this repository, or this run only?')`, "the second question", diag)
	submit := paceSlowCard + ` button[name='sendQuestionAnswers']:not([disabled])`
	tapUntil(t, p, opt(1), `!!document.querySelector(`+jsQuote(submit)+`)`, "Save for this repository", diag)
	tapUntil(t, p, submit, `!!document.querySelector(`+jsQuote(paceSlowCard+".is-sent")+`)`, "submit the kinds", diag)
	fineAll(t, p, 1, diag)
	out = w.pushRound(p, diag)
	if !strings.Contains(out, "PACE   You chose what stops a run: a change to what a user can do, stored data and its format, architecture.") {
		t.Fatalf("the kinds were not taken:\n%s", out)
	}
	if kinds, _ := w.kept()["kinds"].([]any); len(kinds) != 3 {
		b, _ := json.Marshal(w.kept())
		t.Errorf("kept for the repository: %s", b)
	}

	// An API decision alone no longer stops the run.
	if out = w.round("token.go", "package login\n\nvar token = 1\n", "- [high api] Token returns an error value; not a panic. token.go:3"); !strings.Contains(out, "DO     watch") {
		t.Fatalf("an API decision still stops the run:\n%s", out)
	}
	// A skipped test does, and the API decision beside it is listed.
	mustWrite(t, r.Worktree, "login_test.go", "package login\n\nimport \"testing\"\n\nfunc TestLogin(t *testing.T) {\n\tt.Skip(\"later\")\n}\n")
	out = w.round("renew.go", "package login\n\nvar renew = 1\n", "- [high api] Renew returns an error value; not a panic. renew.go:3")
	p, diag = w.codeReview(out, "login_test.go")
	waitJSDiag(t, p, `!!document.querySelector(`+jsQuote(highCard)+`) && !!document.querySelector(`+jsQuote(digestCard)+`)`, "the skipped test's card and the list", diag)
	if own := evalStr(t, p, `[...document.querySelectorAll(`+jsQuote(highCard)+`)].map(c => c.innerText).join("\n")`); !strings.Contains(strings.ToLower(own), "skip") || strings.Contains(own, "Renew returns") {
		t.Errorf("the cards of their own:\n%s%s", own, diag())
	}
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(paceSlowCard)+`).length`); n != 0 {
		t.Errorf("asked about kinds a second time%s", diag())
	}
	openDigest(t, p, digestCard, diag)
	waitJSDiag(t, p, `[...document.querySelectorAll(`+jsQuote(digestCard+" .digest-entry")+`)].some(e => e.innerText.includes('Renew returns'))`, "the API decision in the list", diag)
}

// TestE2E_RunPageAskMe: the run's page says what stops the run and takes the
// reviewer's choice with one tap, on a phone. The run takes it up at its next
// step, and from then on asks as chosen.
func TestE2E_RunPageAskMe(t *testing.T) {
	w := startPaceRun(t)
	e, r := w.e, w.r
	p, diag := w.page, w.diag
	origin := p.url[:strings.Index(p.url, "/?")]
	on := func(level string) string {
		return `!!document.querySelector('.rp-pace button[name="level"][value="` + level + `"].is-on')`
	}
	if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(390, 844), chromedp.Navigate(origin+"/_run/")); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, on("high"), "the Ask me card, on only what matters", diag)
	// Closed until it is opened, with the setting on its one line.
	const card, summary = `document.querySelector('.rp-pace')`, `.rp-pace > summary`
	if evalInt(t, p, `+`+card+`.open`) != 0 || !strings.Contains(evalStr(t, p, `document.querySelector('`+summary+`').innerText`), "Only what matters") {
		t.Errorf("the card is not closed on one line with its setting%s", diag())
	}
	captureShot(t, p.ctx, "exec-run-page-ask-me-closed")
	tapUntil(t, p, summary, card+`.open`, "open the Ask me card", diag)
	// The page updates by itself: the line says the new setting, and the card
	// stays as the reviewer left it, open and then closed.
	st := execrun.Store{Root: e.runs}
	for _, c := range []struct {
		level, label string
		open         int
	}{{execrun.AskAll, "Everything", 1}, {execrun.AskHigh, "Only what matters", 0}} {
		if c.open == 0 {
			tapUntil(t, p, summary, `!`+card+`.open`, "close the Ask me card", diag)
		}
		if err := st.SetPace(e.id, execrun.PaceChoice{Level: c.level}); err != nil {
			t.Fatal(err)
		}
		waitJSDiag(t, p, on(c.level)+` && document.querySelector('`+summary+`').innerText.includes('`+c.label+`')`, "the update to "+c.label, diag)
		if evalInt(t, p, `+`+card+`.open`) != c.open {
			t.Errorf("an update changed whether the card is open (want %d)%s", c.open, diag())
		}
	}
	tapUntil(t, p, summary, card+`.open`, "open the Ask me card again", diag)
	text := evalStr(t, p, `document.querySelector('.rp-pace').innerText`)
	for _, want := range []string{"Ask me", "Only what matters", "Design choices too", "Everything"} {
		if !strings.Contains(text, want) {
			t.Errorf("the card has no %q:\n%s%s", want, text, diag())
		}
	}
	if wide := evalInt(t, p, `Math.max(document.documentElement.scrollWidth, ...[...document.querySelectorAll('.rp-pace, .rp-pace *')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("the card reaches %dpx on a 390px screen%s", wide, diag())
	}
	captureShot(t, p.ctx, "exec-run-page-ask-me")
	tapUntil(t, p, `.rp-pace button[name="level"][value="medium"]`, on("medium"), "Design choices too", diag)
	if c, ok := (execrun.Store{Root: e.runs}).PendingPace(e.id); !ok || c.Level != execrun.AskMedium {
		t.Fatalf("the choice waiting for the run: %+v %v", c, ok)
	}
	// Save for this repository shows that it took: the button gives way to a
	// note, and it stays after a reload.
	const saveBtn = `.rp-pace .question-actions button`
	tapIn(t, p, saveBtn, "Save for this repository", diag)
	// The tap posts a form and the page navigates, so a poll can be cut off:
	// read again until the note shows.
	saved := false
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end) && !saved; time.Sleep(200 * time.Millisecond) {
		_ = chromedp.Run(p.ctx, chromedp.Evaluate(`!document.querySelector('`+saveBtn+`') && document.querySelector('.rp-pace').innerText.includes('Will be saved for this repository')`, &saved))
	}
	if !saved {
		t.Fatalf("the page does not say the choice is saved%s", diag())
	}
	if err := chromedp.Run(p.ctx, chromedp.Navigate(origin+"/_run/")); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, `document.querySelector('.rp-pace').textContent.includes('Will be saved for this repository') && !document.querySelector('`+saveBtn+`')`, "the saved note after a reload", diag)
	if c, ok := (execrun.Store{Root: e.runs}).PendingPace(e.id); !ok || !c.Keep {
		t.Fatalf("the save was not recorded: %+v %v", c, ok)
	}
	// The run takes it up: a design choice is a card of its own.
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 1\n")
	w.decide("- [medium] One retry; not three. login.go:3")
	out := e.exec("next", e.id)
	if !strings.Contains(out, "PACE   You set what stops the run: design choices too. Kept for this repository.") {
		t.Fatalf("the run did not take the choice:\n%s", out)
	}
	p, diag = w.codeReview(out, "login.go")
	waitJSDiag(t, p, `document.querySelectorAll(`+jsQuote(highCard)+`).length === 1`, "the design choice as a card of its own", diag)
}

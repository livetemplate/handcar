//go:build browser

package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/livetemplate/handcar/internal/review"
)

// Three questions on one file: a low one with a recommendation, a high one
// with none, and a medium one with a recommendation.
const answerSets = `[
 {"id":"a-low","file":"edited.go","from_line":1,"to_line":1,"level":"low",
  "steps":[{"id":"s","header":"Naming","prompt":"ANS-LOW Keep the package name?","options":[{"label":"Keep it"},{"label":"Rename it"}],"recommended":0}]},
 {"id":"a-high","file":"edited.go","from_line":3,"to_line":3,"level":"high",
  "steps":[{"id":"s","header":"Stored data","prompt":"ANS-HIGH Is one saved copy per session right?","options":[{"label":"One per session","detail":"Built."},{"label":"One per tab","detail":"About an hour to redo."}]}]},
 {"id":"a-mid","file":"edited.go","from_line":5,"to_line":5,
  "steps":[{"id":"s","header":"Retries","prompt":"ANS-MID Retry once?","options":[{"label":"Once"},{"label":"Three times"}],"recommended":0}]}
]`

// answered is how many of the agent's questions carry answers.
func answered(qs []review.StreamQuestion) int {
	n := 0
	for _, q := range qs {
		if len(q.Answers) > 0 {
			n++
		}
	}
	return n
}

// TestE2E_AnswerView: on a phone the answer view shows the high question
// first with its lines. One tap accepts and shows the next, "Accept the
// remaining" settles the rest, and the summary lists every answer. Nothing
// reaches the agent before Send.
func TestE2E_AnswerView(t *testing.T) {
	p := bootChromeAgainstPrereview(t, 390, 844, "--agent")
	p.waitReady()
	diag := captureDiag(t, p)
	p.clickFile("edited.go")
	runAgentVerb(t, p, "ask", answerSets)
	phoneWidth(t, p, diag)
	open := `.ann-nav button[name='toggleAnswers']`
	waitJSDiag(t, p, `(() => { const b = document.querySelector(`+jsQuote(open)+`); return !!b && b.innerText.trim() === 'Answer 3'; })()`, "the Answer button with its count", diag)
	if wide := evalInt(t, p, `Math.max(...[...document.querySelectorAll('.ann-nav, .ann-nav *')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("the open-items bar reaches %dpx on a 390px screen%s", wide, diag())
	}
	tapIn(t, p, open, "open the answer view", diag)
	view := `.answer-view`
	shows := func(what string, wants ...string) string {
		t.Helper()
		var parts []string
		for _, w := range wants {
			parts = append(parts, `t.includes(`+jsQuote(w)+`)`)
		}
		waitJSDiag(t, p, `(() => { const v = document.querySelector(`+jsQuote(view)+`); if (!v) return false; const t = v.innerText; return `+strings.Join(parts, " && ")+`; })()`, what, diag)
		return evalStr(t, p, `document.querySelector(`+jsQuote(view)+`).innerText`)
	}
	// High first, with its lines, and no Accept: it recommends nothing.
	text := shows("the high question first", "Question 1 of 3", "ANS-HIGH", "1 needs a decision · 2 have a recommendation", "HIGH", "Stored data")
	if strings.Contains(text, "ANS-LOW") || strings.Contains(text, "ANS-MID") {
		t.Errorf("more than one question on screen:\n%s%s", text, diag())
	}
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(view+" .av-line.is-on")+`).length`); n != 1 {
		t.Errorf("%d of the question's own lines are marked, want 1%s", n, diag())
	}
	if n := evalInt(t, p, `document.querySelectorAll(`+jsQuote(view+" button[name='answerAccept']")+`).length`); n != 0 {
		t.Errorf("Accept on a question that recommends nothing%s", diag())
	}
	if wide := evalInt(t, p, `Math.max(document.documentElement.scrollWidth, ...[...document.querySelectorAll('.answer-view, .answer-view *:not(.av-text)')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("the answer view reaches %dpx on a 390px screen%s", wide, diag())
	}
	if n := evalInt(t, p, `[...document.querySelectorAll(`+jsQuote(view+" .question-option, "+view+" .av-rest")+`)].filter(b => b.getBoundingClientRect().height < 44).length`); n != 0 {
		t.Errorf("%d controls are under 44px tall%s", n, diag())
	}
	captureShot(t, p.ctx, "answer-view-question")
	tapIn(t, p, view+` .question-option-form:nth-of-type(2) button[name='answerPick']`, "pick One per tab", diag)
	// One tap accepts the next and shows the one after.
	shows("the medium question next", "Question 2 of 3", "ANS-MID", "Recommended")
	tapIn(t, p, view+` button[name='answerAccept']`, "Accept", diag)
	text = shows("the low question last", "Question 3 of 3", "ANS-LOW")
	if strings.Contains(text, "Accept the remaining") {
		t.Errorf("offers to accept the remaining with none left:\n%s%s", text, diag())
	}
	// Back to the summary and change the medium one, to use the other button.
	tapIn(t, p, view+` button[name='answerSummaryOpen']`, "Your answers", diag)
	shows("the summary so far", "Your answers", "One per tab", "Once", "No answer yet", "2 to send")
	tapIn(t, p, view+` .av-row[data-key='av-row-a-low'] button[name='answerGo']`, "answer the low one", diag)
	shows("the low question again", "ANS-LOW")
	tapIn(t, p, view+` button[name='answerAccept']`, "Accept the low one", diag)
	text = shows("the summary", "Your answers", "3 to send", "One per tab", "Once", "Keep it", "Nothing has reached the agent yet")
	if strings.Index(text, "ANS-HIGH") > strings.Index(text, "ANS-MID") || strings.Index(text, "ANS-MID") > strings.Index(text, "ANS-LOW") {
		t.Errorf("the summary is not high first:\n%s%s", text, diag())
	}
	captureShot(t, p.ctx, "answer-view-summary")
	// Nothing has reached the agent.
	if n := answered(lastQuestions(t, p)); n != 0 {
		t.Fatalf("%d answers reached the agent before Send%s", n, diag())
	}
	tapIn(t, p, view+` button[name='answerSend']`, "Send", diag)
	waitQuestions(t, p, "the three answers, sent together", func(qs []review.StreamQuestion) bool { return answered(qs) == 3 }, diag)
	waitJSDiag(t, p, `!document.querySelector(`+jsQuote(view)+`) && document.querySelectorAll('.question-card.is-sent').length === 3`, "the page again, with the cards answered", diag)
}

// TestE2E_AnswerViewAcceptRest: "Accept the remaining recommendations" takes
// each recommended answer and leaves a question that recommends nothing open.
func TestE2E_AnswerViewAcceptRest(t *testing.T) {
	p := bootChromeAgainstPrereview(t, 390, 844, "--agent")
	p.waitReady()
	diag := captureDiag(t, p)
	p.clickFile("edited.go")
	runAgentVerb(t, p, "ask", answerSets)
	tapIn(t, p, `.ann-nav button[name='toggleAnswers']`, "open the answer view", diag)
	rest := `.answer-view button[name='answerAcceptRest']`
	waitJSDiag(t, p, `(() => { const b = document.querySelector(`+jsQuote(rest)+`); return !!b && b.innerText.trim() === 'Accept the remaining 2 recommendations'; })()`, "Accept the remaining 2", diag)
	tapIn(t, p, rest, "accept the remaining", diag)
	waitJSDiag(t, p, `(() => { const v = document.querySelector('.answer-view'); return !!v && v.innerText.includes('2 to send') && v.innerText.includes('1 still needs a decision') && v.innerText.includes('No answer yet'); })()`, "the summary with one left", diag)
	if n := answered(lastQuestions(t, p)); n != 0 {
		t.Fatalf("%d answers reached the agent before Send%s", n, diag())
	}
	tapIn(t, p, `.answer-view button[name='answerSend']`, "Send", diag)
	waitQuestions(t, p, "two answers sent", func(qs []review.StreamQuestion) bool { return answered(qs) == 2 }, diag)
	// The one with no answer is still open on the page.
	waitJSDiag(t, p, `(() => { const b = document.querySelector(".ann-nav button[name='toggleAnswers']"); return !!b && b.innerText.trim() === 'Answer 1'; })()`, "one question left to answer", diag)
}

// TestE2E_AutoAdvancePause: on the page an answer scrolls to the next open
// question. Esc pauses that, and the control on the open-items bar shows it
// and turns it back on.
func TestE2E_AutoAdvancePause(t *testing.T) {
	p := bootChromeAgainstPrereview(t, 1200, 500, "--agent")
	p.waitReady()
	diag := captureDiag(t, p)
	// A long file, with questions far apart: the next one is off screen.
	var body strings.Builder
	body.WriteString("package edited\n\n")
	for i := 3; i <= 130; i++ {
		fmt.Fprintf(&body, "var v%d = %d\n", i, i)
	}
	mustWrite(t, p.repo, "edited.go", body.String())
	if err := chromedp.Run(p.ctx, chromedp.Reload()); err != nil {
		t.Fatal(err)
	}
	p.waitReady()
	p.clickFile("edited.go")
	var sets []string
	for i, line := range []int{1, 40, 80, 120} {
		sets = append(sets, fmt.Sprintf(`{"id":"s%d","file":"edited.go","from_line":%d,"to_line":%d,"steps":[{"id":"s","prompt":"ADV-%d Fine?","options":[{"label":"Yes"},{"label":"No"}],"recommended":0}]}`, i+1, line, line, i+1))
	}
	runAgentVerb(t, p, "ask", "["+strings.Join(sets, ",")+"]")
	card := func(n int) string { return fmt.Sprintf(`.question-card[data-key='question-s%d']`, n) }
	inView := func(n int) string {
		return `(() => { const c = document.querySelector(` + jsQuote(card(n)) + `); if (!c) return false; const r = c.getBoundingClientRect(); return r.top >= 0 && r.top < window.innerHeight; })()`
	}
	auto := `.ann-nav button[name='toggleAutoAdvance']`
	waitJSDiag(t, p, `(() => { const b = document.querySelector(`+jsQuote(auto)+`); return !!b && b.getAttribute('aria-pressed') === 'true' && b.innerText.includes('Auto-scroll on'); })()`, "the control, on", diag)
	waitJSDiag(t, p, `!!document.querySelector(`+jsQuote(card(4))+`)`, "the four cards", diag)
	if evalInt(t, p, `(`+inView(2)+`) ? 1 : 0`) == 1 {
		t.Fatalf("the second question is already on screen: the file is too short for this test%s", diag())
	}
	tapIn(t, p, card(1)+` button[name='pickQuestionOption']`, "answer the first", diag)
	waitJSDiag(t, p, inView(2), "the page scrolled to the second question", diag)
	// Esc pauses it.
	if err := chromedp.Run(p.ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
		t.Fatal(err)
	}
	waitJSDiag(t, p, `(() => { const b = document.querySelector(`+jsQuote(auto)+`); return !!b && b.getAttribute('aria-pressed') === 'false' && b.innerText.includes('Auto-scroll off'); })()`, "the control, off after Esc", diag)
	tapIn(t, p, card(2)+` button[name='pickQuestionOption']`, "answer the second", diag)
	waitJSDiag(t, p, `document.querySelector(`+jsQuote(card(2))+`).classList.contains('is-sent')`, "the second answer", diag)
	if err := chromedp.Run(p.ctx, chromedp.Sleep(600*1e6)); err != nil {
		t.Fatal(err)
	}
	if evalInt(t, p, `(`+inView(3)+`) ? 1 : 0`) == 1 {
		t.Fatalf("the page scrolled to the third question while paused%s", diag())
	}
	// The control turns it back on.
	tapIn(t, p, auto, "turn it back on", diag)
	waitJSDiag(t, p, `document.querySelector(`+jsQuote(auto)+`).getAttribute('aria-pressed') === 'true'`, "the control, on again", diag)
	tapIn(t, p, card(3)+` button[name='pickQuestionOption']`, "answer the third", diag)
	waitJSDiag(t, p, inView(4), "the page scrolled to the fourth question", diag)
}

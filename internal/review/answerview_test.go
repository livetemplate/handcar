package review

import (
	"strings"
	"testing"
)

// answerFixture is a file with three open questions: a low one with a
// recommendation on line 1, a high one with none on line 3, and a medium one
// with a recommendation on line 5.
func answerFixture(t *testing.T) (*HandcarController, HandcarState) {
	t.Helper()
	c, state := recordHarness(t, "one\ntwo\nthree\nfour\nfive\nsix\n")
	c.setEditing(&state, false)
	rec := 0
	q := func(id, level string, line int, recommended bool) QuestionSet {
		st := QuestionStep{ID: "judge", Header: "Check this", Prompt: "Is " + id + " right?", Options: []QuestionOption{{Label: "Keep it"}, {Label: "Change it"}}}
		if recommended {
			st.Recommended = &rec
		}
		return QuestionSet{ID: id, File: "doc.md", Kind: QuestionKindLine, FromLine: line, ToLine: line, Side: "new", Level: level, Steps: []QuestionStep{st}}
	}
	state.QuestionSets = []QuestionSet{q("low", LevelLow, 1, true), q("high", LevelHigh, 3, false), q("medium", "", 5, true)}
	return c, state
}

func mustAct(t *testing.T) func(HandcarState, error) HandcarState {
	return func(state HandcarState, err error) HandcarState {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
}

// sentTo is the ids of the questions whose answers the agent's snapshot holds.
func sentTo(state HandcarState) string {
	var ids []string
	for _, q := range state.streamQuestions(state.Threads()) {
		if len(q.Answers) > 0 {
			ids = append(ids, q.ID)
		}
	}
	return strings.Join(ids, " ")
}

// The answer view shows the high question first, with its lines. An answer is
// held: the agent's snapshot has none until Send, which sends them together.
func TestAnswerView_HoldsUntilSend(t *testing.T) {
	c, state := answerFixture(t)
	if state.AnswerCount() != 3 {
		t.Fatalf("%d questions to answer, want 3", state.AnswerCount())
	}
	state = mustAct(t)(c.ToggleAnswers(state, checksCtx("toggleAnswers", nil)))
	p := state.AnswerPane()
	if !state.ShowAnswers || p.Summary || p.Level != LevelHigh || p.Card.ID != "high" || p.Num != 1 || p.Total != 3 || p.Decide != 1 || p.Recommend != 2 {
		t.Fatalf("pane: %+v", p)
	}
	if p.Accept != "" || p.Rest != 2 {
		t.Errorf("a question with no recommendation offers Accept %q, and %d to accept after it", p.Accept, p.Rest)
	}
	if len(p.Lines) != 2 || p.Lines[0].Num != 2 || p.Lines[0].On || p.Lines[1].Text != "three" || !p.Lines[1].On {
		t.Errorf("lines: %+v", p.Lines)
	}
	// Accept on a question with no recommendation is refused.
	if _, err := c.AnswerAccept(state, checksCtx("answerAccept", map[string]interface{}{"set": "high", "step": "judge"})); err == nil {
		t.Error("accepted a question that recommends nothing")
	}
	state = mustAct(t)(c.AnswerPick(state, checksCtx("answerPick", map[string]interface{}{"set": "high", "step": "judge", "choice": 1})))
	if p = state.AnswerPane(); p.Card.ID != "medium" || p.Num != 2 || p.Accept != "Accept" || p.Rest != 1 || p.Held != 1 || p.Percent != 33 {
		t.Fatalf("after the first answer: %+v", p)
	}
	if got := sentTo(state); got != "" {
		t.Fatalf("answers reached the agent before Send: %q", got)
	}
	state = mustAct(t)(c.AnswerAccept(state, checksCtx("answerAccept", map[string]interface{}{"set": "medium", "step": "judge"})))
	if p = state.AnswerPane(); p.Card.ID != "low" {
		t.Fatalf("after the second answer: %+v", p)
	}
	// The rest in one tap, and the summary.
	state = mustAct(t)(c.AnswerAcceptRest(state, checksCtx("answerAcceptRest", nil)))
	p = state.AnswerPane()
	if !p.Summary || p.Held != 3 || len(p.Rows) != 3 || p.Rows[0].ID != "high" || p.Rows[0].Answer != "Change it" || p.Rows[2].Answer != "Keep it" {
		t.Fatalf("summary: %+v", p)
	}
	if got := sentTo(state); got != "" {
		t.Fatalf("answers reached the agent before Send: %q", got)
	}
	// Change one from the summary: it is asked again, then the summary is back.
	state = mustAct(t)(c.AnswerGo(state, checksCtx("answerGo", map[string]interface{}{"set": "high"})))
	if p = state.AnswerPane(); p.Summary || p.Card.ID != "high" {
		t.Fatalf("Change did not show the question: %+v", p)
	}
	state = mustAct(t)(c.AnswerPick(state, checksCtx("answerPick", map[string]interface{}{"set": "high", "step": "judge", "choice": 0})))
	if p = state.AnswerPane(); !p.Summary || p.Rows[0].Answer != "Keep it" {
		t.Fatalf("after the change: %+v", p)
	}
	state = mustAct(t)(c.AnswerSend(state, checksCtx("answerSend", nil)))
	if state.ShowAnswers || state.AnswerCount() != 0 {
		t.Errorf("after Send: view open %v, %d left", state.ShowAnswers, state.AnswerCount())
	}
	if got := sentTo(state); got != "low high medium" {
		t.Errorf("sent to the agent: %q", got)
	}
}

// An answer held in the view takes the time it was sent, not the time it was
// picked: a done mark the agent made in between cannot settle it.
func TestAnswerView_SendStampsTheAnswer(t *testing.T) {
	c, state := answerFixture(t)
	state = mustAct(t)(c.ToggleAnswers(state, checksCtx("toggleAnswers", nil)))
	state = mustAct(t)(c.AnswerPick(state, checksCtx("answerPick", map[string]interface{}{"set": "high", "step": "judge", "choice": 1})))
	held := state.QuestionAnswers[questionAnswerKey("high", "judge")].At
	state = mustAct(t)(c.AnswerSummaryOpen(state, checksCtx("answerSummaryOpen", nil)))
	state = mustAct(t)(c.AnswerSend(state, checksCtx("answerSend", nil)))
	a := state.QuestionAnswers[questionAnswerKey("high", "judge")]
	if !a.Sent || a.At <= held {
		t.Fatalf("the sent answer's time %d is not after the pick's %d", a.At, held)
	}
	// Sending what is already sent moves nothing.
	again := mustAct(t)(c.markQuestionSent(state, "high", true))
	if got := again.QuestionAnswers[questionAnswerKey("high", "judge")].At; got != a.At {
		t.Errorf("a second send moved the time: %d, was %d", got, a.At)
	}
}

// A question left for later stays open: Send sends only what has an answer,
// and an answer held when the view closes can be sent from its card.
func TestAnswerView_LaterAndHeldCard(t *testing.T) {
	c, state := answerFixture(t)
	state = mustAct(t)(c.ToggleAnswers(state, checksCtx("toggleAnswers", nil)))
	state = mustAct(t)(c.AnswerSkip(state, checksCtx("answerSkip", nil)))
	if p := state.AnswerPane(); p.Card.ID != "medium" {
		t.Fatalf("Later did not move on: %+v", p)
	}
	state = mustAct(t)(c.AnswerAccept(state, checksCtx("answerAccept", map[string]interface{}{"set": "medium", "step": "judge"})))
	// Closed with one answer held: its card on the page has Submit.
	state = mustAct(t)(c.ToggleAnswers(state, checksCtx("toggleAnswers", nil)))
	card := state.questionCard(state.QuestionSets[2], nil, nil)
	if state.ShowAnswers || card.Sent || !card.Complete || !card.OneTap() {
		t.Fatalf("the held card: sent %v complete %v", card.Sent, card.Complete)
	}
	state = mustAct(t)(c.ToggleAnswers(state, checksCtx("toggleAnswers", nil)))
	state = mustAct(t)(c.AnswerSummaryOpen(state, checksCtx("answerSummaryOpen", nil)))
	state = mustAct(t)(c.AnswerSend(state, checksCtx("answerSend", nil)))
	if got := sentTo(state); got != "medium" || state.AnswerCount() != 2 {
		t.Errorf("sent %q, %d left", got, state.AnswerCount())
	}
}

// Accept moves on from a question with any number of answers, also when it takes the
// recommended one: only a tick stays (#446).
func TestAnswer_AcceptLeavesAnyOf(t *testing.T) {
	c, state := answerFixture(t)
	rec := 1
	opts := []QuestionOption{{Label: "A"}, {Label: "B"}}
	state.QuestionSets = []QuestionSet{{ID: "q", File: state.SelectedFile, Steps: []QuestionStep{
		{ID: "any", Prompt: "p", Multi: true, Options: opts, Recommended: &rec}, {ID: "one", Prompt: "p", Options: opts}}}}
	at := func() int { return state.questionStepAt(state.QuestionSets[0]) }
	state = mustAct(t)(c.PickQuestionOption(state, checksCtx("pickQuestionOption", map[string]interface{}{"set": "q", "step": "any", "choice": 0})))
	card := state.questionCard(state.QuestionSets[0], nil, nil)
	if at() != 0 || !card.HasNext || card.Next != 1 {
		t.Fatalf("after a tick: question %d, next %v %d", at(), card.HasNext, card.Next)
	}
	state.QuestionAnswers, state.QuestionView = nil, nil
	if state = mustAct(t)(c.AnswerAccept(state, checksCtx("answerAccept", map[string]interface{}{"set": "q", "step": "any"}))); at() != 1 {
		t.Errorf("Accept stays on question %d", at())
	}
}

// On the page, an answer scrolls to the next open question of the file. Esc
// pauses that, and the bar's control turns it back on.
func TestAnswer_AutoAdvance(t *testing.T) {
	c, state := answerFixture(t)
	pick := func(id string) {
		t.Helper()
		state.ScrollToItemKey = ""
		state = mustAct(t)(c.PickQuestionOption(state, checksCtx("pickQuestionOption", map[string]interface{}{"set": id, "step": "judge", "choice": 0})))
	}
	pick("low")
	if state.ScrollToItemKey != "qs:high" || !state.AutoAdvanced {
		t.Fatalf("after an answer on line 1: scroll %q", state.ScrollToItemKey)
	}
	state = mustAct(t)(c.EscapeKey(state, checksCtx("escapeKey", nil)))
	if !state.AutoAdvanceOff {
		t.Fatal("Esc did not pause the scroll")
	}
	pick("high")
	if state.ScrollToItemKey != "" {
		t.Fatalf("scrolled to %q while paused", state.ScrollToItemKey)
	}
	// A Cancel button posts clearSelection: it pauses nothing.
	state.AutoAdvanced = true
	state = mustAct(t)(c.ClearSelection(state, checksCtx("clearSelection", nil)))
	state.AutoAdvanceOff, state.AutoAdvanced = false, true
	if state = mustAct(t)(c.ClearSelection(state, checksCtx("clearSelection", nil))); state.AutoAdvanceOff {
		t.Fatal("a Cancel paused the scroll")
	}
	state.AutoAdvanceOff = true
	state = mustAct(t)(c.ToggleAutoAdvance(state, checksCtx("toggleAutoAdvance", nil)))
	if state.AutoAdvanceOff {
		t.Fatal("the control did not turn it back on")
	}
	pick("medium")
	if state.ScrollToItemKey != "" {
		t.Errorf("scrolled to %q with no question left", state.ScrollToItemKey)
	}
}

package review

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/livetemplate/livetemplate"
)

// The answer view walks the review's open questions one at a time: high
// first, the recommended option marked, one tap to accept. An answer given
// here is held, not sent: the summary shows every answer, and Send sends
// them together. Until then the agent's snapshot carries none of them.

// AnswerPane is what the answer view shows.
type AnswerPane struct {
	// Num of Total is the question on screen; Percent is how far the walk is.
	Num, Total, Percent int
	// Decide and Recommend count the unanswered questions with no
	// recommendation, and with one.
	Decide, Recommend int
	// Card is the question on screen, Level its level, and Lines the lines it
	// is on. They are empty on the summary.
	Card  QuestionCard
	Level string
	Lines []AnswerLine
	// Accept names what the Accept button takes: the recommended answer, or
	// the picked ones of a pick-any question. "" shows no button.
	Accept string
	// Rest is how many other unanswered questions have a recommendation.
	Rest int
	// Summary: the list of answers shows, with Send. Rows is that list, and
	// Held how many of them Send would send.
	Summary bool
	Rows    []AnswerRow
	Held    int
}

// AnswerLine is one line a question is about.
type AnswerLine struct {
	Num  int
	Text string
	On   bool // one of the question's own lines, not the line before them
}

// AnswerRow is one question on the summary.
type AnswerRow struct {
	ID, Level, Prompt, Answer, Where string
	Complete                         bool
}

// answerSets is the questions the answer view walks: each one shown to the
// reviewer and not yet sent, high first.
func (s HandcarState) answerSets() []QuestionSet {
	var out []QuestionSet
	for _, q := range s.shownQuestionSets() {
		if s.questionAwaitingAnswer(q) {
			out = append(out, q)
		}
	}
	slices.SortStableFunc(out, func(a, b QuestionSet) int { return cmp.Compare(LevelRank(b.Level), LevelRank(a.Level)) })
	return out
}

// answered reports whether every question of q has an answer, sent or held.
func (s HandcarState) answered(q QuestionSet) bool {
	return nextUnanswered(q, s.QuestionAnswers, -1) < 0
}

// nextUnansweredSet is the first set after sets[from] with a question left to
// answer, wrapping round; sets[from] itself is the last one tried when self is
// set. -1 when there is none.
func (s HandcarState) nextUnansweredSet(sets []QuestionSet, from int, self bool) int {
	n := len(sets)
	if !self {
		n--
	}
	for k := 1; k <= n; k++ {
		if i := (from + k) % len(sets); !s.answered(sets[i]) {
			return i
		}
	}
	return -1
}

// recommended reports whether every unanswered question of q has a
// recommended answer.
func (s HandcarState) recommended(q QuestionSet) bool {
	for _, st := range q.Steps {
		if st.Recommended == nil && !s.QuestionAnswers[questionAnswerKey(q.ID, st.ID)].answered() {
			return false
		}
	}
	return true
}

// AnswerCount is how many questions wait for an answer or to be sent.
func (s HandcarState) AnswerCount() int {
	n := 0
	for _, q := range s.shownQuestionSets() {
		if s.questionAwaitingAnswer(q) {
			n++
		}
	}
	return n
}

// answerCurrent is the question on screen: the one the reviewer went to, else
// the first with no answer. ok is false when every question has one.
func (s HandcarState) answerCurrent(sets []QuestionSet) (int, bool) {
	if s.AnswerAt != "" {
		if i := slices.IndexFunc(sets, func(q QuestionSet) bool { return q.ID == s.AnswerAt }); i >= 0 {
			return i, true
		}
	}
	i := slices.IndexFunc(sets, func(q QuestionSet) bool { return !s.answered(q) })
	return i, i >= 0
}

// AnswerPane builds the view. It is empty while the view is closed.
func (s HandcarState) AnswerPane() AnswerPane {
	if !s.ShowAnswers {
		return AnswerPane{}
	}
	sets := s.answerSets()
	p := AnswerPane{Total: len(sets)}
	for _, q := range sets {
		row := AnswerRow{ID: q.ID, Level: cmp.Or(q.Level, LevelMedium), Prompt: q.Steps[0].Prompt, Where: q.File, Complete: s.answered(q)}
		if q.FromLine > 0 {
			row.Where = fmt.Sprintf("%s:%d", q.File, q.FromLine)
		}
		var answers []string
		for _, st := range q.Steps {
			if a := s.QuestionAnswers[questionAnswerKey(q.ID, st.ID)]; a.answered() {
				answers = append(answers, answerText(st, a))
			}
		}
		row.Answer = strings.Join(answers, " · ")
		p.Rows = append(p.Rows, row)
		switch {
		case row.Complete:
			p.Held++
		case s.recommended(q):
			p.Recommend++
		default:
			p.Decide++
		}
	}
	if p.Total > 0 {
		p.Percent = p.Held * 100 / p.Total
	}
	at, ok := s.answerCurrent(sets)
	if p.Summary = s.AnswerSummary || !ok; p.Summary {
		return p
	}
	q := sets[at]
	p.Num, p.Level = at+1, cmp.Or(q.Level, LevelMedium)
	p.Card = s.questionCard(q, nil, nil)
	p.Lines = s.answerLines(q)
	step := p.Card.Step
	switch a := s.QuestionAnswers[questionAnswerKey(q.ID, step.ID)]; {
	case step.Multi && a.answered():
		p.Accept = "Next"
	case step.Recommended != nil && !a.answered():
		p.Accept = "Accept"
	}
	p.Rest = p.Recommend
	if !s.answered(q) && s.recommended(q) {
		p.Rest-- // the one on screen
	}
	return p
}

// answerLines is the lines q is on, with the line before them, from the open
// file's diff. A question about a whole file, or one whose file is not the
// open one, has none.
func (s HandcarState) answerLines(q QuestionSet) []AnswerLine {
	if s.CurrentDiff == nil || q.File != s.SelectedFile || q.FromLine <= 0 {
		return nil
	}
	to := max(q.ToLine, q.FromLine)
	var out []AnswerLine
	for _, l := range s.CurrentDiff.Lines {
		n := l.NewNum
		if q.Side == "old" {
			n = l.OldNum
		}
		if n >= q.FromLine-1 && n <= to && n > 0 {
			out = append(out, AnswerLine{Num: n, Text: l.Content, On: n >= q.FromLine})
		}
	}
	return out
}

// answerShow opens the file of the question on screen, so its lines show, and
// keeps the view open.
func (c *HandcarController) answerShow(state HandcarState, sets []QuestionSet) (HandcarState, error) {
	if at, ok := state.answerCurrent(sets); ok && !state.AnswerSummary && sets[at].File != "" && sets[at].File != state.SelectedFile {
		next, err := c.selectFileForJump(state, sets[at].File)
		if err != nil {
			return state, err
		}
		state = next
	}
	closeFullViews(&state)
	state.ShowAnswers = true
	return state, nil
}

// ToggleAnswers opens the answer view on the first question with no answer,
// or closes it. Held answers stay held.
func (c *HandcarController) ToggleAnswers(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	open := !state.ShowAnswers
	closeAnswers(&state)
	if !open {
		return state, nil
	}
	return c.answerShow(state, state.answerSets())
}

// closeAnswers closes the answer view. Held answers stay held.
func closeAnswers(state *HandcarState) {
	state.ShowAnswers, state.AnswerSummary, state.AnswerAt = false, false, ""
}

// answerGoTo puts the set at index i of the walk on screen, or the summary
// when i is -1.
func (c *HandcarController) answerGoTo(state HandcarState, sets []QuestionSet, i int) (HandcarState, error) {
	state.AnswerAt, state.AnswerSummary = "", i < 0
	if i >= 0 {
		state.AnswerAt = sets[i].ID
	}
	return c.answerShow(state, sets)
}

// answerNext moves the view past set id once it has its answers: to the next
// question with none, or to the summary.
func (c *HandcarController) answerNext(state HandcarState, id string) (HandcarState, error) {
	sets := state.answerSets()
	i := slices.IndexFunc(sets, func(q QuestionSet) bool { return q.ID == id })
	if i >= 0 && !state.answered(sets[i]) {
		return c.answerGoTo(state, sets, i) // more of this set to answer
	}
	return c.answerGoTo(state, sets, state.nextUnansweredSet(sets, max(i, 0), true))
}

// AnswerPick holds a tap on an option in the answer view. On a pick-one
// question the view moves on; on a pick-any question it toggles the option.
func (c *HandcarController) AnswerPick(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, step, err := c.pickOption(&state, ctx, true)
	if err != nil {
		return state, err
	}
	if set.Steps[step].Multi {
		state.AnswerAt = set.ID
		return state, nil
	}
	return c.answerNext(state, set.ID)
}

// AnswerAccept takes the recommended answer of the question on screen, or,
// on a pick-any question that has picks, moves on with them.
func (c *HandcarController) AnswerAccept(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, step, err := questionTarget(&state, ctx.GetString("set"), ctx.GetString("step"))
	if err != nil {
		return state, err
	}
	st := set.Steps[step]
	if !state.QuestionAnswers[questionAnswerKey(set.ID, st.ID)].answered() {
		if st.Recommended == nil {
			return state, fmt.Errorf("this question has no recommended answer")
		}
		if err := c.saveAnswer(&state, set, step, exactly(QuestionAnswer{Picked: []int{*st.Recommended}}), true); err != nil {
			return state, err
		}
	} else if next := nextUnanswered(*set, state.QuestionAnswers, step); next >= 0 {
		state.QuestionView = withEntry(state.QuestionView, set.ID, next)
	}
	return c.answerNext(state, set.ID)
}

// AnswerOther holds a typed answer in the answer view.
func (c *HandcarController) AnswerOther(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, err := c.otherAnswer(&state, ctx, true)
	if err != nil {
		return state, err
	}
	return c.answerNext(state, set.ID)
}

// AnswerSkip leaves the question on screen for later.
func (c *HandcarController) AnswerSkip(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	sets := state.answerSets()
	at, ok := state.answerCurrent(sets)
	if !ok {
		return state, nil
	}
	return c.answerGoTo(state, sets, state.nextUnansweredSet(sets, at, false))
}

// AnswerAcceptRest takes the recommended answer of every question that has
// one and no answer yet, and shows the summary. Nothing is sent.
func (c *HandcarController) AnswerAcceptRest(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	sets := state.answerSets()
	for _, q := range sets {
		if state.answered(q) || !state.recommended(q) {
			continue
		}
		set, err := findQuestionSet(&state, q.ID)
		if err != nil {
			return state, err
		}
		for i, st := range set.Steps {
			if state.QuestionAnswers[questionAnswerKey(set.ID, st.ID)].answered() {
				continue
			}
			if err := c.saveAnswer(&state, set, i, exactly(QuestionAnswer{Picked: []int{*st.Recommended}}), true); err != nil {
				return state, err
			}
		}
	}
	return c.answerGoTo(state, sets, -1)
}

// AnswerSummaryOpen shows the summary: every answer so far, and what is left.
func (c *HandcarController) AnswerSummaryOpen(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state.AnswerSummary = true
	return state, nil
}

// AnswerGo shows one question from the summary, to answer or change it.
func (c *HandcarController) AnswerGo(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, err := findQuestionSet(&state, ctx.GetString("set"))
	if err != nil {
		return state, err
	}
	state.AnswerAt, state.AnswerSummary = set.ID, false
	state.QuestionView = withEntry(state.QuestionView, set.ID, 0)
	return c.answerShow(state, state.answerSets())
}

// AnswerSend sends every question that has all its answers, together, and
// closes the view. A question with none stays open on the page.
func (c *HandcarController) AnswerSend(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	var ids []string
	for _, q := range state.answerSets() {
		if state.answered(q) {
			ids = append(ids, q.ID)
		}
	}
	if len(ids) == 0 {
		return state, fmt.Errorf("no answer to send yet")
	}
	// One save: the answers reach the agent together, or not at all.
	state, err := c.markQuestionsSent(state, true, ids...)
	if err != nil {
		return state, err
	}
	closeAnswers(&state)
	return state, nil
}

// ToggleAutoAdvance turns the scroll to the next open question, after an
// answer, off or back on.
func (c *HandcarController) ToggleAutoAdvance(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state.AutoAdvanceOff = !state.AutoAdvanceOff
	return state, nil
}

// advance scrolls to the next open question of the open file once set id is
// sent. It stays in the file: the open-items bar's › goes to the next one.
func (c *HandcarController) advance(state *HandcarState, id string) {
	if state.AutoAdvanceOff || state.ShowAnswers {
		return
	}
	set, err := findQuestionSet(state, id)
	if err != nil || !questionSetSent(*set, state.QuestionAnswers) {
		return
	}
	var first, after *QuestionSet
	for _, q := range state.shownQuestionSets() {
		if q.File != state.SelectedFile || q.ID == id || !state.questionAwaitingAnswer(q) || state.answered(q) {
			continue
		}
		if first == nil || q.ToLine < first.ToLine {
			first = &q
		}
		if q.ToLine >= set.ToLine && (after == nil || q.ToLine < after.ToLine) {
			after = &q
		}
	}
	if next := cmp.Or(after, first); next != nil {
		state.scrollToQuestion(next.ID, next.ToLine)
		state.AutoAdvanced = true
	}
}

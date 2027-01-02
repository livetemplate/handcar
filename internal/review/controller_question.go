package review

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/livetemplate"
)

// loadQuestions loads the agent's question sets, the reviewer's answers and
// the sets the agent marked done. Grounding is separate (groundQuestions):
// Mount grounds once with the quizzes, after the file list is in.
func (c *HandcarController) loadQuestions(state *HandcarState) {
	state.QuestionsSeen = c.agentFileSeen(QuestionsPath(c.CSVPath))
	loadQuestionState(c.CSVPath, state)
	state.QuestionSets = withoutWithdrawnQuestions(state.QuestionSets, state.QuestionAnswers, withdrawnThreads(c.CSVPath))
	c.placeQuestions(state)
}

// applyQuestions loads and grounds the question sets: the watcher's and the
// emit's path, where no later grounding pass follows.
func (c *HandcarController) applyQuestions(state *HandcarState) {
	c.loadQuestions(state)
	c.groundQuestions(state, c.lazyCitable(state))
}

// groundQuestions stamps AnchorStatus on every set against the change index:
// a file set's file must be in the review; a line or text set's range must
// exist in its file.
func (c *HandcarController) groundQuestions(state *HandcarState, citableFiles func() *citable) {
	if len(state.QuestionSets) == 0 {
		return
	}
	files := citableFiles()
	if files == nil {
		return // Mount loads before the file list, and grounds again after
	}
	for i := range state.QuestionSets {
		s := &state.QuestionSets[i]
		s.AnchorStatus = groundAnchored(s.anchorLost, files.changes(s.File), s.Kind, s.Side, s.FromLine, s.ToLine)
	}
}

// applyQuestionAnswers reloads what can change without the sets moving: the
// reviewer's answers and the agent's done marks. A review with no sets reads
// neither file.
func (c *HandcarController) applyQuestionAnswers(state *HandcarState) {
	loadQuestionAnswerState(c.CSVPath, state)
}

// loadQuestionState loads the store's question sets and everything said about
// them: the one loader the live review and `handcar questions` share.
func loadQuestionState(csvPath string, state *HandcarState) {
	state.QuestionSets = LoadQuestionSets(csvPath)
	loadQuestionAnswerState(csvPath, state)
}

// loadQuestionAnswerState loads what changes while the sets stay put: the
// reviewer's answers and status marks, and the agent's done marks. A review with
// no sets reads none of them.
func loadQuestionAnswerState(csvPath string, state *HandcarState) {
	if len(state.QuestionSets) == 0 {
		state.QuestionAnswers, state.QuestionsDone, state.QuestionStatus, state.ShouldHaveAsked = nil, nil, nil, nil
		return
	}
	if slices.ContainsFunc(state.QuestionSets, func(s QuestionSet) bool { return len(s.Digest) > 0 }) {
		state.ShouldHaveAsked = loadShouldHaveAsked(csvPath)
	}
	state.QuestionAnswers = loadQuestionAnswers(QuestionAnswersPath(csvPath))
	state.QuestionsDone = DoneMarks(csvPath)
	state.QuestionStatus = loadQuestionStatus(QuestionStatusPath(csvPath))
	// A question the learner asked shows the edit it is about, and is done once
	// it is answered: no agent will mark it, and the answer is all it was for.
	if !slices.ContainsFunc(state.QuestionSets, QuestionSet.FromLearner) {
		state.EditRecords, state.editRecordsSeen = nil, ""
	} else if fp := statusFingerprint(library.EditRecordsPath(filepath.Dir(csvPath))); fp != state.editRecordsSeen || state.EditRecords == nil {
		// Only when the file changed: this runs on every agent signal, in every tab.
		state.EditRecords, state.editRecordsSeen = map[string]library.EditRecord{}, fp
		for _, r := range library.LoadEditRecords(filepath.Dir(csvPath)) {
			state.EditRecords[r.ID] = r
		}
	}
	for _, set := range state.QuestionSets {
		if set.FromLearner() && questionSetSent(set, state.QuestionAnswers) {
			if state.QuestionsDone == nil {
				state.QuestionsDone = map[string]bool{}
			}
			state.QuestionsDone[set.ID] = true
		}
	}
}

// streamQuestions is the sets the agent must act on, as it reads them: the
// snapshot's questions field and `handcar questions`.
func (s HandcarState) streamQuestions(threads map[string][]ThreadEntry) []StreamQuestion {
	return actionableQuestions(s.scopedQuestionSets(), s.QuestionAnswers, s.questionsResolved(), s.QuestionsDone, threads)
}

// emitSnapshotOf emits state's snapshot: the one argument list both the
// debounced emit and the final flush send.
func (c *HandcarController) emitSnapshotOf(st *HandcarState) error {
	threads := st.Threads()
	questions := st.streamQuestions(threads)
	return c.Emitter.EmitSnapshot(st.scopedComments(), st.scopedSuggestions(), st.DecisionsBySuggestion(), threads, st.Applied, st.QuizResults(), questions, c.WriteWith(), c.isPaused(), time.Now())
}

// scopedQuestionSets is QuestionSets limited to the review's scope, like
// scopedComments: a single-file review hands the agent that file's sets only.
func (s HandcarState) scopedQuestionSets() []QuestionSet {
	return slices.DeleteFunc(slices.Clone(s.shownQuestionSets()), QuestionSet.FromLearner)
}

// shownQuestionSets is every question set the reviewer sees a card for, in the
// session's scope: the agent's, and the ones the background learner asked
// about an edit (learnerask.go). Only what draws or counts cards reads it.
// scopedQuestionSets, which everything else reads, is the agent's sets alone:
// a new reader then cannot hand a learner's question to the agent or the
// Queue by oversight.
func (s HandcarState) shownQuestionSets() []QuestionSet {
	if s.SingleFile == "" && !s.Guest() {
		return s.QuestionSets
	}
	var out []QuestionSet
	for _, q := range s.QuestionSets {
		if s.Guest() && q.FromLearner() {
			continue // about the owner's own edit
		}
		if s.inScope(q.File) {
			out = append(out, q)
		}
	}
	return out
}

// findQuestionSet returns the set with id.
// errQuestionReplaced refuses an answer to a replaced set, from a page that
// still shows its options.
var errQuestionReplaced = errors.New("a newer question replaced this one")

func findQuestionSet(state *HandcarState, id string) (*QuestionSet, error) {
	i := slices.IndexFunc(state.QuestionSets, func(s QuestionSet) bool { return s.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("no question set %q", id)
	}
	return &state.QuestionSets[i], nil
}

// questionTarget returns the set and the index of the step a card's form names.
func questionTarget(state *HandcarState, setID, stepID string) (*QuestionSet, int, error) {
	set, err := findQuestionSet(state, setID)
	if err != nil {
		return nil, 0, err
	}
	if state.questionReplaced(*set) {
		return nil, 0, errQuestionReplaced
	}
	j := slices.IndexFunc(set.Steps, func(st QuestionStep) bool { return st.ID == stepID })
	if j < 0 {
		return nil, 0, fmt.Errorf("question set %s has no step %q", setID, stepID)
	}
	return set, j, nil
}

// withEntry and withoutEntry return a copy of m with k set or removed: a map
// the page rendered from is never changed in place, or livetemplate can't see
// the change.
func withEntry[V any](m map[string]V, k string, v V) map[string]V {
	out := maps.Clone(m)
	if out == nil {
		out = map[string]V{}
	}
	out[k] = v
	return out
}

func withoutEntry[V any](m map[string]V, k string) map[string]V {
	out := maps.Clone(m)
	delete(out, k)
	return out
}

// exactly is a saveAnswer answer that does not depend on the one before.
func exactly(a QuestionAnswer) func(QuestionAnswer) QuestionAnswer {
	return func(QuestionAnswer) QuestionAnswer { return a }
}

// saveAnswer records a set's answer to one question, which answer makes from
// the one saved before, and saves the answers file. A
// one-tap set is sent at once. Otherwise a pick-one answer or a typed one moves
// the card to the next unanswered question, if any; a pick-any toggle stays.
// hold keeps a one-tap set's answer unsent, for the answer view's Send.
func (c *HandcarController) saveAnswer(state *HandcarState, set *QuestionSet, step int, answer func(prev QuestionAnswer) QuestionAnswer, hold bool) error {
	if set.FromLearner() && state.Guest() {
		return errOwnerOnly
	}
	defer c.lockShared(state)()
	a := answer(state.QuestionAnswers[questionAnswerKey(set.ID, set.Steps[step].ID)])
	a.SetID, a.StepID, a.At = set.ID, set.Steps[step].ID, time.Now().UnixNano()
	oneTap := set.OneTap() && !hold
	a.Sent = oneTap
	answers := withEntry(state.QuestionAnswers, questionAnswerKey(set.ID, a.StepID), a)
	if err := saveQuestionAnswers(QuestionAnswersPath(c.CSVPath), answers); err != nil {
		return err
	}
	state.QuestionAnswers = answers
	c.peersChanged()
	state.QuestionOther = withoutEntry(state.QuestionOther, set.ID)
	if set.FromLearner() {
		c.learnerAnswered(*set, a)
	}
	switch {
	case oneTap:
		state.QuestionView = withoutEntry(state.QuestionView, set.ID)
		c.scheduleEmit()
		c.advance(state, set.ID)
	case !set.Steps[step].Multi || a.Other != "":
		if next := nextUnanswered(*set, answers, step); next >= 0 {
			state.QuestionView = withEntry(state.QuestionView, set.ID, next)
		}
	default:
		// More options can follow. With no question picked, the card shows the
		// first one without an answer, and this one just got its first.
		state.QuestionView = withEntry(state.QuestionView, set.ID, step)
	}
	return nil
}

// PickQuestionOption answers a tap on an option. On a pick-one step it is the
// answer, and the card moves on; on a pick-any step it toggles the option.
func (c *HandcarController) PickQuestionOption(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	_, _, err := c.pickOption(&state, ctx, false)
	return state, err
}

// pickOption records the tap ctx names: the option is the answer of a
// pick-one question, and is toggled on a pick-any one. hold is saveAnswer's.
func (c *HandcarController) pickOption(state *HandcarState, ctx *livetemplate.Context, hold bool) (*QuestionSet, int, error) {
	set, step, err := questionTarget(state, ctx.GetString("set"), ctx.GetString("step"))
	if err != nil {
		return nil, 0, err
	}
	choice := ctx.GetInt("choice")
	if choice < 0 || choice >= len(set.Steps[step].Options) {
		return nil, 0, fmt.Errorf("option %d is out of range", choice)
	}
	answer := exactly(QuestionAnswer{Picked: []int{choice}})
	if set.Steps[step].Multi {
		answer = func(prev QuestionAnswer) QuestionAnswer {
			picked := slices.Clone(prev.Picked)
			if i := slices.Index(picked, choice); i >= 0 {
				picked = slices.Delete(picked, i, i+1)
			} else {
				picked = append(picked, choice)
				slices.Sort(picked)
			}
			return QuestionAnswer{Picked: picked}
		}
	}
	return set, step, c.saveAnswer(state, set, step, answer, hold)
}

// OpenQuestionOther and CloseQuestionOther show and hide a step's "Something
// else" box.
func (c *HandcarController) OpenQuestionOther(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, step, err := questionTarget(&state, ctx.GetString("set"), ctx.GetString("step"))
	if err != nil {
		return state, err
	}
	state.QuestionOther = withEntry(state.QuestionOther, set.ID, set.Steps[step].ID)
	return state, nil
}

func (c *HandcarController) CloseQuestionOther(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state.QuestionOther = withoutEntry(state.QuestionOther, ctx.GetString("set"))
	return state, nil
}

// AnswerQuestionOther records a typed answer to a step, in place of a pick.
func (c *HandcarController) AnswerQuestionOther(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	_, err := c.otherAnswer(&state, ctx, false)
	return state, err
}

// otherAnswer records the typed answer ctx carries. hold is saveAnswer's.
func (c *HandcarController) otherAnswer(state *HandcarState, ctx *livetemplate.Context, hold bool) (*QuestionSet, error) {
	set, step, err := questionTarget(state, ctx.GetString("set"), ctx.GetString("step"))
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(ctx.GetString("body"))
	if body == "" {
		return nil, fmt.Errorf("the answer is empty")
	}
	return set, c.saveAnswer(state, set, step, exactly(QuestionAnswer{Other: body}), hold)
}

// QuestionStepTo shows a set's question by index: a tap on its tab.
func (c *HandcarController) QuestionStepTo(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, err := findQuestionSet(&state, ctx.GetString("set"))
	if err != nil {
		return state, err
	}
	i := ctx.GetInt("index")
	if i < 0 || i >= len(set.Steps) {
		return state, fmt.Errorf("step %d is out of range", i)
	}
	state.QuestionView = withEntry(state.QuestionView, set.ID, i)
	return state, nil
}

// SendQuestionAnswers is Submit: it sends a set's answers to the agent, once
// every question is answered.
func (c *HandcarController) SendQuestionAnswers(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state, err := c.markQuestionSent(state, ctx.GetString("set"), true)
	if err == nil {
		c.advance(&state, ctx.GetString("set"))
	}
	return state, err
}

// ChangeQuestionAnswers takes a sent set back, while it is changeable: the card
// reopens on its first question, and Submit sends the new answers. A set the
// agent had marked done is the agent's to read again.
func (c *HandcarController) ChangeQuestionAnswers(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	setID := ctx.GetString("set")
	set, err := findQuestionSet(&state, setID)
	if err != nil {
		return state, err
	}
	if !state.questionChangeable(*set) {
		return state, fmt.Errorf("%s is settled, and its answer can't change", setID)
	}
	if state.QuestionsDone[setID] {
		if err := appendMark(c.reenqueuedPath(), setID); err != nil {
			return state, err
		}
		state.QuestionsDone = withoutEntry(state.QuestionsDone, setID)
	}
	return c.markQuestionSent(state, setID, false)
}

// questionChangeable reports whether the reviewer can still change a sent set's
// answer: until it is resolved or marked done. A mark does not settle a set whose
// answer the asking tool still has to read (NoWork, and not Once).
func (s HandcarState) questionChangeable(set QuestionSet) bool {
	return !s.questionResolved(set) && (!s.QuestionsDone[set.ID] || (set.NoWork && !set.Once))
}

// markQuestionSent sets or clears Sent on every step of a set, saves, and
// re-emits so the agent's snapshot follows. Either way the card's tab resets:
// a sent card folds, and one taken back opens on its first question.
func (c *HandcarController) markQuestionSent(state HandcarState, setID string, sent bool) (HandcarState, error) {
	return c.markQuestionsSent(state, sent, setID)
}

// markQuestionsSent is markQuestionSent for several sets, in one save: all of
// them change, or none does.
func (c *HandcarController) markQuestionsSent(state HandcarState, sent bool, setIDs ...string) (HandcarState, error) {
	defer c.lockShared(&state)()
	answers := maps.Clone(state.QuestionAnswers)
	now := time.Now().UnixNano()
	for _, setID := range setIDs {
		set, err := findQuestionSet(&state, setID)
		if err != nil {
			return state, err
		}
		if sent && state.questionReplaced(*set) {
			return state, errQuestionReplaced
		}
		for _, st := range set.Steps {
			k := questionAnswerKey(set.ID, st.ID)
			a, ok := answers[k]
			if sent && (!ok || !a.answered()) {
				return state, fmt.Errorf("answer every question before sending")
			}
			if ok {
				if sent && !a.Sent {
					// The answer's time is when the agent could first read
					// it: a done mark from before then settles nothing
					// (HandledSince).
					a.At = now
				}
				a.Sent = sent
				answers[k] = a
			}
		}
	}
	if err := saveQuestionAnswers(QuestionAnswersPath(c.CSVPath), answers); err != nil {
		return state, err
	}
	state.QuestionAnswers = answers
	for _, setID := range setIDs {
		state.QuestionView = withoutEntry(state.QuestionView, setID)
	}
	c.peersChanged()
	c.scheduleEmit()
	return state, nil
}

// setQuestionStatus changes one set's status with edit, saves the file and
// re-emits, so a resolve reaches the agent.
func (c *HandcarController) setQuestionStatus(state HandcarState, id string, edit func(*QuestionStatus)) (HandcarState, error) {
	set, err := findQuestionSet(&state, id)
	if err != nil {
		return state, err
	}
	defer c.lockShared(&state)()
	st := state.QuestionStatus[set.ID]
	st.SetID = set.ID
	edit(&st)
	st.At = time.Now().UnixNano()
	next := withEntry(state.QuestionStatus, set.ID, st)
	if err := saveJSONLMap(QuestionStatusPath(c.CSVPath), next); err != nil {
		return state, err
	}
	state.QuestionStatus = next
	c.peersChanged()
	c.scheduleEmit()
	return state, nil
}

// ToggleQuestionResolved is Resolve and Reopen on a question card, as on a
// comment's. A resolved set leaves the queue; the agent is told once (until it
// marks the set done) so it stops waiting on it.
func (c *HandcarController) ToggleQuestionResolved(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.setQuestionStatus(state, ctx.GetString("id"), func(st *QuestionStatus) { st.Resolved = !st.Resolved })
}

// HideQuestion and ShowQuestion take a card out of view and bring it back, as
// for a suggestion. View-only: the agent is not told.
func (c *HandcarController) HideQuestion(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.setQuestionStatus(state, ctx.GetString("id"), func(st *QuestionStatus) { st.Hidden = true })
}

func (c *HandcarController) ShowQuestion(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.setQuestionStatus(state, ctx.GetString("id"), func(st *QuestionStatus) { st.Hidden = false })
}

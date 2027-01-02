package review

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
)

// Withdrawals: the agent takes back an item it added — a suggestion, a quiz or
// one of its questions, a question set, a walkthrough or one of its steps —
// because the text under it changed or the direction did (`handcar withdraw`).
//
// withdrawn.jsonl is agent-owned and append-only, like applied.jsonl: the
// server never writes it, and the items' own files are never rewritten. Each
// line is pinned to the content it withdrew (Fingerprint), so re-submitting the
// id with new content brings the item back; an Undo line brings it back as is.
//
// A loaded item that is withdrawn is stamped with its reason (Withdrawn). The page
// leaves it out.

// WithdrawnFileName is the agent-owned withdrawals file in a review's store.
const WithdrawnFileName = "withdrawn.jsonl"

// Withdrawal is one line of withdrawn.jsonl.
type Withdrawal struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Reason      string `json:"reason,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	At          string `json:"at"`
	Undo        bool   `json:"undo,omitempty"`
}

// The kinds a withdrawal names, beyond ResolveTarget's suggestion, quiz
// question and question set.
const (
	TargetQuiz        = "quiz"
	TargetExplanation = "walkthrough"
	TargetExplainStep = "walkthrough step" // addressed "<explainID>:<stepID>"
)

// WithdrawnPath is the withdrawals file of the store whose CSV is at csvPath.
func WithdrawnPath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), WithdrawnFileName)
}

// loadWithdrawals reads the store's withdrawals, last write per id; an undone
// id is dropped.
func loadWithdrawals(dir string) map[string]Withdrawal {
	var all []Withdrawal
	readJSONL(filepath.Join(dir, WithdrawnFileName), func(line []byte) {
		var w Withdrawal
		if json.Unmarshal(line, &w) == nil && w.ID != "" {
			all = append(all, w)
		}
	})
	out := map[string]Withdrawal{}
	for _, w := range keepLastWrite(all, func(w Withdrawal) string { return w.ID }) {
		if !w.Undo {
			out[w.ID] = w
		}
	}
	return out
}

// LoadWithdrawals is loadWithdrawals for the store whose CSV is at csvPath.
func LoadWithdrawals(csvPath string) map[string]Withdrawal {
	return loadWithdrawals(filepath.Dir(csvPath))
}

// withdrawnReason is the reason id was withdrawn with, when its withdrawal
// still matches the item's content (fp, hashed only for a withdrawn id); ""
// otherwise.
func withdrawnReason(ws map[string]Withdrawal, id string, fp func() string) string {
	w, ok := ws[id]
	if !ok || (w.Fingerprint != "" && w.Fingerprint != fp()) {
		return ""
	}
	if w.Reason == "" {
		return "no reason given"
	}
	return w.Reason
}

// contentHash fingerprints the parts of an item the agent wrote, never its
// line numbers: the server moves those as the text moves.
func contentHash(parts ...any) string {
	h := fnv.New64a()
	enc := json.NewEncoder(h)
	for _, p := range parts {
		_ = enc.Encode(p)
	}
	return fmt.Sprintf("%016x", h.Sum64())
}

// The content fingerprint of each kind.
func questionFingerprint(q Question) string {
	return contentHash(q.Prompt, q.Options, q.Answer, q.Why)
}

func quizFingerprint(q Quiz) string {
	parts := make([]any, 0, len(q.Questions))
	for _, qu := range q.Questions {
		parts = append(parts, questionFingerprint(qu))
	}
	return contentHash(parts...)
}

func questionSetFingerprint(s QuestionSet) string {
	return contentHash(s.Steps)
}

func stepFingerprint(s Step) string { return contentHash(s.Title, s.Body) }

func explanationFingerprint(e Explanation) string {
	parts := []any{e.Summary}
	for _, s := range e.Steps {
		parts = append(parts, stepFingerprint(s))
	}
	return contentHash(parts...)
}

// ExplainStepID addresses one step of a walkthrough, as a quiz question is
// addressed within its quiz.
func ExplainStepID(explainID, stepID string) string { return explainID + ":" + stepID }

// stampSuggestions marks each withdrawn suggestion with its reason.
func stampSuggestions(dir string, sugs []Suggestion) {
	ws := loadWithdrawals(dir)
	if len(ws) == 0 {
		return
	}
	for i := range sugs {
		sg := sugs[i]
		sugs[i].Withdrawn = withdrawnReason(ws, sg.ID, func() string { return suggestionFingerprint(sg) })
	}
}

// stampQuizzes marks each withdrawn quiz, and each withdrawn question; a
// question of a withdrawn quiz carries the quiz's reason.
func stampQuizzes(dir string, quizzes []Quiz) {
	ws := loadWithdrawals(dir)
	if len(ws) == 0 {
		return
	}
	for i := range quizzes {
		q := &quizzes[i]
		q.Withdrawn = withdrawnReason(ws, q.ID, func() string { return quizFingerprint(*q) })
		for k := range q.Questions {
			qu := &q.Questions[k]
			if qu.Withdrawn = q.Withdrawn; qu.Withdrawn == "" {
				qu.Withdrawn = withdrawnReason(ws, QuizThreadID(q.ID, qu.ID), func() string { return questionFingerprint(*qu) })
			}
		}
	}
}

// stampQuestionSets marks each withdrawn question set.
func stampQuestionSets(dir string, sets []QuestionSet) {
	ws := loadWithdrawals(dir)
	if len(ws) == 0 {
		return
	}
	for i := range sets {
		s := &sets[i]
		s.Withdrawn = withdrawnReason(ws, s.ID, func() string { return questionSetFingerprint(*s) })
	}
}

// stampExplanations marks each withdrawn walkthrough and step; a step of a
// withdrawn walkthrough carries its reason, as a quiz's questions do.
func stampExplanations(dir string, es []Explanation) {
	ws := loadWithdrawals(dir)
	if len(ws) == 0 {
		return
	}
	for i := range es {
		e := &es[i]
		e.Withdrawn = withdrawnReason(ws, e.ID, func() string { return explanationFingerprint(*e) })
		for k := range e.Steps {
			s := &e.Steps[k]
			if s.Withdrawn = e.Withdrawn; s.Withdrawn == "" {
				s.Withdrawn = withdrawnReason(ws, ExplainStepID(e.ID, s.ID), func() string { return stepFingerprint(*s) })
			}
		}
	}
}

// WithdrawTarget is an item `handcar withdraw` may name: its kind and the
// fingerprint its withdrawal pins.
type WithdrawTarget struct {
	Kind        string
	Fingerprint string
	// For is the thread a question set was asked in, or "".
	For string
	// Refuse is why the item can't be withdrawn; "" when it can.
	Refuse string
}

const wrongAnswerStays = "the reviewer answered it wrong and can take it again: if the question itself is wrong, revise it under the same id"

// ResolveWithdrawTarget finds the agent's item id names in the store whose
// CSV is at csvPath. ok is false when no item of the agent's has that id.
func ResolveWithdrawTarget(csvPath, id string) (t WithdrawTarget, ok bool) {
	for _, s := range LoadSuggestions(csvPath) {
		if s.ID == id {
			t = WithdrawTarget{Kind: TargetSuggestion, Fingerprint: suggestionFingerprint(s)}
			if loadAppliedSet(csvPath)[id] {
				t.Refuse = "its edit is applied: restore the original text, run `handcar reverted " + id + "`, then withdraw it"
			}
			return t, true
		}
	}
	for _, s := range LoadQuestionSets(csvPath) {
		if s.ID == id {
			t = WithdrawTarget{Kind: TargetQuestionSet, Fingerprint: questionSetFingerprint(s), For: s.For}
			if s.FromLearner() {
				t.Refuse = "the background learner asked it, not you"
			}
			return t, true
		}
	}
	for _, q := range LoadQuizzes(csvPath) {
		// A wrong answer can hold a push until the reviewer takes the quiz again. They
		// can do that only while the page shows the question.
		refuse := ""
		wrong := func(qu Question) bool {
			a, ok := LoadQuizAnswers(csvPath)[answerKey(q.ID, qu.ID)]
			return ok && a.Choice != qu.Answer && qu.Withdrawn == ""
		}
		if q.ID == id {
			if slices.ContainsFunc(q.Questions, wrong) {
				refuse = wrongAnswerStays
			}
			return WithdrawTarget{Kind: TargetQuiz, Fingerprint: quizFingerprint(q), Refuse: refuse}, true
		}
		for _, qu := range q.Questions {
			if QuizThreadID(q.ID, qu.ID) == id {
				if wrong(qu) {
					refuse = wrongAnswerStays
				}
				return WithdrawTarget{Kind: TargetQuizQuestion, Fingerprint: questionFingerprint(qu), Refuse: refuse}, true
			}
		}
	}
	for _, e := range LoadExplanations(csvPath) {
		if e.ID == id {
			return WithdrawTarget{Kind: TargetExplanation, Fingerprint: explanationFingerprint(e)}, true
		}
		for _, s := range e.Steps {
			if ExplainStepID(e.ID, s.ID) == id {
				return WithdrawTarget{Kind: TargetExplainStep, Fingerprint: stepFingerprint(s)}, true
			}
		}
	}
	return WithdrawTarget{}, false
}

// ---- what the page shows ----
//
// The page shows nothing of what the agent withdrew (#447): each of these takes the
// withdrawn items out of what was loaded, before the page reads it. So the cards,
// the lists and the counts all leave them out. `handcar items --all` reads the files.

func withoutWithdrawnSuggestions(all []Suggestion) []Suggestion {
	return slices.DeleteFunc(all, func(s Suggestion) bool { return s.Withdrawn != "" })
}

// withoutWithdrawnQuizzes also drops what an older quiz asks about a file, when the
// newest quiz about that file is withdrawn: a file shows its newest quiz, and the
// older one does not come back.
func withoutWithdrawnQuizzes(all []Quiz) []Quiz {
	newest, live := map[string]int{}, map[string]bool{} // by file; live: the newest still asks about it
	for i, q := range all {
		for _, qu := range q.Questions {
			f := q.fileOf(qu)
			if at, ok := newest[f]; !ok || at != i {
				newest[f], live[f] = i, false
			}
			live[f] = live[f] || qu.Withdrawn == ""
		}
	}
	for i, q := range all {
		all[i].Questions = slices.DeleteFunc(q.Questions, func(qu Question) bool {
			f := q.fileOf(qu)
			return qu.Withdrawn != "" || newest[f] != i && !live[f]
		})
	}
	return slices.DeleteFunc(all, func(q Quiz) bool { return q.Withdrawn != "" || len(q.Questions) == 0 })
}

// withoutWithdrawnQuestions also drops a set that waits for an answer in the thread of
// a withdrawn item (threads), and one that a withdrawn set had replaced in its thread:
// the agent does not ask the older one again by taking the newer one back. What the
// reviewer sent stays, for the agent still acts on it.
func withoutWithdrawnQuestions(all []QuestionSet, answers map[string]QuestionAnswer, threads map[string]bool) []QuestionSet {
	var gone []QuestionSet
	for _, s := range all {
		if s.Withdrawn != "" {
			gone = append(gone, s)
		}
	}
	return slices.DeleteFunc(all, func(s QuestionSet) bool {
		return s.Withdrawn != "" || s.For != "" && !questionSetSent(s, answers) &&
			(threads[s.For] || slices.ContainsFunc(gone, func(g QuestionSet) bool { return g.For == s.For && g.askedAt() > s.askedAt() }))
	})
}

// withdrawnThreads names the withdrawn items that can have a question in their thread:
// suggestions and quiz questions.
func withdrawnThreads(csvPath string) map[string]bool {
	if len(loadWithdrawals(filepath.Dir(csvPath))) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, s := range LoadSuggestions(csvPath) {
		if s.Withdrawn != "" {
			out[s.ID] = true
		}
	}
	for _, q := range LoadQuizzes(csvPath) {
		for _, qu := range q.Questions {
			if qu.Withdrawn != "" {
				out[QuizThreadID(q.ID, qu.ID)] = true
			}
		}
	}
	return out
}

// withoutWithdrawnExplanations is empty when the newest walkthrough is withdrawn: an
// older one that it had replaced does not come back.
func withoutWithdrawnExplanations(all []Explanation) []Explanation {
	for i := range all {
		all[i].Steps = slices.DeleteFunc(all[i].Steps, func(s Step) bool { return s.Withdrawn != "" })
	}
	if n := len(all); n > 0 && (all[n-1].Withdrawn != "" || len(all[n-1].Steps) == 0) {
		return nil
	}
	return slices.DeleteFunc(all, func(e Explanation) bool { return e.Withdrawn != "" })
}

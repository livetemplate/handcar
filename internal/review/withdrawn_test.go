package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/checks"
)

// withdrawStore is a store dir with csvPath inside; lines are appended to name.
func withdrawStore(t *testing.T) (dir, csvPath string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), ".handcar")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(dir, CommentsFileName)
}

func appendLine(t *testing.T, path string, v any) {
	t.Helper()
	if err := AppendJSONL(path, v); err != nil {
		t.Fatal(err)
	}
}

func TestWithdrawn_RevisionRevives(t *testing.T) {
	_, csvPath := withdrawStore(t)
	sg := Suggestion{ID: "s1", File: "f", FromLine: 1, ToLine: 1, OriginalText: "a", ProposedText: "b"}
	appendLine(t, SuggestionPath(csvPath), sg)
	appendLine(t, WithdrawnPath(csvPath), Withdrawal{ID: "s1", Kind: TargetSuggestion, Reason: "gone", Fingerprint: suggestionFingerprint(sg)})
	if got := LoadSuggestions(csvPath)[0].Withdrawn; got != "gone" {
		t.Fatalf("withdrawn = %q, want gone", got)
	}
	// The same content re-appended stays withdrawn: nothing new was proposed.
	appendLine(t, SuggestionPath(csvPath), sg)
	if got := LoadSuggestions(csvPath)[0].Withdrawn; got != "gone" {
		t.Errorf("an identical re-submit revived it: %q", got)
	}
	// New content under the same id is a revision: it comes back.
	sg.ProposedText = "c"
	appendLine(t, SuggestionPath(csvPath), sg)
	if got := LoadSuggestions(csvPath)[0].Withdrawn; got != "" {
		t.Errorf("a revision should bring it back, still withdrawn: %q", got)
	}
}

func TestStream_WithdrawnLeavesSnapshot(t *testing.T) {
	sugs := []Suggestion{{ID: "s1", Withdrawn: "r"}, {ID: "s2"}}
	decided := map[string]SuggestionDecision{"s1": {SuggestionID: "s1", Verdict: verdictAccept}, "s2": {SuggestionID: "s2", Verdict: verdictAccept}}
	got := actionableDecisions(sugs, decided, nil, nil)
	if len(got) != 1 || got[0].ID != "s2" {
		t.Errorf("suggestions = %+v, want only s2", got)
	}

	step := QuestionStep{ID: "s", Prompt: "p", Options: []QuestionOption{{Label: "A"}, {Label: "B"}}}
	sets := []QuestionSet{{ID: "q1", Steps: []QuestionStep{step}, Withdrawn: "r"}, {ID: "q2", Steps: []QuestionStep{step}}}
	answers := map[string]QuestionAnswer{
		questionAnswerKey("q1", "s"): {SetID: "q1", StepID: "s", Picked: []int{0}, Sent: true},
		questionAnswerKey("q2", "s"): {SetID: "q2", StepID: "s", Picked: []int{0}, Sent: true},
	}
	qs := actionableQuestions(sets, answers, nil, nil, nil)
	if len(qs) != 1 || qs[0].ID != "q2" {
		t.Errorf("questions = %+v, want only q2", qs)
	}

	st := HandcarState{Quizzes: []Quiz{{ID: "qz", File: "f", Questions: []Question{
		{ID: "a", Options: []string{"x", "y"}, Withdrawn: "r"},
		{ID: "b", Options: []string{"x", "y"}},
	}}}, QuizAnswers: map[string]QuizAnswer{answerKey("qz", "a"): {Choice: 0}, answerKey("qz", "b"): {Choice: 1}}}
	res := st.QuizResults()
	if len(res) != 1 || res[0].Total != 1 || len(res[0].Answers) != 1 || res[0].Answers[0].Question != "b" {
		t.Errorf("quizzes = %+v, want only question b", res)
	}
	if total, _, _ := st.quizTally(); total != 1 {
		t.Errorf("quiz tally total = %d, want 1: a withdrawn question doesn't count", total)
	}
}

func TestStream_FilesChangedOutdated(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, ".handcar")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	csvPath := filepath.Join(dir, CommentsFileName)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("f", "one\ntwo\nthree\n")
	write("g", "keep\n")
	appendLine(t, SuggestionPath(csvPath), Suggestion{ID: "s-gone", File: "f", FromLine: 2, ToLine: 2, OriginalText: "two", ProposedText: "2"})
	appendLine(t, SuggestionPath(csvPath), Suggestion{ID: "s-here", File: "f", FromLine: 1, ToLine: 1, OriginalText: "one", ProposedText: "1"})
	appendLine(t, SuggestionPath(csvPath), Suggestion{ID: "s-other", File: "g", FromLine: 1, ToLine: 1, OriginalText: "nope", ProposedText: "x"})
	appendLine(t, ExplainPath(csvPath), Explanation{ID: "ex", Steps: []Step{{ID: "st", Title: "t", Anchors: []Anchor{{File: "f", Kind: AnchorKindLine, FromLine: 3, ToLine: 3, Side: "new"}}}}})
	// The server captured the step's text when it first placed it.
	rec := map[string]*agentAnchor{walkAnchorKey("ex", "step", 0, 0): {File: "f", Side: "new", Src: [2]int{3, 3}, Cur: [2]int{3, 3}, Status: anchorOK,
		Anchor: captureAnchorLines([]string{"one", "two", "three"}, 3, 3)}}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(dir, agentAnchorsFile), b, 0o644); err != nil {
		t.Fatal(err)
	}

	write("f", "one\n") // "two" and "three" are cut
	got := OutdatedItemIDs(csvPath, repo, []string{"f"})
	slices.Sort(got)
	if want := []string{"ex:st", "s-gone"}; !slices.Equal(got, want) {
		t.Errorf("outdated = %v, want %v (s-other is outdated but in a file that didn't change)", got, want)
	}

	// Withdrawn items are not reported again.
	appendLine(t, WithdrawnPath(csvPath), Withdrawal{ID: "s-gone", Reason: "cut"})
	if got := OutdatedItemIDs(csvPath, repo, []string{"f"}); !slices.Equal(got, []string{"ex:st"}) {
		t.Errorf("after withdrawing s-gone, outdated = %v", got)
	}
}

// The page gets nothing of what the agent withdrew (#447).
func TestWithdrawn_LeavesThePage(t *testing.T) {
	if got := withoutWithdrawnSuggestions([]Suggestion{{ID: "a", Withdrawn: "r"}, {ID: "b"}}); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("suggestions: %+v", got)
	}
	quizzes := withoutWithdrawnQuizzes([]Quiz{
		{ID: "one", File: "one", Questions: []Question{{ID: "a", Withdrawn: "r"}, {ID: "b"}}},
		{ID: "each", File: "each", Questions: []Question{{ID: "a", Withdrawn: "r"}}},
		{ID: "whole", File: "whole", Withdrawn: "r", Questions: []Question{{ID: "a", Withdrawn: "r"}}},
	})
	if len(quizzes) != 1 || len(quizzes[0].Questions) != 1 || quizzes[0].Questions[0].ID != "b" {
		t.Errorf("quizzes: %+v", quizzes)
	}
	// A walkthrough: a step leaves. When the newest one leaves, the one that it had
	// replaced does not come back.
	old := Explanation{ID: "old", Steps: []Step{{ID: "s"}}}
	if got := withoutWithdrawnExplanations([]Explanation{old, {ID: "new", Steps: []Step{{ID: "a"}, {ID: "b", Withdrawn: "r"}}}}); len(got) != 2 || len(got[1].Steps) != 1 {
		t.Errorf("walkthroughs: %+v", got)
	}
	for _, newest := range []Explanation{{ID: "new", Withdrawn: "r", Steps: []Step{{ID: "a", Withdrawn: "r"}}}, {ID: "new", Steps: []Step{{ID: "a", Withdrawn: "r"}}}} {
		if got := withoutWithdrawnExplanations([]Explanation{old, newest}); len(got) != 0 {
			t.Errorf("the older walkthrough is back: %+v", got)
		}
	}
	// A question set, and the one that it had replaced in the same thread.
	step := []QuestionStep{{ID: "s", Options: []QuestionOption{{Label: "A"}}}}
	sets := func() []QuestionSet {
		return []QuestionSet{
			{ID: "first", For: "c1", CreatedAt: "2026-01-01T00:00:00Z", Steps: step},
			{ID: "second", For: "c1", CreatedAt: "2026-01-02T00:00:00Z", Steps: step, Withdrawn: "r"},
			{ID: "other", For: "c2", CreatedAt: "2026-01-01T00:00:00Z", Steps: step},
			{ID: "alone", CreatedAt: "2026-01-01T00:00:00Z", Steps: step},
		}
	}
	ids := func(got []QuestionSet) string {
		var out []string
		for _, s := range got {
			out = append(out, s.ID)
		}
		return strings.Join(out, " ")
	}
	if got := ids(withoutWithdrawnQuestions(sets(), nil, nil)); got != "other alone" {
		t.Errorf("questions: %s", got)
	}
	sent := map[string]QuestionAnswer{questionAnswerKey("first", "s"): {SetID: "first", StepID: "s", Picked: []int{0}, Sent: true}}
	if got := ids(withoutWithdrawnQuestions(sets(), sent, nil)); got != "first other alone" {
		t.Errorf("an answer that the reviewer sent is gone: %s", got)
	}
	if got := ids(withoutWithdrawnQuestions(sets(), nil, map[string]bool{"c2": true})); got != "alone" {
		t.Errorf("a question in the thread of a withdrawn item: %s", got)
	}
	// The newest quiz about a file is withdrawn: the older one stays hidden. One that
	// still asks about the file changes nothing.
	old2, was := Quiz{ID: "old", File: "f", Questions: []Question{{ID: "a"}}}, func(w string) Quiz {
		return Quiz{ID: "new", File: "f", Questions: []Question{{ID: "a", Withdrawn: "r"}, {ID: "b", Withdrawn: w}}}
	}
	if got := withoutWithdrawnQuizzes([]Quiz{old2, was("r")}); len(got) != 0 {
		t.Errorf("the older quiz is back: %+v", got)
	}
	if got := withoutWithdrawnQuizzes([]Quiz{old2, was("")}); len(got) != 2 {
		t.Errorf("quizzes: %+v", got)
	}
	// A thread does not tell of a question that is gone.
	st := HandcarState{Comments: []Comment{{ID: "c1", File: "f", FromLine: 1, ToLine: 1}}, ThreadEntries: []ThreadEntry{
		{TargetID: "c1", Author: AuthorAgent, Body: "Asked: p", At: 1, Question: "q1"},
		{TargetID: "c1", Author: AuthorAgent, Body: "Withdrew the question: r", At: 2, Question: "q1"},
		{TargetID: "c1", Author: AuthorAgent, Body: "Done.", At: 3},
	}}
	if got := st.ThreadViews()["c1"]; len(got) != 1 || got[0].Body != "Done." {
		t.Errorf("thread: %+v", got)
	}
}

// A wrong answer can hold a push, so the reviewer must be able to take it again.
func TestWithdraw_KeepsAWrongAnswer(t *testing.T) {
	csvPath := filepath.Join(t.TempDir(), "comments.csv")
	appendLine(t, QuizPath(csvPath), Quiz{ID: "z", File: "f", Questions: []Question{{ID: "a", Prompt: "p", Options: []string{"x", "y"}, Answer: 1}, {ID: "b", Prompt: "p", Options: []string{"x", "y"}, Answer: 1}}})
	if err := saveQuizAnswers(filepath.Join(filepath.Dir(csvPath), QuizAnswersFileName), map[string]QuizAnswer{
		answerKey("z", "a"): {QuizID: "z", QuestionID: "a", Choice: 0}, answerKey("z", "b"): {QuizID: "z", QuestionID: "b", Choice: 1}}); err != nil {
		t.Fatal(err)
	}
	for id, refused := range map[string]bool{"z": true, "z:a": true, "z:b": false} {
		if got, ok := ResolveWithdrawTarget(csvPath, id); !ok || (got.Refuse != "") != refused {
			t.Errorf("%s: %+v, %v", id, got, ok)
		}
	}
}

func TestChecks_NotTwice(t *testing.T) {
	long := checks.Finding{Line: 3, Message: "long"}
	res := []checks.Result{{ID: "a", Status: checks.StatusFail, Findings: []checks.Finding{long}}, {ID: "b", Status: checks.StatusFail, Findings: []checks.Finding{long, {Line: 4, Message: "long"}}}}
	got := withoutTwice(res, []checks.Result{{ID: "guide", Findings: []checks.Finding{long}}})
	if len(got[0].Findings) != 0 || got[0].Status != checks.StatusPass || len(got[1].Findings) != 1 || got[1].Status != checks.StatusFail || len(res[0].Findings) != 1 {
		t.Errorf("%+v\nfrom %+v", got, res)
	}
}

// TestNextStep_HoldAndBlock: the next step's button is held back while the
// agent's questions wait on the reviewer, and shown disabled while the agent
// works or owes the reviewer something they sent.
func TestNextStep_HoldAndBlock(t *testing.T) {
	step := QuestionStep{ID: "s", Prompt: "p", Options: []QuestionOption{{Label: "A"}, {Label: "B"}}}
	st := HandcarState{AgentMode: true, NextStep: "Commit", QuestionSets: []QuestionSet{{ID: "q1", File: "f", Steps: []QuestionStep{step}}}}
	if got := st.NextStepHold(); got != "Answer the open question to go on" {
		t.Errorf("hold = %q", got)
	}
	// Sent: the agent owes the answer's work, so the button is shown but off.
	st.QuestionAnswers = map[string]QuestionAnswer{questionAnswerKey("q1", "s"): {SetID: "q1", StepID: "s", Picked: []int{0}, Sent: true}}
	if got, block := st.NextStepHold(), st.NextStepBlock(); got != "" || block != "Waiting on the agent" {
		t.Errorf("after sending: hold %q block %q", got, block)
	}
	st.QuestionsDone = map[string]bool{"q1": true}
	if block := st.NextStepBlock(); block != "" {
		t.Errorf("after the agent's done: block %q", block)
	}
	st.LLMState = LLMStateWorking
	if block := st.NextStepBlock(); block != "The agent is working" {
		t.Errorf("while working: block %q", block)
	}
}

// TestNextStep_QuizHolds (#372): in a review whose next step waits for the
// quiz, an unanswered quiz question holds the button and the hold says how
// many are left. Without the gate a quiz never holds.
func TestNextStep_QuizHolds(t *testing.T) {
	quiz := Quiz{ID: "z", File: "f", Questions: []Question{
		{ID: "a", Prompt: "p", Options: []string{"x", "y"}},
		{ID: "b", Prompt: "p", Options: []string{"x", "y"}},
		{ID: "gone", Prompt: "p", Options: []string{"x", "y"}, Withdrawn: "cut"},
	}}
	st := HandcarState{AgentMode: true, NextStep: "Push", Quizzes: []Quiz{quiz}}
	if got := st.NextStepHold(); got != "" {
		t.Errorf("a quiz holds a review that does not wait for it: %q", got)
	}
	st.QuizGate = true
	if got := st.NextStepHold(); got != "2 quiz questions left" || st.QuizLeft() != 2 {
		t.Errorf("hold = %q, left %d", got, st.QuizLeft())
	}
	st.QuizAnswers = map[string]QuizAnswer{answerKey("z", "a"): {QuizID: "z", QuestionID: "a"}}
	if got := st.NextStepHold(); got != "1 quiz question left" {
		t.Errorf("after one answer: %q", got)
	}
	st.QuizAnswers[answerKey("z", "b")] = QuizAnswer{QuizID: "z", QuestionID: "b"}
	if got := st.NextStepHold(); got != "" {
		t.Errorf("after every answer: %q", got)
	}
}

// TestStillOpenItems (#340): the next step's dialog lists what it counts, each
// with where it is.
func TestStillOpenItems(t *testing.T) {
	step := QuestionStep{ID: "s", Prompt: "Run the checks after each round?\nMore words.", Options: []QuestionOption{{Label: "A"}, {Label: "B"}}}
	st := HandcarState{AgentMode: true, NextStep: "Commit", QuestionSets: []QuestionSet{
		{ID: "exec-checks-1", File: "site/index.html", Kind: QuestionKindLine, FromLine: 38, ToLine: 38, NoWork: true, Steps: []QuestionStep{step}},
		{ID: "whole", File: "goal.md", Kind: QuestionKindFile, NoWork: true, Steps: []QuestionStep{step}},
	}}
	got := st.StillOpenItems()
	if len(got) != 2 || got[0] != (OpenItem{Kind: "question", ID: "exec-checks-1", Label: "Run the checks after each round?", Where: "site/index.html:38"}) || got[1].Where != "goal.md" {
		t.Fatalf("items = %+v", got)
	}
	if st.NextStepWaitText() != "2 unanswered questions" {
		t.Errorf("the dialog counts %q and lists %d", st.NextStepWaitText(), len(got))
	}
}

// TestNextStep_SetupQuestionsDontHold: a question the asking tool reads for
// itself (exec's setup questions) can be left unanswered, so it asks first
// instead of holding the button.
func TestNextStep_SetupQuestionsDontHold(t *testing.T) {
	step := QuestionStep{ID: "s", Prompt: "p", Options: []QuestionOption{{Label: "A"}, {Label: "B"}}}
	st := HandcarState{AgentMode: true, NextStep: "Start building", QuestionSets: []QuestionSet{{ID: "exec-checks-1", File: "goal.md", NoWork: true, Steps: []QuestionStep{step}}}}
	if got := st.NextStepHold(); got != "" {
		t.Errorf("a setup question holds the button: %q", got)
	}
	if got := st.NextStepWaitText(); got != "1 unanswered question" {
		t.Errorf("wait text = %q, want the setup question asked about first", got)
	}
}

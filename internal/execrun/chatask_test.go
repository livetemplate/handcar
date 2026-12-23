package execrun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/flock"
	"github.com/livetemplate/handcar/internal/review"
)

// question is the question the run waits on in the chat.
func (s *session) question() review.QuestionSet {
	s.t.Helper()
	q, ok := s.store.PendingQuestion(s.id)
	if !ok || !strings.HasPrefix(q.ID, chatQuestion) {
		s.t.Fatalf("the run asks nothing in the chat: %+v\n%s", q, s.out.String())
	}
	return q
}

// tell is the agent's `exec answer` to that question.
func (s *session) tell(pick, words string) {
	s.t.Helper()
	if err := s.store.AnswerInChat(s.id, s.question().ID, pick, words); err != nil {
		s.t.Fatal(err)
	}
}

// answerPage is the answer sent from the run's page.
func (s *session) answerPage(p StepPick) {
	s.t.Helper()
	if err := s.store.AnswerQuestion(s.id, s.question().ID, func(string) StepPick { return p }); err != nil {
		s.t.Fatal(err)
	}
}

// timeline is what the run's timeline says.
func (s *session) timeline() string {
	var b strings.Builder
	for _, e := range s.store.Timeline(s.id) {
		b.WriteString(e.Note + "\n")
	}
	return b.String()
}

// asks says that the run stands at stage with a question in the chat, handed
// to the agent, and that no review opened since opens.
func (s *session) asks(stage Stage, opens int) *Run {
	s.t.Helper()
	r, err := s.store.Load(s.id)
	if err != nil {
		s.t.Fatal(err)
	}
	if r.Stage != stage || r.ChatAsk == nil || r.ChatAsk.ID != s.question().ID || !r.Handed || s.reviews.opens != opens || !strings.Contains(s.out.String(), "--question "+r.ChatAsk.ID) {
		s.t.Fatalf("no question at %s: stage %q ask %+v handed %v opens %d\n%s", stage, r.Stage, r.ChatAsk, r.Handed, s.reviews.opens, s.out.String())
	}
	return r
}

// toSmallPush takes a small run to the question before its push: it changes a
// CI file.
func toSmallPush(t *testing.T, o Options) (*session, *Run) {
	t.Helper()
	s, r, _ := toSmallBuild(t, o, nil, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, ".github/workflows/ci.yml", "on: push\n")
	s.call(true)
	return s, s.asks(StageCodeReview, 0)
}

// sendSmall is the agent's commit and the push that follows it.
func (s *session) sendSmall(r *Run) *Run {
	s.t.Helper()
	commit(s.t, r, "Retry the login once")
	s.write(prFile, "Retry the login once\n\nIt retries.\n")
	opens := s.reviews.opens
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || r.PR == "" || s.reviews.opens != opens {
		s.t.Fatalf("after the push: stage %q err %v\n%s", r.Stage, err, out)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed}
	return r
}

// toSmallMerge takes a small run to its merge question.
func toSmallMerge(t *testing.T, o Options) (*session, *Run) {
	t.Helper()
	s, r, _ := toSmallBuild(t, o, nil, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	s.call(true)
	s.sendSmall(r)
	s.call(true)
	return s, s.asks(StageMerge, 0)
}

// merged says that the run merged the commit, with no review opened.
func (s *session) merged(commit string) {
	s.t.Helper()
	r, _ := s.store.Load(s.id)
	if r.Stage != StageDone || len(s.forge.merged) != 1 || !strings.HasPrefix(s.forge.merged[0], commit) || r.ChatAsk != nil {
		s.t.Fatalf("not merged: stage %q merged %v\n%s", r.Stage, s.forge.merged, s.out.String())
	}
}

// The two calls of a session: the first hands the question out, and the
// second waits while the agent asks. The answer needs no run lock.
func TestChatMerge_YesMerges(t *testing.T) {
	s, r := toSmallMerge(t, Options{})
	q, out := s.question(), s.out.String()
	for _, want := range []string{"DO     ask", "Retry the login once\n", "Merge pull request 431 at commit " + r.Pushed + "? 2 code files, 2 lines. Run " + s.id + ".",
		"Passed: `test -f done.txt`.", "handcar exec next " + s.id, "handcar exec answer " + s.id + " --question " + q.ID, mergeIt, notYet, changeIt, showIt} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Then run:") {
		t.Errorf("the task ends with a second order for exec next:\n%s", out)
	}
	told := 0
	for _, n := range s.notes.notices {
		if n.Summary == chatSummary[chatMerge] {
			told++
		}
	}
	if told != 1 {
		t.Errorf("the question was told %d times, want once", told)
	}
	answered := make(chan error, 1)
	go func() {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			unlock, err := flock.TryLock(filepath.Join(s.store.Dir(s.id), lockFile))
			if err != nil {
				break // the call that waits holds it
			}
			unlock()
		}
		time.Sleep(20 * time.Millisecond)
		answered <- s.store.AnswerInChat(s.id, q.ID, mergeIt, "yes, go ahead")
	}()
	_, _, err := s.call(true)
	for errors.Is(err, ErrActive) { // the look above held the lock at that moment
		_, _, err = s.call(true)
	}
	if aerr := <-answered; aerr != nil || err != nil {
		t.Fatalf("answer: %v, run: %v", aerr, err)
	}
	s.merged(r.Pushed)
	if n := s.timeline(); s.reviews.opens != 0 || !strings.Contains(n, "Merge of commit "+r.Pushed[:10]+" approved in the chat, as the agent reported it. The user wrote: \"yes, go ahead\"") {
		t.Errorf("opens %d timeline:\n%s", s.reviews.opens, n)
	}

	// An answer given before `exec next` starts still counts.
	s, r = toSmallMerge(t, Options{})
	s.tell(mergeIt, "merge")
	s.call(true)
	s.merged(r.Pushed)

	// So does one given while a plain resume prints the question again, which
	// keeps its id.
	s, r = toSmallMerge(t, Options{})
	id := s.question().ID
	s.call(false)
	if s.asks(StageMerge, 0); s.question().ID != id {
		t.Errorf("the same question got another id")
	}
	s.tell(mergeIt, "merge")
	s.call(false)
	s.merged(r.Pushed)
}

// The run's page asks the same question, and the first answer wins. Text
// typed there is an instruction, also beside a yes.
func TestChatMerge_AnswerFromThePage(t *testing.T) {
	s, r := toSmallMerge(t, Options{})
	s.page = true
	s.call(false)
	if out := s.out.String(); !strings.Contains(out, "PAGE   http://100.64.0.1:4000/?token=page   you can answer here too") || strings.Contains(out, "READY") {
		t.Errorf("the page's link:\n%s", out)
	}
	id := s.question().ID
	s.answerPage(StepPick{Picked: []string{mergeIt}})
	if err := s.store.AnswerInChat(s.id, id, notYet, "wait"); !errors.Is(err, ErrStaleQuestion) {
		t.Errorf("a second answer: %v", err)
	}
	s.call(true)
	s.merged(r.Pushed)
	if n := s.timeline(); !strings.Contains(n, "approved on the run's page.") || strings.Contains(n, "as the agent reported it") {
		t.Errorf("timeline:\n%s", n)
	}

	s, _ = toSmallMerge(t, Options{})
	s.answerPage(StepPick{Picked: []string{mergeIt}, Typed: "but call it retryOnce"})
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || len(s.forge.merged) != 0 || !strings.Contains(out, "but call it retryOnce") {
		t.Fatalf("typed text: stage %q merged %v\n%s", r.Stage, s.forge.merged, out)
	}
}

// "Change something" goes to the build with the user's words, and "Not yet"
// leaves the pull request open. Each asks again, also with the same commit.
func TestChatMerge_AsksAgain(t *testing.T) {
	s, r := toSmallMerge(t, Options{})
	first, pushed := s.question().ID, r.Pushed
	s.write(commitMsgName(r), "An earlier round's message\n")
	s.tell(changeIt, "name it retryOnce")
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || r.ChatAsk != nil || !strings.Contains(out, "They wrote: name it retryOnce") {
		t.Fatalf("change: stage %q\n%s", r.Stage, out)
	}
	if _, err := os.Stat(filepath.Join(s.store.Dir(s.id), commitMsgName(r))); err == nil {
		t.Error("the next commit would take an earlier round's message")
	}
	// The build changes nothing: the same commit is asked about anew.
	if out, r, _ = s.call(true); r.Stage != StageCommit {
		t.Fatalf("nothing changed: stage %q\n%s", r.Stage, out)
	}
	if out, r, _ = s.call(true); r.Stage != StageWatch || r.Pushed != pushed {
		t.Fatalf("nothing changed: stage %q\n%s", r.Stage, out)
	}
	s.call(true)
	if s.asks(StageMerge, 0); s.question().ID == first {
		t.Error("the same id is asked twice")
	}

	second := s.question().ID
	s.tell(notYet, "let me think")
	if out, r, _ = s.call(true); r.Stage != StageWatch || r.MergeDeclined != pushed || len(s.forge.merged) != 0 {
		t.Fatalf("not yet: stage %q\n%s", r.Stage, out)
	}
	// The run pauses after a quiet time, and Carry on asks about the merge again.
	s.quiet = time.Millisecond
	if out, r, _ = s.call(true); r.Stage != StagePaused {
		t.Fatalf("quiet: stage %q\n%s", r.Stage, out)
	}
	s.quiet = 0
	s.reviews.picked = []string{giveInstructions}
	if out, r, _ = s.call(true); r.Stage != StageWatch {
		t.Fatalf("carry on: stage %q\n%s", r.Stage, out)
	}
	opens := s.reviews.opens
	s.call(true)
	if s.asks(StageMerge, opens); s.question().ID == second {
		t.Error("an answered question is asked again under its id")
	}
	s.tell(mergeIt, "now, yes")
	s.call(true)
	s.merged(pushed)
}

// "Show me the change" opens the review before the merge. While it is open
// the run reads that review; approved, it merges.
func TestChatMerge_ShowMe(t *testing.T) {
	for _, page := range []bool{false, true} {
		s, r := toSmallMerge(t, Options{})
		if page {
			if err := s.store.ReviewQuestion(s.id, s.question().ID); err != nil {
				t.Fatal(err)
			}
		} else {
			s.tell(showIt, "show me")
		}
		out, r2, err := s.call(true)
		if !errors.Is(err, ErrHandedOff) || r2.Stage != StageMerge || !r2.ChatShow || r2.ChatAsk != nil || s.reviews.opens != 1 || s.reviews.bases[0] != r.Base || !strings.Contains(out, "DO     merge") {
			t.Fatalf("show: stage %q show %v opens %d\n%s", r2.Stage, r2.ChatShow, s.reviews.opens, out)
		}
		if page {
			// Ended with no approval: the pull request stays open.
			s.reviews.state = ReviewEndedUnapproved
			if out, r, _ := s.call(true); r.Stage != StageWatch || r.ChatShow || len(s.forge.merged) != 0 {
				t.Fatalf("ended: stage %q\n%s", r.Stage, out)
			}
			continue
		}
		// A merge that fails is tried again on the same approval.
		s.lib = "" // no learning task in between
		s.approve()
		s.forge.mergeErr = errors.New("the host is down")
		var stop *StopError
		if out, _, err := s.call(true); !errors.As(err, &stop) || !strings.Contains(stop.Reason, "the host is down") {
			t.Fatalf("a failed merge: %v\n%s", err, out)
		}
		s.forge.mergeErr = nil
		s.call(false)
		s.merged(r.Pushed)
		if s.reviews.opens != 1 {
			t.Errorf("asked again after the approval: %d reviews", s.reviews.opens)
		}
	}
}

// TestChatMerge_LaterCommitAsksAgain: a yes counts only for the commit and the
// pull request text the question named.
func TestChatMerge_LaterCommitAsksAgain(t *testing.T) {
	change := map[string]func(*session, *Run){
		"the title": func(s *session, _ *Run) { s.write(prFile, "Retry the login twice\n\nIt retries.\n") },
		"the body":  func(s *session, _ *Run) { s.write(prFile, "Retry the login once\n\nA different body.\n") },
		"the commit": func(s *session, r *Run) {
			work(t, r, "login.go", "package login // again\n")
			commit(t, r, "Again")
			head, err := git(t.Context(), r.Worktree, "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			r.Pushed, s.forge.info.Head = head, head
			if err := s.store.Save(r); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, do := range change {
		s, r := toSmallMerge(t, Options{})
		id := s.question().ID
		s.tell(mergeIt, "yes")
		do(s, r)
		out, r, _ := s.call(true)
		if s.asks(StageMerge, 0); s.question().ID == id || len(s.forge.merged) != 0 || !strings.Contains(out, "What you were asked about changed") {
			t.Fatalf("%s: stage %q merged %v\n%s", name, r.Stage, s.forge.merged, out)
		}
		s.tell(mergeIt, "yes, that one")
		s.call(true)
		s.merged(r.Pushed)
	}
}

// TestChatMerge_FailedCheckAfterYesAsksAgain: a yes ends when the run goes
// back to the watch or starts a round, also when the round changes nothing.
func TestChatMerge_FailedCheckAfterYesAsksAgain(t *testing.T) {
	s, _ := toSmallMerge(t, Options{})
	id := s.question().ID
	s.tell(mergeIt, "yes")
	s.forge.info.Failing = []string{"ci"}
	out, r, _ := s.call(true)
	if r.Stage != StageWatch || r.MergeTree != "" || len(s.forge.merged) != 0 {
		t.Fatalf("failed check: stage %q yes %q merged %v\n%s", r.Stage, r.MergeTree, s.forge.merged, out)
	}
	if out, r, _ = s.call(true); r.Stage != StageFix {
		t.Fatalf("the round: stage %q\n%s", r.Stage, out)
	}
	if out, r, _ = s.call(true); r.Stage != StageWatch {
		t.Fatalf("nothing changed: stage %q\n%s", r.Stage, out)
	}
	out, _, _ = s.call(true)
	if s.asks(StageMerge, 0); s.question().ID == id || !strings.Contains(out, "`ci`: failed, and the code was left as it is.") {
		t.Fatalf("not asked again with what is left:\n%s", out)
	}
	s.tell(mergeIt, "merge it anyway")
	s.call(true)
	s.merged(r.Pushed)

	r = &Run{RepoState: RepoState{MergeTree: "a yes"}, ID: s.id, Size: SizeSmall}
	if err := (Deps{Store: s.store}).beginRound(r, "x", nil, true); err != nil || r.MergeTree != "" {
		t.Errorf("a round keeps the yes: %v %q", err, r.MergeTree)
	}
}

// TestExecAnswer_StaleQuestion: an answer counts only for the question it
// names, only once, and only for a question asked in the chat.
func TestExecAnswer_StaleQuestion(t *testing.T) {
	s, _ := toSmallMerge(t, Options{})
	old := s.question().ID
	for name, tc := range map[string]struct{ id, pick, words, want string }{
		"another id":  {chatQuestion + "0000", mergeIt, "yes", ErrStaleQuestion.Error()},
		"no option":   {old, "Sure", "yes", "is not an option"},
		"no words":    {old, mergeIt, " ", "say what the user wrote"},
		"another run": {old, mergeIt, "yes", "no such run"},
	} {
		run := s.id
		if name == "another run" {
			run = "r-0000"
		}
		if err := s.store.AnswerInChat(run, tc.id, tc.pick, tc.words); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s.tell(changeIt, "shorter name")
	if err := s.store.AnswerInChat(s.id, old, mergeIt, "yes"); !errors.Is(err, ErrStaleQuestion) {
		t.Errorf("answered twice: %v", err)
	}
	s.call(true) // to the build
	if err := s.store.AnswerInChat(s.id, old, mergeIt, "yes"); !errors.Is(err, ErrStaleQuestion) {
		t.Errorf("answered after the run moved on: %v", err)
	}
	s.call(true)
	s.call(true)
	s.call(true)
	s.asks(StageMerge, 0)
	if err := s.store.AnswerInChat(s.id, old, mergeIt, "yes"); !errors.Is(err, ErrStaleQuestion) {
		t.Errorf("an old answer to a new question: %v", err)
	}
	s.asks(StageMerge, 0) // and it is still open
	// A pause is the user's to answer on the page.
	q := review.QuestionSet{ID: pausedQuestion + "1", Steps: []review.QuestionStep{{ID: pausedStep, Options: []review.QuestionOption{{Label: abandonRun}}}}}
	if err := writeJSON(filepath.Join(s.store.Dir(s.id), QuestionFile), q); err != nil {
		t.Fatal(err)
	}
	if err := s.store.AnswerInChat(s.id, q.ID, abandonRun, "yes"); err == nil || !strings.Contains(err.Error(), "run's page") {
		t.Errorf("a pause answered from the chat: %v", err)
	}
}

// TestSmallRun_RiskyAsksBeforePush: a risky change asks before the push, also
// after "ask me nothing". A yes settles the risk for this work.
func TestSmallRun_RiskyAsksBeforePush(t *testing.T) {
	for _, o := range []Options{{}, {Size: SizeSmall, AskNothing: true}} {
		s, r := toSmallPush(t, o)
		if out := s.out.String(); !strings.Contains(out, "Push this change? 2 code files, 2 lines.") || !strings.Contains(out, "CI or hook change (.github/workflows/ci.yml)") {
			t.Errorf("the question:\n%s", out)
		}
		s.tell(pushIt, "push it")
		out, r2, _ := s.call(true)
		if r2.Stage != StageCommit || len(r2.openRisks()) != 0 || strings.Contains(out, "No question for you") {
			t.Fatalf("pushed: stage %q risks %v\n%s", r2.Stage, r2.openRisks(), out)
		}
		s.sendSmall(r)
		s.call(true)
		if o.AskNothing {
			// Settled at the push, so the merge has nothing to ask.
			r, _ = s.store.Load(s.id)
			s.merged(r.Pushed)
			if !strings.Contains(s.timeline(), "with no question, as you asked for this change") {
				t.Errorf("timeline:\n%s", s.timeline())
			}
			continue
		}
		s.asks(StageMerge, 0)
	}
	// Other risks: a skipped test, a lint rule turned off, no command.
	for name, files := range map[string]map[string]string{
		"a skipped test": {"a_test.go": "func TestA(t *testing.T) { t.Skip(\"later\") }\n"},
		"a lint rule":    {"b.go": "package b //nolint\n"},
		"a decision":     {"c.go": "package c\n"},
	} {
		s, r, _ := toSmallBuild(t, Options{}, nil, nil)
		work(t, r, "done.txt", "ok\n")
		for f, text := range files {
			work(t, r, f, text)
		}
		if name == "a decision" {
			s.write(decisionsFile, "- [high design] The retry sits in the client; not in the server. c.go:1\n")
		}
		if s.call(true); s.asks(StageCodeReview, 0) == nil || !strings.Contains(s.out.String(), "Look at this first:") {
			t.Errorf("%s:\n%s", name, s.out.String())
		}
	}
}

// The other answers to the push question, and work that changes after a yes.
func TestChatPush_Answers(t *testing.T) {
	s, r := toSmallPush(t, Options{})
	s.tell(changeIt, "leave the CI file")
	if out, r, _ := s.call(true); r.Stage != StageBuild || !strings.Contains(out, "a change before the push. They wrote: leave the CI file") {
		t.Fatalf("change: stage %q\n%s", r.Stage, out)
	}

	s, r = toSmallPush(t, Options{})
	id := s.question().ID
	s.tell(pushIt, "yes")
	work(t, r, "more.go", "package more\n")
	s.call(true)
	if s.asks(StageCodeReview, 0); s.question().ID == id {
		t.Error("a yes counted for other work")
	}
	// The change grows past small while the question waits: the page opens.
	work(t, r, "more.go", "package more\n"+lines("grown", smallLines))
	s.tell(pushIt, "yes")
	if out, r, _ := s.call(true); r.Stage != StageCodeReview || r.ChatAsk != nil || s.reviews.opens != 1 || r.Size != SizeLarge {
		t.Fatalf("grown: stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
	if _, ok := s.store.PendingQuestion(s.id); ok {
		t.Error("the question still waits beside the page")
	}

	s, _ = toSmallPush(t, Options{})
	s.tell(showIt, "show me")
	if out, r, _ := s.call(true); r.Stage != StageCodeReview || !r.ChatShow || s.reviews.opens != 1 || !strings.Contains(out, "DO     code-review") {
		t.Fatalf("show: stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
	// Ended with no approval, the chat asks again.
	s.reviews.state = ReviewEndedUnapproved
	s.call(true)
	s.call(false)
	s.asks(StageCodeReview, 1)
	s.tell(showIt, "once more")
	_, r, _ = s.call(true)
	s.lib = "" // no learning task between the approval and the next step
	s.approve()
	for _, c := range r.openRisks() {
		s.reviews.cards = map[string][]string{c.ID: {briefFine}}
	}
	if out, r, _ := s.call(true); r.Stage != StageCommit || r.ChatShow || len(r.openRisks()) != 0 {
		t.Fatalf("approved: stage %q\n%s", r.Stage, out)
	}
}

// A reply that others will read is asked about, with the code or alone.
func TestChatPush_Reply(t *testing.T) {
	for _, code := range []bool{true, false} {
		s, r := toSmallMerge(t, Options{})
		s.tell(notYet, "wait")
		s.forge.info.Items = []PRItem{{Key: "c9", Author: "ann", Body: "Why once?"}}
		s.call(true)
		out, r, _ := s.call(true)
		if r.Stage != StageFix || r.BotRound {
			t.Fatalf("stage %q\n%s", r.Stage, out)
		}
		if code {
			work(t, r, "login.go", "package login // once\n")
			s.write(commitMsgName(r), "Say why\n")
		}
		s.write(repliesFile, "Once is enough.\n")
		s.call(true)
		stage := StagePushReview
		if code {
			stage = StageCodeReview
		}
		s.asks(stage, 0)
		if !strings.Contains(s.out.String(), "Once is enough.") {
			t.Errorf("the question does not show the reply:\n%s", s.out.String())
		}
		s.tell(map[bool]string{true: pushIt, false: postIt}[code], "fine")
		out, r, _ = s.call(true)
		if r.Stage != StageWatch || len(s.forge.comments) != 1 || s.forge.comments[0] != "Once is enough." || s.reviews.opens != 0 {
			t.Fatalf("code %v: stage %q comments %q opens %d\n%s", code, r.Stage, s.forge.comments, s.reviews.opens, out)
		}
	}
}

// TestAskNothing_BotFixSkipsTestAsks: with "ask me nothing" a change with no
// risk merges with no question. A bot's fix that skips a test asks.
func TestAskNothing_BotFixSkipsTestAsks(t *testing.T) {
	o := Options{Size: SizeSmall, AskNothing: true}
	to := func(o Options, lines string) (*session, *Run) {
		s, r, _ := toSmallBuild(t, o, nil, nil)
		work(t, r, "done.txt", "ok\n")
		work(t, r, "login.go", "package login\n"+lines)
		s.call(true)
		return s, s.sendSmall(r)
	}
	s, r := to(o, "")
	if _, _, err := s.call(true); err != nil {
		t.Fatal(err)
	}
	s.merged(r.Pushed)

	s, r = to(o, "")
	s.forge.info.Items = []PRItem{bot("c1")}
	s.call(true)
	work(t, r, "login_test.go", "func TestLogin(t *testing.T) { t.Skip(\"flaky\") }\n")
	commit(t, r, "Skip the flaky test")
	out, r, _ := s.call(true)
	if r.Stage != StageWatch || r.Pushed == r.Opened {
		t.Fatalf("the fix: stage %q\n%s", r.Stage, out)
	}
	s.forge.info.Head = r.Pushed
	out, _, _ = s.call(true)
	s.asks(StageMerge, 0)
	for _, want := range []string{"skipped test (login_test.go:1)", "Pushed since the first push:\n", "Skip the flaky test"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	// Over the limits, or with something left on the pull request, it asks too.
	s, _ = to(o, lines("grown", smallLines))
	out, _, _ = s.call(true)
	if s.asks(StageMerge, 0); !strings.Contains(out, "It is over the limits for small") {
		t.Errorf("over the limits:\n%s", out)
	}
	s, r = to(o, "")
	r.Seen = append(r.Seen, checkKey(r, "ci", r.Pushed)) // a round left it as it is
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.forge.info.Failing = []string{"ci"}
	out, _, _ = s.call(true)
	if s.asks(StageMerge, 0); !strings.Contains(out, "Not dealt with yet") {
		t.Errorf("a failed check:\n%s", out)
	}
}

// Headless there is no chat: the question waits on the run's page, announced
// as any stop is. With no page, the review pages open as before.
func TestChatAsk_Headless(t *testing.T) {
	for _, page := range []bool{true, false} {
		s, _, _ := toSmallBuild(t, Options{}, nil, nil)
		s.page = page
		s.forge.info = PRInfo{State: "OPEN"}
		a := &scripted{t: t, s: s}
		done := make(chan struct{})
		if page {
			go func() {
				defer close(done)
				for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
					if q, ok := s.store.PendingQuestion(s.id); ok {
						_ = s.store.AnswerQuestion(s.id, q.ID, func(string) StepPick { return StepPick{Picked: []string{mergeIt}} })
						return
					}
				}
			}()
		} else {
			close(done)
		}
		watched := agentFunc(a.Do)
		s.forge.head = func() string { r, _ := s.store.Load(s.id); return r.Pushed }
		out, r, err, _ := s.headless(watched)
		<-done
		if err != nil || r.Stage != StageDone || len(s.forge.merged) != 1 || (s.reviews.opens == 0) != page {
			t.Fatalf("page %v: stage %q err %v opens %d\n%s", page, r.Stage, err, s.reviews.opens, out)
		}
		if page && !strings.Contains(out, "READY  http://100.64.0.1:4000/?token=page") {
			t.Errorf("the page's link is not announced:\n%s", out)
		}
	}
}

// smallPushed takes a small run with files over a login to its open pull request.
func smallPushed(t *testing.T, o Options, had map[string]string, facts map[string]any, files map[string]string) (*session, *Run) {
	t.Helper()
	s, r, _ := toSmallBuild(t, o, had, facts)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	for name, text := range files {
		work(t, r, name, text)
	}
	s.call(true)
	return s, s.sendSmall(r)
}

// botFix has a bot say key, and the agent push the fix do makes.
func (s *session) botFix(key string, do func(r *Run)) *Run {
	s.t.Helper()
	s.forge.info.Items = append(s.forge.info.Items, bot(key))
	out, r, _ := s.call(true)
	if r.Stage != StageFix {
		s.t.Fatalf("no round: stage %q\n%s", r.Stage, out)
	}
	do(r)
	commit(s.t, r, "Make the test pass")
	pushed := r.Pushed
	if out, r, _ = s.call(true); r.Stage != StageWatch || r.Pushed == pushed {
		s.t.Fatalf("the fix: stage %q\n%s", r.Stage, out)
	}
	s.forge.info.Head = r.Pushed
	return r
}

// An answer that is no yes ends "ask me nothing": the next commit is asked
// about.
func TestAskNothing_EndsWithNoYes(t *testing.T) {
	o := Options{Size: SizeSmall, AskNothing: true}
	asked := func() (*session, *Run) {
		s, r := smallPushed(t, o, nil, nil, nil)
		r.Seen = append(r.Seen, checkKey(r, "ci", r.Pushed)) // a round left it as it is
		if err := s.store.Save(r); err != nil {
			t.Fatal(err)
		}
		s.forge.info.Failing = []string{"ci"}
		s.call(true)
		return s, s.asks(StageMerge, 0)
	}
	s, _ := asked()
	s.tell(notYet, "do not merge this before I have looked at it")
	s.call(true)
	s.forge.info.Failing = nil
	s.botFix("c1", func(r *Run) { work(t, r, "login.go", "package login // fixed\n") })
	s.call(true)
	if r := s.asks(StageMerge, 0); r.AskNothing || !strings.Contains(s.timeline(), "handcar asks you before the merge from now on") {
		t.Errorf("not yet: %v\n%s", r.AskNothing, s.timeline())
	}

	s, r := asked()
	s.tell(changeIt, "name it retryOnce")
	s.call(true)
	work(t, r, "login.go", "package login // retryOnce\n")
	s.call(true)
	s.forge.info.Failing = nil
	commit(t, r, "Rename it")
	s.call(true)
	r, _ = s.store.Load(s.id)
	s.forge.info.Head = r.Pushed
	s.call(true)
	s.asks(StageMerge, 0)

	// So does a review they asked for and ended without approving.
	s, _ = asked()
	s.tell(showIt, "show me")
	s.call(true)
	s.reviews.state = ReviewEndedUnapproved
	if out, r, _ := s.call(true); r.AskNothing || r.Stage != StageWatch {
		t.Errorf("ended: stage %q\n%s", r.Stage, out)
	}
}

// "Ask me nothing" merges only what a command checked.
func TestAskNothing_UncheckedAsks(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{Size: SizeSmall, AskNothing: true}, nil, map[string]any{"done": []string{"It works."}})
	work(t, r, "login.go", "package login\n")
	s.call(true)
	s.asks(StageCodeReview, 0)
	s.tell(pushIt, "push")
	s.call(true)
	s.sendSmall(r)
	s.call(true)
	if s.asks(StageMerge, 0); len(s.forge.merged) != 0 || !strings.Contains(s.out.String(), "No command checked this work.") {
		t.Errorf("merged %v\n%s", s.forge.merged, s.out.String())
	}
}

// A test that goes away asks first: a whole file deleted before the push, and
// one that a fix on the pull request guts or deletes after the same pull
// request added it.
func TestSmallRun_LostTestAsks(t *testing.T) {
	const check = "package login\n\nfunc TestLogin(t *testing.T) {\n\tt.Fatal(\"no\")\n}\n"
	o := Options{Size: SizeSmall, AskNothing: true}
	s, r, _ := toSmallBuild(t, o, map[string]string{"login_test.go": check}, nil)
	work(t, r, "done.txt", "ok\n")
	if err := os.Remove(filepath.Join(r.Worktree, "login_test.go")); err != nil {
		t.Fatal(err)
	}
	s.call(true)
	if s.asks(StageCodeReview, 0); !strings.Contains(s.out.String(), "deleted file (login_test.go)") {
		t.Errorf("a deleted test:\n%s", s.out.String())
	}
	s.tell(pushIt, "fine")
	if _, r, _ = s.call(true); r.Stage != StageCommit || len(r.openRisks()) != 0 {
		t.Errorf("settled: stage %q risks %v", r.Stage, r.openRisks())
	}

	// Moved unchanged, it is no lost test. Moved to a name that no runner
	// reads, it is.
	for to, asks := range map[string]bool{"auth_test.go": false, "login_test.go.off": true} {
		s, r, _ := toSmallBuild(t, o, map[string]string{"login_test.go": check}, nil)
		work(t, r, "done.txt", "ok\n")
		if err := os.Rename(filepath.Join(r.Worktree, "login_test.go"), filepath.Join(r.Worktree, to)); err != nil {
			t.Fatal(err)
		}
		if _, r, _ = s.call(true); (r.ChatAsk != nil) != asks {
			t.Errorf("moved to %s: asked %v\n%s", to, r.ChatAsk, s.out.String())
		}
	}

	gut := func(r *Run) { work(t, r, "login_test.go", "package login\n\nfunc TestLogin(t *testing.T) {\n}\n") }
	remove := func(r *Run) {
		if err := os.Remove(filepath.Join(r.Worktree, "login_test.go")); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		had  string // the test as the base has it
		fix  func(*Run)
		want string
	}{
		"gutted":          {"", gut, "removed assertion (login_test.go): An earlier commit of this pull request had this assertion"},
		"deleted":         {"", remove, "had this test, and the work deletes it: login_test.go."},
		"back to nothing": {"package login\n\nfunc TestLogin(t *testing.T) {\n}\n", gut, "(login_test.go)"},
	} {
		t.Run(name, func(t *testing.T) {
			var had map[string]string
			if tc.had != "" {
				had = map[string]string{"login_test.go": tc.had}
			}
			s, _ := smallPushed(t, o, had, nil, map[string]string{"login_test.go": check})
			r := s.botFix("c1", tc.fix)
			s.call(true)
			if s.asks(StageMerge, 0); !strings.Contains(s.out.String(), tc.want) {
				t.Fatalf("no %q in:\n%s", tc.want, s.out.String())
			}
			s.tell(mergeIt, "yes")
			s.call(true)
			s.merged(r.Pushed)
		})
	}
	// One that stays, or changes to another check, asks nothing.
	s, _ = smallPushed(t, o, nil, nil, map[string]string{"login_test.go": check})
	r = s.botFix("c1", func(r *Run) { work(t, r, "login_test.go", strings.Replace(check, "no", "not in", 1)) })
	s.call(true)
	s.merged(r.Pushed)
}

// After "Not yet", every answer to a pause that goes on has the chat ask about
// the merge again.
func TestChatMerge_AsksAgainAfterAPause(t *testing.T) {
	for name, tc := range map[string]struct {
		pick string
		at   Stage // where the run paused
	}{
		"no round limit":     {noRoundLimit, StageWatch},
		"carry on":           {giveInstructions, StageWatch},
		"when checks pass":   {keepWatching, StageFix},
		"merge now, on page": {mergeNow, StageFix},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := toSmallMerge(t, Options{})
			s.tell(notYet, "wait")
			_, r, _ := s.call(true)
			if r.MergeDeclined == "" {
				t.Fatal("not declined")
			}
			s.page = true
			r.Stage, r.PausedAt, r.PausedReason, r.Handed = StagePaused, tc.at, "It needs you.", false
			if tc.at == StageWatch {
				r.MaxRounds, r.Rounds = "1", 1
			}
			if err := s.store.Save(r); err != nil {
				t.Fatal(err)
			}
			answered := make(chan struct{})
			go func() {
				defer close(answered)
				for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
					if q, ok := s.store.PendingQuestion(s.id); ok {
						_ = s.store.AnswerQuestion(s.id, q.ID, func(string) StepPick { return StepPick{Picked: []string{tc.pick}} })
						return
					}
				}
			}()
			out, r, _ := s.call(false)
			<-answered
			if r.MergeDeclined != "" {
				t.Fatalf("stage %q still declined\n%s", r.Stage, out)
			}
			if r.Stage == StageWatch {
				s.call(true)
			}
			s.asks(StageMerge, 0)
		})
	}
}

// The build that changes a reply is told where the reply is.
func TestChatReply_ChangeNamesTheFile(t *testing.T) {
	for _, code := range []bool{true, false} {
		s, _ := toSmallMerge(t, Options{})
		s.tell(notYet, "wait")
		s.forge.info.Items = []PRItem{{Key: "c9", Author: "ann", Body: "Why once?"}}
		s.call(true)
		_, r, _ := s.call(true)
		if code {
			work(t, r, "login.go", "package login // once\n")
			s.write(commitMsgName(r), "Say why\n")
		}
		s.write(repliesFile, "Once is enough.\n")
		s.call(true)
		s.tell(changeIt, "say it more politely")
		out, r, _ := s.call(true)
		if r.Stage != StageBuild || !strings.Contains(out, "say it more politely") || !strings.Contains(out, filepath.Join(s.store.Dir(s.id), repliesFile)) {
			t.Errorf("code %v: stage %q\n%s", code, r.Stage, out)
		}
	}
}

// A run can be abandoned or detached while a call waits for the answer.
func TestChatAsk_CloseWhileItWaits(t *testing.T) {
	for _, stage := range []Stage{StageAbandoned, StageDetached} {
		s, _ := toSmallMerge(t, Options{})
		if ok, err := s.store.RequestClose(s.id, stage); !ok || err != nil {
			t.Fatalf("request: %v %v", ok, err)
		}
		out, r, err := s.call(true)
		if err != nil || r.Stage != stage || r.ChatAsk != nil || len(s.forge.merged) != 0 || !strings.Contains(out, "The pull request stays open") {
			t.Fatalf("%s: stage %q err %v\n%s", stage, r.Stage, err, out)
		}
		if _, ok := s.store.PendingQuestion(s.id); ok {
			t.Error("the closed run still asks")
		}
	}
	// At work, nothing looks for the request.
	s, _, _ := toSmallBuild(t, Options{}, nil, nil)
	if ok, err := s.store.RequestClose(s.id, StageAbandoned); ok || err != nil {
		t.Errorf("during a build: %v %v", ok, err)
	}
}

// The commit task of a small change does not say that anybody approved it.
func TestSmallRun_CommitTask(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{}, nil, nil)
	work(t, r, "done.txt", "ok\n")
	out, r, _ := s.call(true)
	if r.Stage != StageCommit || strings.Contains(out, "The reviewer approved the work") || strings.Contains(out, "their approval there merges it") || !strings.Contains(out, "Their yes merges it.") {
		t.Errorf("stage %q\n%s", r.Stage, out)
	}
}

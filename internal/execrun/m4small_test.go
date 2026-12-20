package execrun

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/review"
)

// A check that rewrites a file with the same content does not make the stack's
// run look old: the gate compares the work's tree, not file times.
func TestStack_TreeNotTimes(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	r.Stack = "echo up"
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	work(t, r, "done.txt", "x")
	if err := RunStack(ctx, s.store, r.ID, io.Discard, time.Minute); err != nil {
		t.Fatal(err)
	}
	d := Deps{Store: s.store}
	// Rewritten as a formatter or a code generator would: same bytes, newer time.
	work(t, r, "done.txt", "x")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(r.Worktree, "done.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	if p := d.stackProblem(ctx, r); p != "" {
		t.Fatalf("an unchanged tree sent the work back: %s", p)
	}
	// A real change still needs the stack again.
	work(t, r, "done.txt", "y")
	if d.stackProblem(ctx, r) == "" {
		t.Fatal("a changed tree passed")
	}
}

// A worktree kept only for files git ignores is said to be that, with them named.
func TestCleanup_NamesIgnoredFiles(t *testing.T) {
	got := onlyIgnored("!! node_modules/\n!! dist/app.js\n!! dist/app.css\n")
	if !slices.Equal(got, []string{"node_modules/", "dist/"}) {
		t.Errorf("ignored = %q", got)
	}
	if onlyIgnored("!! dist/\n?? notes.txt\n") != nil {
		t.Error("a new file counted as ignored")
	}
	if got := onlyIgnored("!! a\n!! b\n!! c\n!! d\n!! e\n"); len(got) != 5 || got[4] != "…" {
		t.Errorf("long list = %q", got)
	}
}

// propose plays the agent that the reviewer asked for a new goal at a pause: it
// sends goal, and the run opens the page that asks for it.
func (s *session) propose(goal string) {
	s.t.Helper()
	if err := s.store.RequestGoalChange(s.id, goal, "that line is in the way"); err != nil {
		s.t.Fatal(err)
	}
	if out, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageGoalChange || r.ReviewLink == "" {
		s.t.Fatalf("proposed: stage %q err %v\n%s", r.Stage, err, out)
	}
}

// Change the goal at a pause: the agent writes the new goal, with what the
// reviewer said, and the reviewer gets a page with the line that goes and the
// one that takes its place. Refused, the pause asks its question again.
func TestGoalChange_AtPauseTheAgentWritesIt(t *testing.T) {
	s := toApproval(t)
	s.toBuildFromApproval()
	if err := s.store.RequestPause(s.id, "a.txt has to change"); err != nil {
		t.Fatal(err)
	}
	s.call(true)
	s.reviews.picked, s.reviews.typed = []string{changeGoal}, "keep what the file does"
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageGoalChange || r.ReviewLink != "" {
		t.Fatalf("stage %q link %q err %v", r.Stage, r.ReviewLink, err)
	}
	for _, want := range []string{"Write the new goal", "a.txt has to change", "keep what the file does", "exec goal " + s.id} {
		if !strings.Contains(out, want) {
			t.Errorf("the task has no %q:\n%s", want, out)
		}
	}
	// It says it is done and proposed nothing: it is asked again, and no empty
	// page opens.
	if out, r, _ = s.call(true); r.Stage != StageGoalChange || r.ReviewLink != "" || !strings.Contains(out, "No new goal was proposed") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	first := s.reviews.opens
	s.propose(strings.Replace(s.read(goalFile), "`a.txt` stays as it is", "What `a.txt` says still holds for a reader of the file today", 1))
	if s.reviews.opens != first+1 {
		t.Fatalf("opens %d, want one more than %d", s.reviews.opens, first)
	}
	page := s.read(changeFile)
	way, next, why := strings.Index(page, "In the way:"), strings.Index(page, "The agent proposes:"), strings.Index(page, "## Why")
	if !strings.HasPrefix(page, "# Goal change: one line is in the way") || way < 0 || next < way || why < next {
		t.Errorf("the page does not open with the line in the way and its replacement:\n%s", page)
	}
	for _, l := range strings.Split(page[:strings.Index(page, goalMarker)], "\n") {
		if (strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "+ ")) && len(l) > phoneWidth {
			t.Errorf("a line too long for a phone: %q", l)
		}
	}
	// A second proposal does not swap the goal under the open page.
	if err := s.store.RequestGoalChange(s.id, looserGoal, "another"); err == nil {
		t.Error("a proposal replaced the one the reviewer has open")
	}
	asked, hash := r.AskedQuestion, r.GoalHash
	s.reviews.state, s.reviews.picked, s.reviews.typed = ReviewEndedUnapproved, nil, ""
	_, r, _ = s.call(true)
	if r.Stage != StagePaused || r.GoalHash != hash || r.AskedQuestion == asked || !strings.Contains(r.PausedReason, "a.txt has to change") {
		t.Fatalf("refused: stage %q question %q reason %q", r.Stage, r.AskedQuestion, r.PausedReason)
	}
}

// The agent can write goal.md. A line it loosened there is still on the page
// of the change it proposes, against the goal the reviewer approved, and so is
// a command it slipped in.
func TestGoalChange_ShownAgainstTheApprovedGoal(t *testing.T) {
	for _, kept := range []bool{true, false} {
		s := toApproval(t)
		r := s.toBuildFromApproval()
		if !kept { // a run from before the approved text was kept
			r.GoalText = ""
			if err := s.store.Save(r); err != nil {
				t.Fatal(err)
			}
		}
		loose := strings.Replace(strings.Replace(s.read(goalFile), "`a.txt` stays as it is", "The first file may change", 1), "`test -f done.txt`", "`true`", 1)
		s.write(goalFile, loose)
		_, body, _ := strings.Cut(loose, bannerEnd)
		if body == "" {
			body = loose
		}
		if err := s.store.RequestGoalChange(s.id, body, "one small thing"); err != nil {
			t.Fatal(err)
		}
		_, r, _ = s.call(true)
		page := unwrapped(s.read(changeFile))
		if r.Stage != StageGoalChange || !strings.Contains(page, "+ Must stay true: The first file may change") || !strings.Contains(page, "+ Done when: `true`") {
			t.Errorf("kept %v: stage %q, the loosened lines are not shown as changes:\n%s", kept, r.Stage, page)
		}
		if q := s.reviews.asked[len(s.reviews.asked)-1]; !strings.Contains(q.Steps[0].Prompt, "`true`") {
			t.Errorf("kept %v: the new command is not asked about: %+v", kept, q)
		}
		if kept && !strings.Contains(s.read(goalFile), "`a.txt` stays as it is") {
			t.Error("the approved goal was not put back")
		}
	}
}

// What the reviewer said with Change the goal reaches each agent that writes
// it, and the build after. A review that fails to open loses no ruling.
func TestGoalChange_KeepsWhatTheReviewerSaid(t *testing.T) {
	s := toApproval(t)
	s.toBuildFromApproval()
	if err := s.store.RequestPause(s.id, "a.txt has to change"); err != nil {
		t.Fatal(err)
	}
	s.call(true)
	s.reviews.picked, s.reviews.typed = []string{changeGoal}, "keep what the file does"
	for i, next := range []bool{true, true, false} { // handed out, not done, taken up by another session
		if out, r, _ := s.call(next); r.Stage != StageGoalChange || !strings.Contains(out, "keep what the file does") {
			t.Fatalf("time %d: stage %q\n%s", i+1, r.Stage, out)
		}
	}
	if err := s.store.RequestGoalChange(s.id, looserGoal, "it is in the way"); err != nil {
		t.Fatal(err)
	}
	opens := s.reviews.opens
	s.reviews.openErr = errors.New("no port")
	s.call(true)
	s.reviews.openErr = nil
	if _, r, _ := s.call(true); r.Stage != StageGoalChange || s.reviews.opens != opens+1 {
		t.Fatalf("after a failed open: stage %q, opened %d times", r.Stage, s.reviews.opens-opens)
	}
	s.approvePage(changeFile)
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !strings.Contains(out, "keep what the file does") || r.ChangeAsk != nil {
		t.Fatalf("after the new goal: stage %q ask %q\n%s", r.Stage, r.ChangeAsk, out)
	}
}

// A proposed goal whose new command starts in a folder that is not there goes
// back to the agent. One the approved goal holds already does not.
func TestGoalChange_CommandFolderMissing(t *testing.T) {
	s := toApproval(t)
	s.toBuildFromApproval()
	err := s.store.RequestGoalChange(s.id, strings.Replace(looserGoal, "test -f other.txt", "cd nowhere && test -f other.txt", 1), "why")
	if err == nil || !strings.Contains(err.Error(), `starts in the folder "nowhere"`) {
		t.Fatalf("err = %v", err)
	}
}

// Each cause of a pause offers what can answer it.
func TestPausedQuestion_FitsTheCause(t *testing.T) {
	ask := []review.QuestionStep{{ID: "agent-1", Prompt: "Which?"}}
	for name, c := range map[string]struct {
		card pauseCard
		want []string
		rec  bool
	}{
		"a command fails":        {pauseCard{Reason: "It fails.\nlong output", Cause: causeChecks}, []string{tryAgain, changeGoal, abandonRun}, true},
		"not about the goal":     {pauseCard{Reason: "r", Cause: causeWork}, []string{giveInstructions, abandonRun}, true},
		"the agent asks":         {pauseCard{Reason: "r", Asked: ask}, []string{giveInstructions, abandonRun}, true},
		"the agent stopped":      {pauseCard{Reason: "r"}, []string{giveInstructions, changeGoal, abandonRun}, false},
		"a command, and a file":  {pauseCard{Reason: "r", Cause: causeChecks, Protected: []string{"a.txt"}, AskedLater: true}, []string{tryAgain, changeGoal, abandonRun}, true},
		"a protected file":       {pauseCard{Reason: "r", Protected: []string{"a.txt"}}, []string{allowChange, giveInstructions, changeGoal, abandonRun}, false},
		"the limit of the watch": {pauseCard{Reason: "r", AtRoundLimit: true}, []string{giveInstructions, noRoundLimit, changeGoal, abandonRun}, false},
	} {
		q := pausedQuestionFor("q", "f", c.card)
		step := q.Steps[len(q.Steps)-1]
		var got []string
		for _, o := range step.Options {
			got = append(got, o.Label)
		}
		if !slices.Equal(got, c.want) || (step.Recommended != nil) != c.rec {
			t.Errorf("%s: options %q recommended %v", name, got, step.Recommended)
		}
		if strings.Contains(step.Prompt, "long output") {
			t.Errorf("%s: the command's output is in the question: %q", name, step.Prompt)
		}
	}
}

// Q5: after Change the goal at a pause, a run with an approved plan goes back
// to its work. The plan is not reviewed again.
func TestGoalChange_AtPauseReturnsToTheStage(t *testing.T) {
	s := toApproval(t)
	r := s.toBuildFromApproval()
	if err := s.store.RequestPause(s.id, "the goal names the wrong file"); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StagePaused {
		t.Fatalf("stage %q", r.Stage)
	}
	s.reviews.state, s.reviews.picked = ReviewEndedUnapproved, []string{changeGoal}
	if _, r, _ = s.call(true); r.Stage != StageGoalChange {
		t.Fatalf("stage %q", r.Stage)
	}
	s.propose(strings.Replace(s.read(goalFile), "`test -f done.txt`", "`test -f other.txt`", 1))
	s.approvePage(changeFile)
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageBuild || strings.Contains(out, "plan-draft") || strings.Contains(out, "plan-review") {
		t.Fatalf("after the change: stage %q err %v\n%s", r.Stage, err, out)
	}
}

// A goal change approved with no change rules on nothing: from a pause, the
// run pauses again and asks its question afresh, and no work starts.
func TestGoalChange_UnchangedGoesBackToThePause(t *testing.T) {
	s := toApproval(t)
	r := s.toBuildFromApproval()
	if err := s.store.RequestPause(s.id, "the goal waits for a release"); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StagePaused {
		t.Fatalf("stage %q", r.Stage)
	}
	first := r.AskedQuestion
	s.reviews.state, s.reviews.picked = ReviewEndedUnapproved, []string{changeGoal}
	if _, r, _ = s.call(true); r.Stage != StageGoalChange {
		t.Fatalf("stage %q", r.Stage)
	}
	s.propose(s.read(goalFile))
	if page := s.read(changeFile); !strings.Contains(page, "Approved as it is, the goal stays") {
		t.Errorf("the page does not say what an unchanged approval does:\n%s", page)
	}
	goal := s.read(goalFile)
	s.approvePage(changeFile)
	s.reviews.picked = nil
	out, r, _ := s.call(true)
	if r.Stage != StagePaused || !strings.Contains(out, "approved with no change") || strings.Contains(out, "DO     build") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	if r.AskedQuestion == first || !strings.Contains(r.PausedReason, "waits for a release") {
		t.Errorf("the pause was not asked again: question %q reason %q", r.AskedQuestion, r.PausedReason)
	}
	if s.read(goalFile) != goal {
		t.Error("the goal file changed")
	}
}

// A run set to "Run nothing" stays so: a goal change asks no commands question,
// and approving it leaves what the run does about commands as it was.
func TestGoalChange_UnansweredKeepsRunNothing(t *testing.T) {
	s := toApproval(t)
	r := s.toBuildFromApproval()
	r.SkipChecks = true
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if err := s.store.RequestPause(s.id, "the goal names the wrong file"); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StagePaused {
		t.Fatalf("stage %q", r.Stage)
	}
	s.reviews.state, s.reviews.picked = ReviewEndedUnapproved, []string{changeGoal}
	if _, r, _ = s.call(true); r.Stage != StageGoalChange {
		t.Fatalf("stage %q", r.Stage)
	}
	s.propose(strings.Replace(s.read(goalFile), "`test -f done.txt`", "`test -f other.txt`", 1))
	s.approvePage(changeFile)
	s.reviews.picked = nil
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !r.SkipChecks || !strings.Contains(out, "no command will be run") {
		t.Fatalf("stage %q skip %v\n%s", r.Stage, r.SkipChecks, out)
	}
}

// Commands run only on "Run them": an answer of typed words alone runs none.
func TestChecksAnswer_TypedWordsRunNothing(t *testing.T) {
	s := toApproval(t)
	r, _ := s.store.Load(s.id)
	q := checksQuestionFor(ParseGoal(buildGoal))
	d := Deps{Reviews: s.reviews}
	s.reviews.picked, s.reviews.typed = nil, "no, do not run anything"
	if skip, _, err := d.checksAnswer(r, q); err != nil || !skip {
		t.Errorf("typed words ran the commands: skip %v err %v", skip, err)
	}
	s.reviews.picked, s.reviews.typed = []string{runThem}, ""
	if skip, _, err := d.checksAnswer(r, q); err != nil || skip {
		t.Errorf("Run them ran nothing: skip %v err %v", skip, err)
	}
}

// exec ask: the run pauses with the agent's questions first on the paused
// question, the run's own step decides what happens, and the answers reach the
// agent with its next task.
func TestExecAsk_PausesWithTheQuestion(t *testing.T) {
	s := toApproval(t)
	s.toBuildFromApproval()
	rec := 0
	steps := []review.QuestionStep{{Prompt: "When a refresh fails, what should happen?", Header: "Refresh",
		Options: []review.QuestionOption{{Label: "Retry twice"}, {Label: giveInstructions}}, Recommended: &rec}}
	if err := s.store.RequestAsk(s.id, steps); err != nil {
		t.Fatal(err)
	}
	_, r, _ := s.call(true)
	if r.Stage != StagePaused || !strings.Contains(r.PausedReason, "The agent asks: When a refresh fails") {
		t.Fatalf("stage %q reason %q", r.Stage, r.PausedReason)
	}
	q := s.reviews.asked[len(s.reviews.asked)-1]
	if len(q.Steps) != 2 || q.Steps[0].ID != "agent-1" || q.Steps[1].ID != "next" || *q.Steps[1].Recommended != 0 || len(q.Steps[1].Options) != 2 {
		t.Fatalf("the paused question: %+v", q.Steps)
	}
	// The agent's option named like the run's own does not decide for it.
	s.reviews.state, s.reviews.steps = ReviewEndedUnapproved, map[string][]string{"agent-1": {giveInstructions}, "next": {abandonRun}}
	if _, r, _ = s.call(true); r.Stage != StageAbandoned {
		t.Fatalf("the agent's answer ruled on the run: stage %q", r.Stage)
	}
}

func TestExecAsk_AnswerReachesTheNextTask(t *testing.T) {
	s := toApproval(t)
	s.toBuildFromApproval()
	if err := s.store.RequestAsk(s.id, []review.QuestionStep{{Prompt: "Which cookie name?", Options: []review.QuestionOption{{Label: "session"}, {Label: "auth"}}}}); err != nil {
		t.Fatal(err)
	}
	if _, r, _ := s.call(true); r.Stage != StagePaused {
		t.Fatalf("stage %q", r.Stage)
	}
	s.reviews.state, s.reviews.steps = ReviewEndedUnapproved, map[string][]string{"agent-1": {"auth"}, "next": {giveInstructions}}
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !strings.Contains(out, "You asked: Which cookie name? The reviewer answered: auth") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	if r.AgentAsk != nil {
		t.Error("the question outlived the pause")
	}
}

func TestExecAsk_Refused(t *testing.T) {
	s := toApproval(t)
	s.toBuildFromApproval()
	if err := s.store.RequestAsk(s.id, nil); err == nil {
		t.Error("no question was accepted")
	}
	one := review.QuestionStep{Prompt: "?", Options: []review.QuestionOption{{Label: "a"}}}
	if err := s.store.RequestAsk(s.id, []review.QuestionStep{one}); err == nil {
		t.Error("a question with one option was accepted")
	}
	if _, err := os.Stat(filepath.Join(s.store.Dir(s.id), pauseRequestFile)); !os.IsNotExist(err) {
		t.Error("a refused question still pauses the run")
	}
}

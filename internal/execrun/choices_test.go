package execrun

import (
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/review"
)

const choicePlan = "# Plan\n\nRetry in the refresh call.\n\n## Choices\n\n" +
	"- [high] How often does the login retry? | Twice (recommended) | Three times\n" +
	"- [medium] Where is the count kept? | In the session | In a cookie (recommended)\n\n" +
	"## Constraints\n\n- Keep `a.txt` small.\n"

func TestPlanChoices_Parse(t *testing.T) {
	cs, problems := planChoices(choicePlan)
	if problems != nil || len(cs) != 2 {
		t.Fatalf("choices %+v, problems %v", cs, problems)
	}
	if c := cs[1]; c.N != 2 || c.Level != review.LevelMedium || c.Prompt != "Where is the count kept?" || !slices.Equal(c.Options, []string{"In the session", "In a cookie"}) || c.Rec != 1 {
		t.Errorf("choice 2 = %+v", c)
	}
	// A line with one option cannot be asked: the draft goes back.
	if _, problems = planChoices("## Choices\n- [high] Which one? | Only this\n"); len(problems) != 1 || !strings.Contains(problems[0], "two to four options") {
		t.Errorf("problems = %v", problems)
	}
	// A level line outside the part is not a choice.
	if cs, _ = planChoices("## Steps\n- [high] Not a choice | a | b\n"); cs != nil {
		t.Errorf("choices outside the part: %+v", cs)
	}
}

// The plan's choices are asked on the goal and plan page, each on its line.
// The build task carries the answers. A decision the agent marks with an
// choice of the plan is listed at the code review and not asked, whether the
// reviewer answered it or left it open; a mark for one the plan never listed is
// asked.
func TestBuild_PlanChoicesAskedOnce(t *testing.T) {
	s := approvalOn(t, "", "", buildGoal, choicePlan)
	var asked []review.QuestionSet
	for _, q := range s.reviews.asked {
		if strings.HasPrefix(q.ID, choiceQuestion) {
			asked = append(asked, q)
		}
	}
	if len(asked) != 2 || asked[0].Level != review.LevelHigh || asked[0].FromLine == 0 || *asked[0].Steps[0].Recommended != 0 || asked[1].Steps[0].Options[1].Label != "In a cookie" {
		t.Fatalf("asked %+v", asked)
	}
	if line := strings.Split(s.read(approvalFile), "\n")[asked[0].FromLine-1]; !strings.Contains(line, "How often does the login retry?") {
		t.Errorf("choice 1 is on the line %q", line)
	}
	// The reviewer answers the first, and leaves the second open.
	s.reviews.cards = map[string][]string{asked[0].ID: {"Three times"}}
	s.approvePage(approvalFile)
	out, r := s.next()
	if r.Stage != StageBuild || len(r.Choices) != 2 || r.Choices[0].Answer != "Three times" || r.Choices[1].Answer != "" {
		t.Fatalf("stage %q choices %+v", r.Stage, r.Choices)
	}
	for _, want := range []string{"choice 1: How often does the login retry? The reviewer chose: Three times", "choice 2: Where is the count kept? Not answered. Take the option you recommended (In a cookie)", "[choice 1] What you built."} {
		if !strings.Contains(out, want) {
			t.Errorf("the build task has no %q:\n%s", want, out)
		}
	}
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 3\nvar where = 1\nvar x = 2\n")
	s.write(decisionsFile, "- [choice 1] The login retries three times. login.go:3\n"+
		"- [choice 2] The count is in a cookie. login.go:4\n"+
		"- [choice 7] Dropped the old page. login.go:5\n"+
		"- [choice 1] Also removed the lockout. login.go:5\n"+
		"- [low] A helper. login.go:1\n")
	if _, r = s.next(); r.Stage != StageCodeReview {
		t.Fatalf("stage %q", r.Stage)
	}
	by := map[string]BriefCard{}
	for _, c := range flat(r.Brief) {
		by[c.Text] = c
	}
	chose := by["The login retries three times. login.go:3"]
	// Listed with the question and the answer, and not settled: the mark is
	// the agent's word, and the reviewer compares the two.
	if chose.high() || chose.Settled || chose.Chosen != "Three times" || !strings.Contains(chose.Note, "The plan asked: How often does the login retry? You chose: Three times.") {
		t.Errorf("the answered choice = %+v", chose)
	}
	if open := by["The count is in a cookie. login.go:4"]; open.Settled || open.Chosen != "" || !strings.Contains(open.Note, "not answered there: Where is the count kept? The plan recommended: In a cookie.") {
		t.Errorf("the choice left open = %+v", open)
	}
	// Left open, a high choice is listed too: they approved the plan with it.
	r.Choices[1].Level = review.LevelHigh
	if c := briefDecisions(r, "- [choice 2] The count is in a cookie. login.go:4\n"); len(c) != 1 || c[0].level() != review.LevelMedium {
		t.Errorf("a high choice left open = %+v", c)
	}
	if none := by["Dropped the old page. login.go:5"]; !none.high() || !strings.Contains(none.Note, "lists no such choice") {
		t.Errorf("a mark for no choice = %+v", none)
	}
	// One decision per choice: a second mark cannot ride on the answer.
	if twice := by["Also removed the lockout. login.go:5"]; !twice.high() || twice.Chosen != "" || !strings.Contains(twice.Note, "already carries out") {
		t.Errorf("a second mark for one choice = %+v", twice)
	}
}

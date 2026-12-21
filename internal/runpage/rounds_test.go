package runpage

import (
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/execrun"
)

func at(min int) time.Time {
	return time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC).Add(time.Duration(min) * time.Minute)
}

// A run saved before reasons were still shows its rounds: each move back
// starts one, and says its reason was not recorded.
func TestRounds_OldRun(t *testing.T) {
	tl := []execrun.Entry{
		{At: at(0), Stage: execrun.StagePlanDraft},
		{At: at(4), Stage: execrun.StageBuild},
		{At: at(42), Note: "Learned from your review."},
		{At: at(42), Stage: execrun.StageCheck},
		{At: at(44), Stage: execrun.StageBuild},
		{At: at(95), Stage: execrun.StageCheck},
		{At: at(98), Stage: execrun.StageCodeReview},
	}
	run := &execrun.Run{Stage: execrun.StageCodeReview}
	got := rounds(run, tl, true, at(110))
	if len(got) != 2 {
		t.Fatalf("rounds = %+v", got)
	}
	if got[0].Back != "Back to Build: "+noReason || got[0].Total != "44 min" || len(got[0].Steps) != 3 || got[0].Steps[1].Time != "38 min" {
		t.Errorf("round 1 = %+v", got[0])
	}
	last := got[1].Steps[len(got[1].Steps)-1]
	if got[1].Back != "" || got[1].Total != "1 h 06 min" || last.Name != "Code review" || !last.Now || last.Time != "waiting for you" {
		t.Errorf("round 2 = %+v", got[1])
	}
}

// A new run's move back shows its reason, and what the agent was told. The
// checks after an approved code review are the commit's, in the same round.
func TestRounds_Reason(t *testing.T) {
	tl := []execrun.Entry{
		{At: at(0), Stage: execrun.StageBuild, From: execrun.StageInput},
		{At: at(10), Stage: execrun.StageCodeReview, From: execrun.StageBuild},
		{At: at(20), Stage: execrun.StageBuild, From: execrun.StageCodeReview, Back: &execrun.Back{Why: "you asked for changes at the code review", Detail: "the button is too small"}},
		{At: at(30), Stage: execrun.StageCodeReview, From: execrun.StageBuild},
		{At: at(40), Stage: execrun.StageCheck, From: execrun.StageCodeReview},
		{At: at(41), Stage: execrun.StageDone, From: execrun.StageCheck},
	}
	got := rounds(&execrun.Run{Stage: execrun.StageDone}, tl, false, at(90))
	if len(got) != 2 || got[0].Back != "Back to Build: you asked for changes at the code review" || got[0].Detail != "the button is too small" || got[0].At == "" {
		t.Fatalf("rounds = %+v", got)
	}
	var names []string
	for _, s := range got[1].Steps {
		names = append(names, s.Name+" "+s.Time)
		if s.Now {
			t.Errorf("a step is current in a run that ended: %+v", s)
		}
	}
	if strings.Join(names, ", ") != "Build 10 min, Code review 10 min, Commit 1 min, Merge under a minute" || got[1].Total != "21 min" {
		t.Errorf("round 2 = %s, total %s", names, got[1].Total)
	}
}

// The plan's steps: ticked ones done, the first unticked one current, and a
// + on a step added after the approval, with its reason or a note that it
// has none.
func TestPlanSteps(t *testing.T) {
	plan := "## Progress\n\n- [x] Add the box\n- [ ] Show it\n- [ ] Bigger button (added: you asked for it)\n- [ ] Test on a phone\n"
	got := planSteps(&execrun.Run{PlanSteps: []string{"Add the box", "Show it"}}, plan)
	var lines []string
	for _, s := range got {
		line := s.Mark + " " + s.Text
		if s.Added {
			line += " + " + s.Reason
		}
		lines = append(lines, line)
	}
	if want := "✓ Add the box|● Show it|○ Bigger button + you asked for it|○ Test on a phone + no reason given"; strings.Join(lines, "|") != want {
		t.Errorf("steps = %s", strings.Join(lines, "|"))
	}
	// A run that kept no approved list marks only the steps that say so.
	if got := planSteps(&execrun.Run{}, plan); got[3].Added || !got[2].Added {
		t.Errorf("an old run's steps: %+v", got)
	}
}

package execrun

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Each move back to an earlier step saves why, from what the agent is told
// next. The checks that follow an approved code review are no move back.
func TestDrive_SavesWhyWorkGoesBack(t *testing.T) {
	s := newStore(t)
	r, err := s.Create("/repo", "fix it", Options{})
	if err != nil {
		t.Fatal(err)
	}
	checks := 0
	acts := map[Stage]Action{
		StageInput: func(context.Context, *Run) (Stage, error) { return StageBuild, nil },
		StageBuild: func(context.Context, *Run) (Stage, error) { return StageCheck, nil },
		StageCheck: func(_ context.Context, r *Run) (Stage, error) {
			checks++
			switch checks {
			case 1:
				r.Notes = []string{"The last attempt was not accepted:", "`go test` failed."}
				return StageBuild, nil
			case 2:
				return StageCodeReview, nil
			}
			return StageDone, nil
		},
		StageCodeReview: func(_ context.Context, r *Run) (Stage, error) {
			r.CodeApproved = "tree"
			return StageCheck, nil
		},
	}
	if _, err := (Machine{Store: s, Actions: acts}).Drive(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	var backs []Entry
	tl := s.Timeline(r.ID)
	for _, e := range tl {
		if e.Back != nil {
			backs = append(backs, e)
		}
	}
	if len(backs) != 1 || backs[0].Stage != StageBuild || backs[0].From != StageCheck || backs[0].Back.Why != "the checks failed" || !strings.Contains(backs[0].Back.Detail, "`go test` failed.") {
		t.Fatalf("the moves back saved: %+v", backs)
	}
	if i := slices.IndexFunc(tl, func(e Entry) bool { return e.From == StageCodeReview }); i < 0 || tl[i].Stage != StageCheck || tl[i].Back != nil {
		t.Errorf("the checks after the approval: %+v", tl)
	}
}

// A pause at the checks that the reviewer answers sends the work back as
// their answer, not as failed checks.
func TestMoveBack_AfterAPause(t *testing.T) {
	r := &Run{Stage: StagePaused, PausedAt: StageCheck, Notes: []string{"The reviewer wrote: try again"}}
	b := moveBack(r, StepOf(r), StageBuild)
	if b == nil || b.Why != "you answered the pause" || b.Detail != "The reviewer wrote: try again" {
		t.Errorf("back = %+v", b)
	}
	if moveBack(&Run{Stage: StageCodeReview}, 3, StageCheck) != nil {
		t.Error("the checks after an approval count as a move back")
	}
}

// An entry saved before reasons were is read by its steps alone.
func TestIsBack_OldEntries(t *testing.T) {
	for _, c := range []struct {
		prev, stage Stage
		want        bool
	}{
		{StageCheck, StageBuild, true},
		{StageBuild, StageCheck, false},
		{StageCodeReview, StageCheck, false}, // the checks after an approval
		{StageCodeReview, StageBuild, true},
		{StagePaused, StageBuild, false},
	} {
		if got := IsBack(Entry{Stage: c.stage}, c.prev); got != c.want {
			t.Errorf("%s to %s: %v", c.prev, c.stage, got)
		}
	}
	if IsBack(Entry{Stage: StageBuild, From: StageCheck}, StageCheck) {
		t.Error("a new entry with no reason is no move back")
	}
}

// A step added after the approval needs its reason; the approved steps and
// a run that kept no list need none.
func TestUnexplainedSteps(t *testing.T) {
	plan := "## Progress\n\n- [x] Add the box\n- [ ] Show it\n- [ ] Bigger button (added: you asked for it)\n- [ ] Test on a phone\n\n```\n- [ ] not a step\n```\n"
	approved := []string{"Add the box", "Show it"}
	if got := unexplainedSteps(plan, approved); !slices.Equal(got, []string{"Test on a phone"}) {
		t.Errorf("unexplained = %v", got)
	}
	if got := unexplainedSteps(plan, nil); got != nil {
		t.Errorf("a run with no list: %v", got)
	}
	items := PlanItems(plan)
	if len(items) != 4 || !items[0].Done || items[2].Text != "Bigger button" || items[2].Added != "you asked for it" {
		t.Errorf("items = %+v", items)
	}
	if done, total := PlanProgress(plan); done != 1 || total != 4 {
		t.Errorf("progress = %d of %d", done, total)
	}
}

// With the review before the merge, the code review and commit tasks say a
// draft is pushed with no last review; with a review before each push, they
// say a last review comes (#388).
func TestPrompts_SayWhatThePushDoes(t *testing.T) {
	for _, name := range []string{"code-review", "commit"} {
		var data []byte
		for _, f := range []string{name, "writing"} {
			b, err := promptFS.ReadFile("prompts/" + f + ".md")
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, b...)
		}
		fill := func(goesOn string) map[string]string {
			m := map[string]string{}
			for _, k := range regexp.MustCompile(`\.([A-Z]\w*)`).FindAllStringSubmatch(string(data), -1) {
				m[k[1]] = ""
			}
			m["GoesOn"] = goesOn
			return m
		}
		on, off := prompt(name, fill("yes")), prompt(name, fill(""))
		if !strings.Contains(on, "ready for review, with no last review") || strings.Contains(on, "draft") || strings.Contains(on, "a last review\ncomes after") || strings.Contains(on, "in a last review") {
			t.Errorf("%s, going on:\n%s", name, on)
		}
		if strings.Contains(off, "as a draft") || !strings.Contains(off, "last review") {
			t.Errorf("%s, a review before each push:\n%s", name, off)
		}
	}
}

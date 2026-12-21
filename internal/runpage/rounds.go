package runpage

import (
	"fmt"
	"time"

	"github.com/livetemplate/handcar/internal/execrun"
)

// roundView is one round of the work: the steps it went through, with the
// time spent on each, and why it ended when the work went back a step.
type roundView struct {
	N     int
	Total string
	Steps []roundStep
	// Back is "Back to <step>: <why>" for a round that ended by a move back,
	// with what the agent was told and when. "" for the round the run is in.
	Back, Detail, At string
}

type roundStep struct {
	Name, Time string
	Now        bool // the step the run is at
}

// noReason is the reason of a move back that was saved before reasons were.
const noReason = "reason not recorded"

// rounds is run's timeline in rounds: a new round starts at each move back
// to an earlier step. A pause or a goal change counts toward the step it
// interrupted; the checks after an approved code review are the commit's.
func rounds(run *execrun.Run, timeline []execrun.Entry, waiting bool, now time.Time) []roundView {
	type part struct {
		step int
		from time.Time
	}
	commit := execrun.StepOf(&execrun.Run{Stage: execrun.StageCommit})
	var (
		out   []roundView
		parts []part
		prev  execrun.Stage
	)
	end := func(until time.Time, last bool) {
		if len(parts) == 0 {
			return
		}
		rv := roundView{N: len(out) + 1}
		spent := map[int]time.Duration{}
		var order []int
		var total time.Duration
		for i, p := range parts {
			to := until
			if i+1 < len(parts) {
				to = parts[i+1].from
			}
			if _, seen := spent[p.step]; !seen {
				order = append(order, p.step)
			}
			spent[p.step] += to.Sub(p.from)
			total += to.Sub(p.from)
		}
		at := parts[len(parts)-1].step
		for _, i := range order {
			rs := roundStep{Name: execrun.Steps[i].Name, Time: span(spent[i])}
			if last && i == at && !run.Stage.Closed() {
				rs.Now = true
				if waiting {
					rs.Time = "waiting for you"
				}
			}
			rv.Steps = append(rv.Steps, rs)
		}
		rv.Total = span(total)
		out = append(out, rv)
		parts = nil
	}
	for _, e := range timeline {
		if e.Stage == "" {
			continue
		}
		step := execrun.StepOf(&execrun.Run{Stage: e.Stage})
		switch {
		case e.Stage == execrun.StagePaused || e.Stage == execrun.StageGoalChange:
			// The step it interrupted goes on; with none yet, the first.
			if len(parts) > 0 {
				step = parts[len(parts)-1].step
			}
		case e.Stage == execrun.StageCheck && prev == execrun.StageCodeReview:
			step = commit
		}
		if prev != "" && execrun.IsBack(e, prev) {
			end(e.At, false)
			rv := &out[len(out)-1]
			rv.Back, rv.At = "Back to "+execrun.Steps[step].Name+": "+noReason, e.At.Local().Format("15:04")
			if e.Back != nil {
				rv.Back, rv.Detail = "Back to "+execrun.Steps[step].Name+": "+e.Back.Why, e.Back.Detail
			}
		}
		if len(parts) == 0 || parts[len(parts)-1].step != step {
			parts = append(parts, part{step: step, from: e.At})
		}
		prev = e.Stage
	}
	until := now
	if run.Stage.Closed() && len(timeline) > 0 {
		until = timeline[len(timeline)-1].At
	}
	end(until, true)
	return out
}

// span is a time spent, as the page says it: "38 min", "1 h 05 min".
func span(d time.Duration) string {
	d = d.Round(time.Minute)
	if h := int(d.Hours()); h > 0 {
		return fmt.Sprintf("%d h %02d min", h, int(d.Minutes())-h*60)
	}
	if d < time.Minute {
		return "under a minute"
	}
	return fmt.Sprintf("%d min", int(d.Minutes()))
}

// planStepView is one step of the plan's progress tracker.
type planStepView struct {
	Text, Class, Mark string
	// Added is set for a step added after the reviewer approved the plan,
	// with Reason, the reason the agent gave.
	Added  bool
	Reason string
}

// planSteps is the plan's steps: done when the agent ticked them, the first
// unticked one as the step the agent works on, and a + on each step added
// after the approval.
func planSteps(run *execrun.Run, plan string) []planStepView {
	added := map[string]bool{}
	for _, it := range execrun.AddedSteps(plan, run.PlanSteps) {
		added[it.Text] = true
	}
	var out []planStepView
	current := false
	for _, it := range execrun.PlanItems(plan) {
		sv := planStepView{Text: it.Text, Class: "todo", Mark: "○", Added: added[it.Text] || it.Added != "", Reason: it.Added}
		switch {
		case it.Done:
			sv.Class, sv.Mark = "ok", "✓"
		case !current:
			sv.Class, sv.Mark, current = "now", "●", true
		}
		if sv.Added && sv.Reason == "" {
			sv.Reason = "no reason given"
		}
		out = append(out, sv)
	}
	return out
}

// draftPR reports whether run has a draft pull request open: it is marked
// ready at the merge.
func draftPR(run *execrun.Run) bool {
	for _, st := range run.Repos() {
		if st.Draft && st.PR != "" && !st.Merged {
			return true
		}
	}
	return false
}

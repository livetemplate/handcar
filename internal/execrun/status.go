package execrun

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Who a run waits on.
const (
	WaitYou    = "you"    // the reviewer: a review, a question or a pause
	WaitAgent  = "agent"  // the agent is working
	WaitOthers = "others" // the checks, bots and people on the pull request
)

// Status is who a run waits on, as its page says above the timeline: Head
// names them and what they are at, Detail the round and how long it has been.
type Status struct {
	Who, Head, Detail string
}

// Status says who r waits on. you is set when a review or a question of the
// run waits on the reviewer; step names the step the run is at; since is when
// the run last moved. ok is false once the run has ended.
func (r *Run) Status(you bool, step string, since, now time.Time) (st Status, ok bool) {
	if r.Stage.Closed() {
		return Status{}, false
	}
	stage := r.Stage
	if stage == StagePaused {
		stage, you = r.PausedAt, true
	}
	tail := "nothing for you to do"
	switch {
	case you:
		st.Who, st.Head, tail = WaitYou, "Waiting on you · "+step, "the run goes on when you are done"
		if r.Stage == StagePaused {
			st.Head = "Waiting on you · the run is paused"
		}
	case stage == StageWatch && r.WaitRelease != nil:
		st.Who, st.Head = WaitOthers, "Waiting on a release of "+strings.Join(r.WaitRelease.Merged, " and ")+" · "+prLabel(r.WaitRelease.PR)
		tail = "the agent updates the dependency once it is out"
	case stage == StageWatch && r.PR != "":
		st.Who, st.Head = WaitOthers, "Waiting on CI and reviewers · "+prLabel(r.PR)
	case stage == StageWatch:
		st.Who, st.Head = WaitOthers, "Waiting on a person · the branch is pushed"
	case stage == StageFix && r.BotRound:
		st.Who, st.Head = WaitAgent, "The agent is fixing what a bot said · "+prLabel(r.PR)
	case stage == StageFix:
		st.Who, st.Head = WaitAgent, "The agent is fixing review comments · "+prLabel(r.PR)
	default:
		st.Who, st.Head = WaitAgent, "The agent is working · "+step
	}
	var parts []string
	if stage == StageWatch || stage == StageFix {
		parts = append(parts, fmt.Sprintf("round %d", r.Rounds+1))
	}
	if wait := now.Sub(since); since.IsZero() || wait < time.Minute {
		parts = append(parts, "under a minute so far")
	} else {
		parts = append(parts, span(wait)+" so far")
	}
	st.Detail = strings.Join(append(parts, tail), " · ")
	return st, true
}

// WaitsInChat is the status of a run whose agent waits for you in its chat
// since clock, whatever step the run is at.
func WaitsInChat(clock string) Status {
	return Status{Who: WaitYou, Head: "The agent waits for you", Detail: "Answer in its chat · since " + clock}
}

// prLabel names a pull request by its number when its address ends in one.
func prLabel(url string) string {
	if n, ok := strings.CutPrefix(prName(url), "#"); ok {
		return "pull request " + n
	}
	return "the pull request"
}

var planStep = regexp.MustCompile(`^\s*[-*] \[([ xX])\] `)

// PlanProgress counts the steps of a plan's progress tracker: its task-list
// lines, and how many of them are ticked. Lines in a code block are not steps.
func PlanProgress(plan string) (done, total int) {
	for _, it := range PlanItems(plan) {
		total++
		if it.Done {
			done++
		}
	}
	return done, total
}

// PlanItem is one step of a plan's progress tracker.
type PlanItem struct {
	// Text is the step without its box and without the reason it was added.
	Text string
	Done bool
	// Added is the reason the agent gave for a step it added after the
	// approval, written at the end of the step as "(added: <reason>)".
	Added string
}

// addedStep is the reason at the end of a step the agent added.
var addedStep = regexp.MustCompile(`\s*\(added:\s*([^)]*)\)\s*$`)

// PlanItems is the steps of a plan's progress tracker, in order. Lines in a
// code block are not steps.
func PlanItems(plan string) []PlanItem {
	var out []PlanItem
	fenced := false
	for line := range strings.Lines(plan) {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		m := planStep.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		it := PlanItem{Text: strings.TrimSpace(line[m[1]:]), Done: line[m[2]:m[3]] != " "}
		if a := addedStep.FindStringSubmatchIndex(it.Text); a != nil {
			it.Added = strings.TrimSpace(it.Text[a[2]:a[3]])
			it.Text = strings.TrimSpace(it.Text[:a[0]])
		}
		out = append(out, it)
	}
	return out
}

// planStepTexts is the text of each step of plan's progress tracker.
func planStepTexts(plan string) []string {
	var out []string
	for _, it := range PlanItems(plan) {
		out = append(out, it.Text)
	}
	return out
}

// AddedSteps is the steps of plan that are not among approved, the steps of
// the plan the reviewer approved. None when approved is nil: the run kept no
// list.
func AddedSteps(plan string, approved []string) []PlanItem {
	if approved == nil {
		return nil
	}
	var out []PlanItem
	for _, it := range PlanItems(plan) {
		if !slices.Contains(approved, it.Text) {
			out = append(out, it)
		}
	}
	return out
}

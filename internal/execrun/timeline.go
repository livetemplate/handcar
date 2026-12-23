package execrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// TimelineFile is a run's history, one entry per line, appended as it happens.
const TimelineFile = "timeline.jsonl"

// Entry is one thing that happened to a run: a stage it reached, or what the
// reviewer's answer did.
type Entry struct {
	At    time.Time `json:"at"`
	Stage Stage     `json:"stage,omitempty"`
	Note  string    `json:"note,omitempty"`
	// From is the stage the run left for Stage. Back says why, when that
	// was a move back to an earlier step. An entry saved before these existed
	// has neither: its reason was not recorded.
	From Stage `json:"from,omitempty"`
	Back *Back `json:"back,omitempty"`
}

// Back is why the work went back a step: a short reason, and what the agent
// was told, such as the reviewer's comments or the checks' output.
type Back struct {
	Why    string `json:"why"`
	Detail string `json:"detail,omitempty"`
}

// maxBackDetail is how much of what the agent was told a Back keeps.
const maxBackDetail = 4000

// backWhy is the reason the work leaves each step for an earlier one, by the
// step it leaves.
var backWhy = map[string]string{
	"Checks":       "the checks failed",
	"Code review":  "you asked for changes at the code review",
	"Commit":       "the commit did not hold the approved work",
	"Last review":  "the work changed after the last review",
	"Pull request": "comments on the pull request",
	"Merge":        "you asked for changes before the merge",
}

// moveBack is why run r, at its stage, goes back to an earlier step with
// next; nil when next is not earlier. The checks that follow an approval are
// the commit's, not a move back.
func moveBack(r *Run, from int, next Stage) *Back {
	to := StepOf(&Run{Stage: next, PausedAt: r.PausedAt, ChangeFrom: r.ChangeFrom})
	if to >= from || next == StageCheck && (r.Stage == StageCodeReview || r.Stage == StageMerge) {
		return nil
	}
	b := &Back{Why: backWhy[Steps[from].Name], Detail: strings.Join(r.Notes, "\n")}
	switch {
	case next == StagePlanDraft && r.Size == SizeLarge && r.SizeBy == sizeByUser:
		b.Why = "you made the change large"
	case next == StageSize:
		b.Why = "you made the change small"
	case r.Stage == StageGoalChange:
		b.Why = "the goal changed"
	case r.Stage == StagePaused:
		b.Why = "you answered the pause"
	case b.Why == "":
		b.Why = "the work went back to " + Steps[to].Name
	}
	if len(b.Detail) > maxBackDetail {
		b.Detail = strings.ToValidUTF8(b.Detail[:maxBackDetail], "") + "…"
	}
	return b
}

// IsBack reports whether timeline entry e moved the work back a step. prev is
// the stage before it: an entry saved before From and Back existed is read by
// its steps alone.
func IsBack(e Entry, prev Stage) bool {
	if e.From != "" {
		return e.Back != nil
	}
	from, to := StepIndex(prev), StepIndex(e.Stage)
	return from >= 0 && to >= 0 && to < from && !(prev == StageCodeReview && e.Stage == StageCheck)
}

// StepIndex is the index in Steps of the step that holds stage, or -1 for a
// stage of no one step, such as a pause.
func StepIndex(stage Stage) int {
	for i, step := range Steps {
		if slices.Contains(step.Stages, stage) {
			return i
		}
	}
	return -1
}

// record adds e to run id's history. The history is for showing, never for
// deciding, so a failure to write it stops nothing.
func (s Store) record(id string, e Entry) {
	e.At = time.Now().UTC()
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(id), TimelineFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// Timeline is run id's history, oldest first.
func (s Store) Timeline(id string) []Entry {
	data, err := os.ReadFile(filepath.Join(s.Dir(id), TimelineFile))
	if err != nil {
		return nil
	}
	var out []Entry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var e Entry
		if json.Unmarshal([]byte(line), &e) == nil && !e.At.IsZero() {
			out = append(out, e)
		}
	}
	return out
}

// Steps are the steps of a run as the reviewer sees them, in order.
var Steps = []struct {
	Name   string
	Stages []Stage
}{
	{"Plan and goal", []Stage{StageInput, StageSize, StagePlanDraft, StageGoalDraft, StageGoalReview, StagePlanReview}},
	{"Build", []Stage{StageBuild}},
	{"Checks", []Stage{StageCheck}},
	{"Code review", []Stage{StageCodeReview}},
	{"Commit", []Stage{StageCommit}},
	{"Last review", []Stage{StagePushReview}},
	{"Pull request", []Stage{StageWatch, StageFix}},
	{"Merge", []Stage{StageMerge, StageDone}},
}

// StepName is the name of step i of Steps, as run r's page shows it. A run
// whose goal nobody approved drafted no plan, so its first step says what it
// was instead.
func (r *Run) StepName(i int) string {
	switch {
	case i > 0:
	case r.small():
		return "Small change"
	case r.GoalFromTask:
		return "Goal" // it became large after the work was done
	}
	return Steps[i].Name
}

// StepOf is the index in Steps of the step run r is at. A pause and a goal
// change belong to the step they interrupted.
func StepOf(r *Run) int {
	stage := r.Stage
	switch stage {
	case StagePaused:
		stage = r.PausedAt
	case StageGoalChange:
		stage = r.ChangeFrom
		if stage == StagePaused {
			stage = r.PausedAt
		}
	}
	for i, step := range Steps {
		for _, s := range step.Stages {
			if s == stage {
				return i
			}
		}
	}
	return 0
}

// RunHeader is what a review a run opened says above itself: where the run is,
// what the page is, and what approving does. exec writes it; it is never read
// from a file the agent can edit.
type RunHeader struct {
	Step  string `json:"step"`
	Title string `json:"title"`
	// Approve names the agent's next step, such as Commit: its button is how
	// the reviewer approves the review. Empty at a pause, where the answer
	// to the question moves the run on.
	Approve string `json:"approve,omitempty"`
	// QuizGate: the next step waits for the review's quiz, so the page holds
	// its button until every question is answered (#372).
	QuizGate bool `json:"quiz_gate,omitempty"`
}

// nextStepAt is the next step's button at stage s, for a document that
// names it before the run stops there.
func nextStepAt(r *Run, s Stage) string {
	at := *r
	at.Stage = s
	return HeaderFor(&at).Approve
}

// HeaderFor is the header of the review run r is stopping at.
func HeaderFor(r *Run) RunHeader {
	h := RunHeader{Step: "Run " + r.ID + " · step " + strconv.Itoa(StepOf(r)+1) + " of " + strconv.Itoa(len(Steps))}
	switch r.Stage {
	case StageGoalReview:
		h.Title, h.Approve = "Review the goal and plan", "Start building"
		if !r.PlanFirst {
			h.Title, h.Approve = "Review the goal", "Accept the goal"
		}
	case StagePlanReview:
		h.Title, h.Approve = "Review the plan", "Start building"
	case StageCodeReview:
		h.Title, h.Approve = "Review the code", "Commit"
		if r.SendCard != "" || r.goesOn() {
			h.Approve = "Commit and push" // a run that goes on pushes what was approved
		}
	case StagePushReview:
		h.Title, h.Approve = "Last review", "Push"
		h.QuizGate = r.M3 && !quickSend(r)
	case StageGoalChange:
		h.Title, h.Approve = "A change to the goal", "Use the new goal"
	case StageMerge:
		h.Title, h.Approve = "Merge", "Merge"
		if all := r.anyUnseen(); all || r.unseenPushes() {
			// The one review of a run that went on: the change, then the merge.
			h.Title, h.QuizGate = "Review before the merge", r.M3
			if all && r.multi() {
				return h // one review of every repository, under no one's name
			}
		}
	case StagePaused:
		h.Title = "The run is paused"
	}
	if r.Name != "" && (r.Stage == StageCodeReview || r.Stage == StageMerge) {
		h.Title += " · " + r.Name
	}
	return h
}

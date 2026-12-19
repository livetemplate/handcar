package execrun

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// The plan lists the choices the agent expects to meet, under "## Choices":
//
//   - [high] Where is the saved copy kept? | One per session (recommended) | One per tab
//
// Each is asked on the goal and plan page, on its line, so the reviewer
// answers it before any code exists. The build task carries the answers, and a
// decision the agent notes as "[choice N]" is one the reviewer already made:
// the code review lists it as settled and does not ask it again.
const (
	choiceQuestion = besideQuestion + "choice-"
	choiceStep     = "pick"
	choiceMax      = 6
)

var (
	choiceLineRE = regexp.MustCompile(`^[-*]\s*\[(high|medium|low)\]\s*(.+)$`)
	// choiceRefRE opens a decision that was a plan choice: "[choice 2] ...".
	choiceRefRE   = regexp.MustCompile(`^\[choice\s+(\d+)\]\s*`)
	recommendedRE = regexp.MustCompile(`(?i)\s*\(recommended\)\s*$`)
)

// PlanChoice is one choice the plan lists, and what the reviewer answered.
type PlanChoice struct {
	N       int      `json:"n"`
	Level   string   `json:"level"`
	Prompt  string   `json:"prompt"`
	Options []string `json:"options"`
	Rec     int      `json:"rec"`
	// Answer is the option the reviewer picked or what they typed; "" when
	// they left it open.
	Answer string `json:"answer,omitempty"`
}

// planChoices reads plan's "## Choices" part, and says what is wrong with a
// line that cannot be asked.
func planChoices(plan string) (choices []PlanChoice, problems []string) {
	for _, l := range planSection(plan, "Choices") {
		m := choiceLineRE.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		parts := strings.Split(m[2], "|")
		c := PlanChoice{N: len(choices) + 1, Level: m[1], Prompt: strings.TrimSpace(parts[0])}
		for i, o := range parts[1:] {
			if recommendedRE.MatchString(o) {
				c.Rec = i
				o = recommendedRE.ReplaceAllString(o, "")
			}
			if o = strings.TrimSpace(o); o != "" {
				c.Options = append(c.Options, o)
			}
		}
		// Only a choice that can be asked is returned: every caller gets the same list.
		if c.Prompt == "" || len(c.Options) < 2 || len(c.Options) > 4 || c.Rec >= len(c.Options) {
			problems = append(problems, fmt.Sprintf("plan.md: Choices: %q needs a question and two to four options, as \"- [high] The question? | One option (recommended) | Another\".", OneLine(m[2], 60)))
			continue
		}
		choices = append(choices, c)
	}
	if len(choices) > choiceMax {
		problems = append(problems, fmt.Sprintf("plan.md: Choices: %d choices are too many to answer with a plan. Keep the %d that matter most, and decide the rest yourself.", len(choices), choiceMax))
	}
	return choices, problems
}

// id is the choice's question id in run r: it names the words, so a choice
// reworded on the page is another question.
func (c PlanChoice) id(r *Run) string {
	return choiceQuestion + hashBytes([]byte(r.ID + "\x00" + c.Prompt + "\x00" + strings.Join(c.Options, "\x00")))[:10]
}

// choiceQuestions are the plan's choices as questions on page, each on the
// line that lists it.
func choiceQuestions(r *Run, page string) []review.QuestionSet {
	_, plan, _ := strings.Cut(page, planMarker)
	choices, _ := planChoices(plan) // a line a page edit broke is not asked
	lines := strings.Split(page, "\n")
	var out []review.QuestionSet
	at := 0
	for _, c := range choices {
		line := 0
		for i := at; i < len(lines); i++ {
			if m := choiceLineRE.FindStringSubmatch(strings.TrimSpace(lines[i])); m != nil && strings.HasPrefix(strings.TrimSpace(m[2]), c.Prompt) {
				line, at = i+1, i+1
				break
			}
		}
		rec := c.Rec
		q := review.QuestionSet{ID: c.id(r), File: approvalFile, NoWork: true, Kind: review.QuestionKindFile, Level: c.Level,
			Steps: []review.QuestionStep{{ID: choiceStep, Header: "Choice " + strconv.Itoa(c.N), Prompt: c.Prompt, Recommended: &rec}}}
		for _, o := range c.Options {
			q.Steps[0].Options = append(q.Steps[0].Options, review.QuestionOption{Label: o})
		}
		if line > 0 {
			q.Kind, q.FromLine, q.ToLine, q.Side = review.QuestionKindLine, line, line, "new"
		}
		out = append(out, q)
	}
	return out
}

// keepChoices records what the reviewer answered to the choices of plan, the
// plan as they approved it.
func (d Deps) keepChoices(r *Run, plan string) {
	choices, _ := planChoices(plan)
	for i := range choices {
		picked, typed, err := d.Reviews.StepAnswer(r.ReviewStore, choices[i].id(r), choiceStep)
		switch {
		case err != nil:
		case strings.TrimSpace(typed) != "":
			choices[i].Answer = strings.TrimSpace(typed)
		case len(picked) > 0:
			choices[i].Answer = picked[0]
		}
	}
	r.Choices = choices
}

// choicesTask tells the agent what the reviewer chose, for the build task.
func (r *Run) choicesTask() string {
	var b strings.Builder
	for _, c := range r.Choices {
		if c.Answer != "" {
			fmt.Fprintf(&b, "- choice %d: %s The reviewer chose: %s\n", c.N, c.Prompt, c.Answer)
		} else {
			fmt.Fprintf(&b, "- choice %d: %s Not answered. Take the option you recommended (%s), and note it as a decision with its level.\n", c.N, c.Prompt, c.Options[c.Rec])
		}
	}
	return b.String()
}

// chosen is the answer to the plan choice a decision names with "[choice N]",
// and the choice's level. ok is false when the plan has no such choice.
func (r *Run) chosen(n int) (answer, level string, ok bool) {
	if n < 1 || n > len(r.Choices) {
		return "", "", false
	}
	return r.Choices[n-1].Answer, r.Choices[n-1].Level, true
}

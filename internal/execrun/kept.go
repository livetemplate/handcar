package execrun

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// The goal and plan page asks three things on every run: whether the goal's
// commands run, whether to try the change in a dev stack, and whether to
// update the ticket. The answers are kept for the repository (and the ticket's
// for its tracker), so a later run shows them as one card and asks nothing.
const (
	keptQuestion = besideQuestion + "kept-"
	keptKeep     = "Keep them"
	keptAsk      = "Ask me again"
	keptNoStack  = "none"
	// ticketSendKey is where a tracker's kept Send or Skip sits, beside its
	// states (exec-tickets.json).
	ticketSendKey      = "_send"
	keptSend, keptSkip = "send", "skip"
)

// kept is the answers an earlier run left for this one.
type kept struct {
	skip   bool   // no command is run
	stack  string // the stack's command, or "" for none
	ticket string // keptSend or keptSkip; "" with no ticket
	lines  []string
}

// keptFor is the kept answers when they cover everything the page would ask
// for goal g, or nil when something has no answer yet. A kept "Run them"
// covers only the very commands the reviewer let run: a goal with a command
// they have not seen is asked about.
func (d Deps) keptFor(ctx context.Context, r *Run, g Goal) *kept {
	if d.Library == "" || r.Workspace != "" || r.Repo == "" {
		return nil
	}
	s := loadRepoSettings(d.Library)[repoKey(ctx, r.Repo)]
	k := &kept{}
	if checks := g.Checks(); len(checks) > 0 {
		switch {
		case s.NoChecks:
			k.skip = true
			k.lines = append(k.lines, "• Checks: no command is run.")
		case slices.ContainsFunc(checks, func(c string) bool { return !slices.Contains(s.Checks, c) }):
			return nil
		default:
			k.lines = append(k.lines, "• Checks: handcar runs `"+strings.Join(checks, "`, `")+"` after each round of work.")
		}
	}
	if r.M3 {
		switch s.Stack {
		case "":
			return nil
		case keptNoStack:
			k.lines = append(k.lines, "• Dev stack: none.")
		default:
			k.stack = s.Stack
			k.lines = append(k.lines, "• Dev stack: the change is tried in `"+s.Stack+"` before the code review.")
		}
	}
	if _, key, ok := d.tracker(r); ok {
		m := loadTicketMaps(d.Library)[key]
		switch m[ticketSendKey] {
		case keptSend:
			k.ticket = keptSend
			k.lines = append(k.lines, "• Ticket: "+r.Input+" is moved and gets a note at each step.")
		case keptSkip:
			k.ticket = keptSkip
			k.lines = append(k.lines, "• Ticket: "+r.Input+" is left as it is.")
		default:
			return nil
		}
	}
	if k.lines == nil {
		return nil
	}
	return k
}

// question is the one card that shows the kept answers. Left unanswered, they
// stand: the card holds nothing. Its id holds what it shows, so answers that
// changed since are another card.
func (k *kept) question(r *Run) review.QuestionSet {
	rec := 0
	return review.QuestionSet{ID: keptQuestion + hashBytes([]byte(r.ID + "\n" + strings.Join(k.lines, "\n")))[:10], File: approvalFile, NoWork: true, Kind: review.QuestionKindFile, Level: review.LevelLow,
		Steps: []review.QuestionStep{{ID: "keep", Header: "Settings",
			Prompt: "Kept from the last run here:\n" + strings.Join(k.lines, "\n") + "\n\nKeep them?",
			Options: []review.QuestionOption{
				{Label: keptKeep},
				{Label: keptAsk, Detail: "The page opens again with each question."},
			}, Recommended: &rec}}}
}

// askAgain reports whether the reviewer picked Ask me again on the card id.
func (d Deps) askAgain(r *Run, id string) (bool, error) {
	picked, _, err := d.Reviews.StepAnswer(r.ReviewStore, id, "keep")
	return slices.Contains(picked, keptAsk), err
}

// keepAnswers records what the reviewer answered on the goal's question q, for
// later runs. A step left unanswered keeps nothing, so it is asked again. The
// ticket's Send or Skip is kept with its states (keepTicketAnswers).
func (d Deps) keepAnswers(ctx context.Context, r *Run, g Goal, q *review.QuestionSet) {
	if d.Library == "" || r.Workspace != "" || r.Repo == "" {
		return
	}
	key := repoKey(ctx, r.Repo)
	err := updateRepoSettings(d.Library, func(all map[string]RepoSettings) (bool, error) {
		s, changed := all[key], false
		for _, step := range stepsOf(q) {
			picked, typed, err := d.Reviews.StepAnswer(r.ReviewStore, q.ID, step.ID)
			if err != nil || (len(picked) == 0 && strings.TrimSpace(typed) == "") {
				continue
			}
			changed = true
			switch step.ID {
			case "run":
				if s.NoChecks = !slices.Contains(picked, runThem); !s.NoChecks {
					for _, c := range g.Checks() {
						if !slices.Contains(s.Checks, c) {
							s.Checks = append(s.Checks, c)
						}
					}
				}
			case stackStep:
				if s.Stack = stackFrom(picked, typed); s.Stack == "" {
					s.Stack = keptNoStack
				}
			}
		}
		all[key] = s
		return changed, nil
	})
	if err != nil {
		fmt.Fprintf(d.Out, "NOTE   the answers were not kept for later runs: %v\n", err)
	}
}

// forgetAnswers drops the kept answers for r's repository and tracker, so the
// page asks each question again.
func (d Deps) forgetAnswers(ctx context.Context, r *Run) error {
	key := repoKey(ctx, r.Repo)
	if err := updateRepoSettings(d.Library, func(all map[string]RepoSettings) (bool, error) {
		s := all[key]
		s.Checks, s.NoChecks, s.Stack = nil, false, ""
		all[key] = s
		return true, nil
	}); err != nil {
		return err
	}
	if _, tkey, ok := d.tracker(r); ok {
		d.updateTicket(tkey, func(m map[string]string) map[string]string {
			delete(m, ticketSendKey)
			return m
		})
	}
	return nil
}

func stepsOf(q *review.QuestionSet) []review.QuestionStep {
	if q == nil {
		return nil
	}
	return q.Steps
}

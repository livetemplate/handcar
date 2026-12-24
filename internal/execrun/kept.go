package execrun

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// The goal and plan page used to ask three things on every run: whether the
// goal's commands run, whether to try the change in a dev stack, and whether
// to update the ticket. Where the answer is plain, handcar decides it and the
// page shows one card with the result:
//   - the goal's commands run, because approving the goal approves them;
//   - the stack is the one the reviewer kept, or none. A stack found in the
//     repository is a command the repository chose, so it is asked once;
//   - a ticket that lives in the repository's own remote gets its note.
//
// An answer the reviewer gave on an earlier run still wins (it is kept for the
// repository, and the ticket's for its tracker). A case that is not plain, such
// as a ticket in another repository, is asked as before.
const (
	keptQuestion = besideQuestion + "kept-"
	keptKeep     = "Keep them"
	keptGoAhead  = "Go ahead"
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
	shown  []review.QuestionShown // the commands the lines speak of
	// decided is set when some answer is handcar's decision, not one the
	// reviewer gave on an earlier run.
	decided bool
}

// keptDirs are the checkouts the run works in, or its one repository.
func keptDirs(r *Run, plan string) []string {
	dirs := checkouts(r, plan)
	if len(dirs) == 0 && r.Workspace == "" && r.Repo != "" {
		dirs = []string{r.Repo}
	}
	return dirs
}

// keptFor is the answers the page stands on for goal g: the ones an earlier
// run kept, and handcar's decision for each the reviewer never gave. It is nil
// when some question is not plain and must be asked, or when the reviewer
// asked to be asked again. Only a single repository has answers kept for it.
func (d Deps) keptFor(ctx context.Context, r *Run, g Goal, plan string) *kept {
	if d.Library == "" || r.AskAgain {
		return nil
	}
	dirs := keptDirs(r, plan)
	var s RepoSettings
	if len(dirs) == 1 {
		s = loadRepoSettings(d.Library)[repoKey(ctx, dirs[0])]
	}
	k := &kept{}
	if checks := g.Checks(); len(checks) > 0 {
		if s.NoChecks {
			k.skip = true
			k.lines = append(k.lines, "• Checks: no command is run.")
		} else {
			// The reviewer approves these commands by approving the goal, and
			// the card lists them. A goal edited on the page is another card.
			k.decided = k.decided || slices.ContainsFunc(checks, func(c string) bool { return !slices.Contains(s.Checks, c) })
			k.lines = append(k.lines, "• Checks: handcar runs the commands below after each round of work.")
			k.shown = append(k.shown, shownCommands("Checks", checks...)...)
		}
	}
	if r.M3 {
		stack := s.Stack
		if stack == "" {
			if r.StackFound != "" {
				return nil // a command the repository chose: the reviewer says yes first
			}
			k.decided = true
		}
		if stack == "" || stack == keptNoStack {
			k.lines = append(k.lines, "• Dev stack: none.")
		} else {
			k.stack = stack
			k.lines = append(k.lines, "• Dev stack: the change is tried in the stack below before the code review.")
			k.shown = append(k.shown, shownCommands("Dev stack", stack)...)
		}
	}
	if _, key, ok := d.tracker(r); ok {
		switch loadTicketMaps(d.Library)[key][ticketSendKey] {
		case keptSend:
			k.ticket = keptSend
		case keptSkip:
			k.ticket = keptSkip
		default:
			// Only a ticket in the repository's own remote is sent to without
			// a question: a note elsewhere reaches people the reviewer may not
			// know.
			if !ownsTicket(ctx, dirs, key) {
				return nil
			}
			k.ticket, k.decided = keptSend, true
		}
		if k.ticket == keptSend {
			k.lines = append(k.lines, "• Ticket: "+r.Input+" gets a note at each step.")
		} else {
			k.lines = append(k.lines, "• Ticket: "+r.Input+" is left as it is.")
		}
	}
	if k.lines == nil {
		return nil
	}
	return k
}

// ownsTicket reports whether the tracker key (host/owner/name) is the origin
// of one of dirs.
func ownsTicket(ctx context.Context, dirs []string, key string) bool {
	for _, dir := range dirs {
		if remoteKey(repoKey(ctx, dir)) == strings.ToLower(key) {
			return true
		}
	}
	return false
}

// remoteKey is a remote's address as host/owner/name, so an https and an ssh
// address of one repository are equal.
func remoteKey(url string) string {
	u := strings.ToLower(strings.TrimSpace(url))
	hasScheme := false
	if _, r, ok := strings.Cut(u, "://"); ok {
		u, hasScheme = r, true
	}
	if _, r, ok := strings.Cut(u, "@"); ok {
		u = r
	}
	if hasScheme {
		// host:port/path: the port is not part of the name.
		host, path, _ := strings.Cut(u, "/")
		host, _, _ = strings.Cut(host, ":")
		u = host + "/" + path
	} else {
		u = strings.Replace(u, ":", "/", 1) // scp style: host:owner/name
	}
	return strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git")
}

// question is the one card that shows the kept answers. Left unanswered, they
// stand: the card holds nothing. Its id holds what it shows, so answers that
// changed since are another card.
func (k *kept) question(r *Run) review.QuestionSet {
	rec, head, keep := 0, "Kept from the last run here:", keptKeep
	if k.decided {
		head, keep = "Settings for this run:", keptGoAhead
	}
	shows := r.ID + "\n" + strings.Join(k.lines, "\n")
	for _, x := range k.shown {
		shows += "\x00" + x.Note + "\x00" + x.Text
	}
	return review.QuestionSet{ID: keptQuestion + hashBytes([]byte(shows))[:10], File: approvalFile, NoWork: true, Kind: review.QuestionKindFile, Level: review.LevelLow,
		Steps: []review.QuestionStep{{ID: "keep", Header: "Settings",
			Prompt: head + "\n" + strings.Join(k.lines, "\n") + "\n\n" + keep + "?",
			Shown:  k.shown,
			Options: []review.QuestionOption{
				{Label: keep},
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
func (d Deps) forgetAnswers(ctx context.Context, r *Run, plan string) error {
	// The same repository keptFor read: only a single one has answers kept.
	if dirs := keptDirs(r, plan); len(dirs) == 1 {
		key := repoKey(ctx, dirs[0])
		if err := updateRepoSettings(d.Library, func(all map[string]RepoSettings) (bool, error) {
			if _, ok := all[key]; !ok {
				return false, nil
			}
			s := all[key]
			s.Checks, s.NoChecks, s.Stack = nil, false, ""
			all[key] = s
			return true, nil
		}); err != nil {
			return err
		}
	}
	if _, tkey, ok := d.tracker(r); ok {
		d.updateTicket(tkey, func(m map[string]string) map[string]string {
			delete(m, ticketSendKey)
			if len(m) == 0 {
				return nil // no entry left: an empty one would read as an answered mapping
			}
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

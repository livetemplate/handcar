package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/names"
	"github.com/livetemplate/handcar/internal/review"
)

// A reviewer's reply or comment that lands after the agent ended its turn
// waits until someone nudges the agent (#348): handcar emits it, and nothing
// reads it. `handcar check --stop-hook` is a Claude Code Stop hook. When the
// agent tries to end its turn in a folder a live review shows, and that review
// still hands it work with no `handcar watch` waiting on it, the hook blocks
// the stop once (exit 2) and tells the agent to run the watch.
//
// It blocks at most once per stop: Claude Code sets stop_hook_active on the
// retry, and the hook then lets the turn end. HANDCAR_STOP=allow keeps
// it from holding any turn.
//
// When the turn does end, and nothing is left to wake the agent, the page says
// that it waits in its chat (agentwaits.go).

// stopHookInput is the part of Claude Code's Stop input the hook reads.
type stopHookInput struct {
	Cwd            string `json:"cwd"`
	StopHookActive bool   `json:"stop_hook_active"`
	Session        string `json:"session_id"`
	// Tasks and Crons are what can wake the agent by itself.
	Tasks []backgroundTask  `json:"background_tasks"`
	Crons []json.RawMessage `json:"session_crons"`
}

// learnerName is what the skill tells the agent to call the background learner.
const learnerName = "handcar learner"

// backgroundTask is one that still runs when the turn ends.
type backgroundTask struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Command     string `json:"command"`
}

// lastsTheReview reports whether the task is one the skill starts for the
// whole review: its server, and the learner. They end when the review does, so
// neither wakes the agent before that.
func (t backgroundTask) lastsTheReview() bool {
	if t.Type == "subagent" {
		return strings.EqualFold(strings.TrimSpace(t.Description), learnerName)
	}
	_, args, ok := strings.Cut(t.Command, names.Command+" ")
	return ok && strings.Contains(t.Command, "--agent") && !strings.HasPrefix(strings.TrimSpace(args), "exec ")
}

// wakes reports whether something is left to wake the agent.
func (in stopHookInput) wakes() bool {
	return len(in.Crons) > 0 || slices.ContainsFunc(in.Tasks, func(t backgroundTask) bool { return !t.lastsTheReview() })
}

// runStopHook implements `handcar check --stop-hook`.
func runStopHook(stdin io.Reader, stderr io.Writer) error {
	allow := names.Env("STOP") == "allow"
	var in stopHookInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		if allow {
			return nil
		}
		return fmt.Errorf("reading the hook input: %w", err)
	}
	if in.Cwd == "" {
		var err error
		if in.Cwd, err = os.Getwd(); err != nil {
			return err
		}
	}
	if !allow && !in.StopHookActive {
		if rec, ok := reviewFor(runningDir(), in.Cwd); ok {
			if msg := stopReason(rec, time.Now()); msg != "" {
				fmt.Fprint(stderr, msg)
				return errHookAsked
			}
		}
	}
	if in.Session != "" && !in.wakes() && !waitsOff() {
		addWaits(waitPlaces(in.Session, in.Cwd), review.WaitTurn, in.Session, "", agentPID())
	}
	return nil
}

// stopReason is what the agent is told when rec's review still has work for
// it, or "" when it may stop.
func stopReason(rec runningRecord, now time.Time) string {
	items, since := review.WaitingForAgent(rec.Store, now)
	if items == 0 {
		return ""
	}
	noun := "items wait"
	if items == 1 {
		noun = "item waits"
	}
	return fmt.Sprintf("handcar: the review of %q is still open, and %d %s on you there (a comment, a reply, an answer or an accepted edit).\n"+
		"Read them and work them before you stop:  handcar watch --out %s --since %d\n"+
		"Then keep watching until the review's end event. If the user told you to stop, or this review is not yours, stop: this is said once.\n",
		rec.Repo, items, noun, checks.ShellQuote(rec.Store), since)
}

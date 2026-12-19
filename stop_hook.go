package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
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
// retry, and the hook then lets the turn end. HANDCAR_STOP=allow turns it off.

// stopHookInput is the part of Claude Code's Stop input the hook reads.
type stopHookInput struct {
	Cwd            string `json:"cwd"`
	StopHookActive bool   `json:"stop_hook_active"`
}

// runStopHook implements `handcar check --stop-hook`.
func runStopHook(stdin io.Reader, stderr io.Writer) error {
	if names.Env("STOP") == "allow" {
		return nil
	}
	var in stopHookInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return fmt.Errorf("reading the hook input: %w", err)
	}
	if in.StopHookActive {
		return nil
	}
	cwd := in.Cwd
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return err
		}
	}
	rec, ok := reviewFor(runningDir(), cwd)
	if !ok {
		return nil
	}
	if msg := stopReason(rec, time.Now()); msg != "" {
		fmt.Fprint(stderr, msg)
		return errHookAsked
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

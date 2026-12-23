package execrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A run that waits holds its lock for as long as the wait takes: at its pull
// request, or at a question on its page or in the chat. So the user's word to
// abandon or detach it is a file in the run's folder, which the wait looks for.

// RequestClose asks the process that waits on run id to close it at stage,
// StageAbandoned or StageDetached. ok is false when nothing there looks for
// the request: the run is at work, and must be stopped where it runs.
func (s Store) RequestClose(id string, stage Stage) (ok bool, err error) {
	r, err := s.Load(id)
	if err != nil {
		return false, err
	}
	if _, asks := s.PendingQuestion(id); !asks && r.Stage != StageWatch {
		return false, nil
	}
	return true, os.WriteFile(filepath.Join(s.Dir(id), closeFile), []byte(stage), 0o600)
}

// closeAsked is the stage the user asked the waiting run r to close at, or "".
// It takes the request and says what is kept.
func (d Deps) closeAsked(r *Run) Stage {
	path := d.path(r, closeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	_ = os.Remove(path)
	stage, what := StageAbandoned, "abandoned by the reviewer."
	if Stage(strings.TrimSpace(string(data))) == StageDetached {
		stage, what = StageDetached, "detached: the work goes on one-off."
	}
	if r.PR != "" {
		what += " The pull request stays open: " + r.PR
	}
	fmt.Fprintf(d.Out, "RUN    %s   %s\n", r.ID, what)
	if r.Worktree != "" {
		fmt.Fprintf(d.Out, "       Kept: worktree %s, branch %s\n", r.Worktree, r.Branch)
	}
	if stage == StageDetached {
		fmt.Fprintf(d.Out, "       To make it a run again: %s\n", r.ReadoptHint())
	}
	return stage
}

// errCloseAsked ends a wait for an answer because the user closed the run at
// stage. Drive takes the run there.
type errCloseAsked struct{ stage Stage }

func (e *errCloseAsked) Error() string { return "the user closed the run as " + string(e.stage) }

// closedAt is the stage err closes the run at, or "".
func closedAt(err error) Stage {
	var c *errCloseAsked
	if errors.As(err, &c) {
		return c.stage
	}
	return ""
}

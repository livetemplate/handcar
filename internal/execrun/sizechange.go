package execrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// The user can change the size while the run works, with `exec size`. Like a
// pause request, their word is a file in the run's folder, written with no run
// lock, and the run takes it up before its next step (sizeFirst).

const sizeRequestFile = "size-request.json"

type sizeRequest struct {
	// ID is random. The run keeps the id of the request it took up last, with
	// what the request changed, and the file stays: a request that comes while
	// an earlier one is taken up is never lost, nor is one when a crash comes
	// before the run is saved.
	ID         string `json:"id"`
	Size       string `json:"size"`
	AskNothing bool   `json:"ask_nothing,omitempty"`
}

// errSizeAsked ends a wait for the reviewer because the user set a size that
// changes the stop. Drive runs the stage again, which takes the size up.
var errSizeAsked = errors.New("the user set the size of the change")

// sizeAsked is the size the user set for run r that it has not taken up yet.
func (s Store) sizeAsked(r *Run) (sizeRequest, bool) {
	req := library.ReadJSON[sizeRequest](filepath.Join(s.Dir(r.ID), sizeRequestFile))
	return req, ValidSize(req.Size) && req.ID != r.SizeTaken
}

// RequestSize records that the user calls the change of run id small or
// large, or says why it cannot be. drive is true when the run stands at a
// stop that this changes: nothing else drives the run then, and what it had
// asked no longer counts. At any other stage an agent has work of the run in
// hand, and to drive the run would take that work as done.
func (d Deps) RequestSize(ctx context.Context, id, size string, askNothing bool) (drive bool, err error) {
	r, err := d.Store.Load(id)
	if err != nil {
		return false, err
	}
	switch {
	case !ValidSize(size):
		return false, fmt.Errorf("the size is small or large, not %q", size)
	case askNothing && size != SizeSmall:
		return false, errors.New("--ask-nothing goes with small only")
	case r.Stage.Closed():
		return false, fmt.Errorf("run %s is %s; it has no step left to change", id, r.Stage)
	}
	if size == SizeSmall {
		if why, err := d.notSmallNow(ctx, r); err != nil {
			return false, err
		} else if why != "" {
			return false, fmt.Errorf("the change of run %s cannot be small: %s", id, why)
		}
	}
	next, stops := r.sizeMove(size)
	drive = next != "" || stops
	if out, oerr := d.Reviews.Outcome(r.ReviewStore); drive && r.Stage.Review() && r.ReviewStore != "" && oerr == nil && out.State == ReviewOpen {
		// This closes the review, and its comments would be lost.
		open, err := review.LoadComments(filepath.Join(r.ReviewStore, review.CommentsFileName), false)
		if err != nil {
			return false, err
		}
		if n := len(open); n > 0 {
			return false, fmt.Errorf("the open review of run %s has %s that you have not worked. Work them and mark them done, then run this again", id, counted(n, "comment", "comments"))
		}
	}
	req := sizeRequest{Size: size, AskNothing: askNothing}
	if req.ID, err = randomID(); err != nil {
		return false, err
	}
	if err := writeJSON(filepath.Join(d.Store.Dir(id), sizeRequestFile), req); err != nil {
		return false, err
	}
	// With the agent, only the build, a fix or a commit is work in hand.
	return drive && r.Stage != StageBuild && r.Stage != StageCheck && r.Stage != StageFix && r.Stage != StageCommit, nil
}

// notSmallNow is why the user cannot make r small any more, or "".
func (d Deps) notSmallNow(ctx context.Context, r *Run) (string, error) {
	if !r.M4 {
		return "an older handcar started the run", nil
	}
	if r.GoalHash == "" {
		if r.SeedPlan != "" {
			return "the run started from your own plan", nil
		}
		if plan, err := readDraft(d.path(r, planFile)); err != nil {
			return "", err
		} else if n := len(planRepositories(plan)); n > 1 {
			return fmt.Sprintf("its plan names %d repositories", n), nil
		}
	}
	return d.notSmall(ctx, r)
}

// sizeMove is what the size the user set does to r now. next is the stage it
// goes to, "" when it stays, and stops says that the stop it stands at is
// asked in another way.
func (r *Run) sizeMove(size string) (next Stage, stops bool) {
	at := r.Stage == StageCodeReview || r.Stage == StagePushReview || r.Stage == StageMerge
	switch {
	case r.Stage == StageInput:
		return "", false
	case size == SizeSmall && r.GoalHash == "":
		if r.Stage == StageSize {
			return "", false // the task that is out goes on; its answer counts as small
		}
		return StageSize, true
	case size == SizeSmall && r.small():
		return "", at && r.ChatAsk != nil
	case size == SizeSmall:
		return "", at
	case r.Stage == StageSize:
		return "", true
	case !r.small():
		return "", false
	case r.GoalFromTask && !r.committed():
		return StagePlanDraft, true
	}
	return "", at
}

// committed reports whether r's work is in a commit, or about to be.
func (r *Run) committed() bool {
	return r.Pushed != "" || r.Committed != "" || r.Stage == StageCommit || r.Stage == StagePushReview
}

// sizeMoves reports whether a size waits that ends the stop r is at.
func (d Deps) sizeMoves(r *Run) bool {
	req, ok := d.Store.sizeAsked(r)
	if !ok {
		return false
	}
	next, stops := r.sizeMove(req.Size)
	return next != "" || stops
}

// doReview is do for a review. An agent handcar started waits in it until the
// review ends, so the wait also ends when the user sets a size that closes it.
func (d Deps) doReview(ctx context.Context, r *Run, t Task) error {
	if d.session() {
		return d.do(ctx, r, t)
	}
	at := *r // what the wait looks at, while the task has r
	open, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for !d.sizeMoves(&at) {
			select {
			case <-open.Done():
				return
			case <-time.After(d.glance()):
			}
		}
		stop()
	}()
	err := d.do(open, r, t)
	if err != nil && open.Err() != nil && ctx.Err() == nil {
		return errSizeAsked
	}
	return err
}

// sizeFirst has the size the user set taken up before act runs.
func (d Deps) sizeFirst(act Action) Action {
	return func(ctx context.Context, r *Run) (Stage, error) {
		if next, err := d.takeSize(ctx, r); next != "" || err != nil {
			return next, err
		}
		return act(ctx, r)
	}
}

// takeSize takes up the size the user set, and returns the stage the run goes
// to for it, or "" when it goes on where it is.
func (d Deps) takeSize(ctx context.Context, r *Run) (Stage, error) {
	req, ok := d.Store.sizeAsked(r)
	if !ok || r.Stage == StageInput {
		return "", nil
	}
	say := func(note string) {
		fmt.Fprintf(d.Out, "SIZE   %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
	}
	if req.Size == SizeSmall {
		// Looked at again: the run can have moved on since it was asked for.
		why, err := d.notSmallNow(ctx, r)
		if err != nil {
			return "", err
		}
		if why != "" {
			r.SizeTaken = req.ID
			say("The change cannot be small as you asked: " + why + ".")
			return "", d.Store.Save(r)
		}
	}
	next, stops := r.sizeMove(req.Size)
	was := r.small()
	r.SizeTaken = req.ID
	r.Size, r.SizeBy, r.AskNothing = req.Size, sizeByUser, req.AskNothing
	if stops || next != "" {
		// The stop the run stands at ends here, unanswered.
		r.Handed = false
		if !was || req.Size != SizeSmall {
			if err := errors.Join(d.Store.dropChat(r), d.answered(r)); err != nil { // the question of a pause too
				return "", err
			}
			r.ChatShow = false
			d.leaveReview(r)
		}
	}
	switch {
	case next == StagePlanDraft:
		d.toPlan(r)
		say("The change is large, as you said. The work so far stays. You approve a goal and plan page first.")
	case next == StageSize:
		r.SizeGrew = ""
		r.freshDrafts()
		say("The change is small, as you said. No goal or plan page.")
	case req.Size == SizeLarge:
		r.SizeWhy, r.MergeTree = "you said so", ""
		what := "You approve it on a page before the merge."
		if r.GoalHash == "" {
			what = "You approve a goal and plan page first."
		}
		say("The change is large, as you said. " + what)
	default:
		if !was {
			r.SizeWhy, r.SizeGrew = "", ""
			if r.KeptTicket == "" {
				d.ticketAsKept(r)
			}
		}
		what := "handcar asks you in the chat before the merge."
		if !d.session() {
			what = "handcar asks you on the run's page before the merge."
		}
		if r.AskNothing {
			what = "handcar asks only about a risky change, or one that is over the limits."
		}
		say("The change is small, as you said. " + what)
	}
	if next == "" {
		return "", d.Store.Save(r)
	}
	return next, nil // Drive saves r at that stage
}

// toPlan makes a small run that has no commit yet a large one with nothing
// approved. Its work and its worktree stay.
func (d Deps) toPlan(r *Run) {
	r.SizeWhy, r.SizeGrew = "you said so", ""
	r.NoPlan, r.PlanFirst = false, true
	r.CodeApproved, r.Ship, r.SendCard = "", "", ""
	// handcar wrote the goal from the task: the approved one takes its place.
	r.GoalHash, r.GoalText, r.GoalFromTask, r.Locked, r.LockedFirst = "", "", false, nil, nil
	r.SkipChecks, r.Stack, r.SendBacks, r.ChangeAsk = false, "", 0, nil
	r.freshDrafts()
	d.Store.takePauseRequest(r.ID)
	for _, f := range []string{goalFile, planFile, proposalFile, reasonFile, changeFile} {
		_ = os.Remove(d.path(r, f))
	}
	r.Notes = []string{"The user made this change large after the work on it began. The work so far is in " + r.Worktree + ", with no commit, and it stays there. Read it first. The plan covers the whole change, and says what is built already."}
}

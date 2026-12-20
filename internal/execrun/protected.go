package execrun

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// A file the goal's "Must stay true" or "Constraints" part names is protected.
// A change to one does not stop the run: the code review shows it, with a card
// that holds the approval until the reviewer rules on it. Only a change that
// review cannot show (a file git ignores) pauses the run.

// protectedRule is the rule of the card for a changed protected file.
const protectedRule = "Protected file changed"

// lockedIn sorts changed, protected files whose content the reviewer has not
// approved, for the repository r is on with its work at tree. shown are in the
// work's diff. fromBase came as they are with a merge of the base branch: the
// work did not change them. It leaves out the rest, which the diff cannot show.
func lockedIn(ctx context.Context, r *Run, tree string, changed []string) (shown, fromBase []string, err error) {
	prefix := r.lockPrefix()
	changed = slices.DeleteFunc(slices.Clone(changed), func(f string) bool { return !strings.HasPrefix(f, prefix) })
	if len(changed) == 0 {
		return nil, nil, nil
	}
	paths, err := treeChanges(ctx, r, tree)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range changed {
		in := strings.TrimPrefix(f, prefix)
		if slices.Contains(paths, in) {
			shown = append(shown, f)
			continue
		}
		if r.ReviewBase == "" {
			continue
		}
		held, err := treeHash(ctx, r, tree, in)
		if err != nil {
			return nil, nil, err
		}
		at := filepath.Join(r.Worktree, filepath.FromSlash(in))
		if held == "" {
			// Not in the work, and not changed by it. The merge deleted the file
			// only if the run's base had it: one that git ignores never was there.
			was, err := treeHash(ctx, r, r.Base, in)
			if err != nil {
				return nil, nil, err
			}
			if _, err := os.Lstat(at); was != "" && errors.Is(err, fs.ErrNotExist) {
				fromBase = append(fromBase, f)
			}
			continue
		}
		if now, _ := fileHash(at); now == held {
			fromBase = append(fromBase, f)
		}
	}
	return shown, fromBase, nil
}

// lockPrefix is how the locks name the files of the repository r is on. The
// one review of several repositories holds each under its name already.
func (r *Run) lockPrefix() string {
	if r.multi() && r.Name != "" {
		return r.Name + "/"
	}
	return ""
}

// treeHash is the hash of path's content in tree, as fileHash gives it for the
// file: "" when the tree has none.
func treeHash(ctx context.Context, r *Run, tree, path string) (string, error) {
	state, err := treeState(ctx, r, tree, path)
	if state == review.ApprovedDeleted {
		state = ""
	}
	return state, err
}

// lockedChanges is the protected files the run's work has changed without the
// reviewer's word: the ones the code review asks about, and the ones it cannot.
// A file that the base branch changed is protected as that branch has it.
func (d Deps) lockedChanges(ctx context.Context, r *Run) (shown, unseen []string, err error) {
	unseen = changedLocked(r)
	if len(unseen) == 0 || !r.M4 {
		return nil, unseen, nil // a run from before the cards: every one stops it
	}
	for i := range r.Repos() {
		if err := r.on(i, func() error {
			if !slices.ContainsFunc(unseen, func(f string) bool { return strings.HasPrefix(f, r.lockPrefix()) }) {
				return nil
			}
			tree, err := workTree(ctx, d.path(r, "approval.index"), r)
			if err != nil {
				return err
			}
			in, fromBase, err := lockedIn(ctx, r, tree, unseen)
			if err != nil {
				return err
			}
			if err := relock(ctx, r, tree, fromBase); err != nil {
				return err
			}
			shown = append(shown, in...)
			unseen = slices.DeleteFunc(unseen, func(f string) bool { return slices.Contains(in, f) || slices.Contains(fromBase, f) })
			return nil
		}); err != nil {
			return nil, nil, err
		}
	}
	return shown, unseen, nil
}

func protectedCard(file string) BriefCard {
	return BriefCard{Rule: protectedRule, Level: review.LevelHigh, File: file,
		Text: "The goal says this file stays as it is, and the work changes it."}
}

// protectedCards asks about each changed protected file the work at tree shows.
func protectedCards(ctx context.Context, r *Run, tree string) ([]BriefCard, error) {
	shown, _, err := lockedIn(ctx, r, tree, changedLocked(r))
	var cards []BriefCard
	for _, f := range shown {
		cards = append(cards, protectedCard(f))
	}
	return cards, err
}

// acceptLocked protects the files as they are in tree, which the reviewer just
// approved, or let go on with every card about them answered: a later change to
// one is asked about again.
func acceptLocked(ctx context.Context, r *Run, tree string) error {
	if !r.M4 {
		return nil
	}
	shown, _, err := lockedIn(ctx, r, tree, changedLocked(r))
	if err != nil {
		return err
	}
	return relock(ctx, r, tree, shown)
}

// relock protects files as they are in tree.
func relock(ctx context.Context, r *Run, tree string, files []string) error {
	for _, f := range files {
		// From the tree, not the disk: the agent can edit the file after the
		// approval, and that edit is not what was approved.
		hash, err := treeHash(ctx, r, tree, strings.TrimPrefix(f, r.lockPrefix()))
		if err != nil {
			return err
		}
		if _, ok := r.LockedFirst[f]; r.ReviewBase != "" {
			// With a base merge, the content from before it is the base's old
			// one: to go back to it undoes the base's change, and is asked about.
			delete(r.LockedFirst, f)
		} else if !ok {
			if r.LockedFirst == nil {
				r.LockedFirst = map[string]string{}
			}
			r.LockedFirst[f] = r.Locked[f]
		}
		r.Locked[f] = hash
	}
	return nil
}

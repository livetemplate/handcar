package execrun

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// When a run asks for the reviewer, and what stops it.
//
// A run reviewed before the merge pushes its work with no review, opens a
// ready pull request, and works the rounds on it the same way. It stops only for a
// card the reviewer must answer. Everything pushed that way is shown at one
// review before the merge: the change since the reviewer's last approval, the
// decisions made without them, and the pull request text.

const (
	// ReviewBeforeMerge is one review, before the merge. ReviewBeforePush
	// also reviews the work and the pull request text before each push.
	ReviewBeforeMerge = "before-merge"
	ReviewBeforePush  = "before-push"

	// AskHigh stops a run for a high card only; AskMedium for a medium one
	// too; AskAll for every card.
	AskHigh   = "high"
	AskMedium = "medium"
	AskAll    = "all"
)

// defaultReview is where a new run is reviewed.
var defaultReview = ReviewBeforeMerge

// ValidAsk and ValidReview say whether a flag's value is one of the above.
func ValidAsk(v string) bool { return slices.Contains([]string{AskHigh, AskMedium, AskAll}, v) }
func ValidReview(v string) bool {
	return slices.Contains([]string{ReviewBeforeMerge, ReviewBeforePush}, v)
}

// goesOn reports whether r pushes without a review. A run started before
// this setting existed has none, and keeps its reviews.
//
// It needs the review before the merge to exist: pull requests handcar opens,
// and a watch that reaches the merge. Any other run keeps its reviews before
// each push. A run of several repositories also needs their one code review.
func (r *Run) goesOn() bool {
	if r.ReviewAt != ReviewBeforeMerge || r.NoWatch || (r.multi() && !r.M4) {
		return false
	}
	for _, st := range r.inOrder().Repos() {
		if !st.opensPR() {
			return false
		}
	}
	return true
}

// anyUnseen reports whether an open pull request of r holds commits the
// reviewer has not approved.
func (r *Run) anyUnseen() bool {
	if !r.goesOn() {
		return false
	}
	for _, st := range r.inOrder().Repos() {
		if st.PR != "" && !st.Merged && st.Pushed != "" && st.Reviewed != st.Pushed {
			return true
		}
	}
	return false
}

// seen reports whether the reviewer approved the tree of commit in person.
//
// A merge of the base they did not review is not seen, whatever its tree: the
// review before the merge then shows the branch against the merged base.
func (r *Run) seen(ctx context.Context, commit string) bool {
	if !r.goesOn() {
		return true
	}
	if r.MergeTip != r.SeenMerge {
		return false
	}
	tree, err := git(ctx, r.Worktree, "rev-parse", commit+"^{tree}")
	return err == nil && tree == r.SeenTree
}

// opensPR reports whether handcar itself opens r's pull request, which it can
// then watch and merge; else the team's own commands send the work.
func (st *RepoState) opensPR() bool { return st.SendWay == "" || st.SendWay == sendGitHub }

// briefHolds reports whether a card of r.Brief stops the run: one of its own,
// at a level the run asks about, that the reviewer has not answered.
func (r *Run) briefHolds() bool {
	for _, c := range r.Brief {
		if c.File != "" && !c.informs() && !r.BriefSettled[c.settled()] {
			return true
		}
	}
	return false
}

// unchecked is why no command vouches for r's work, or "" when one does.
func (d Deps) unchecked(r *Run) string {
	g, err := d.goal(r)
	switch {
	case err != nil:
		return "The goal could not be read."
	case r.small() && (r.SkipChecks || len(g.Checks()) == 0):
		return "No command checked this work." // the user saw no goal
	case r.SkipChecks:
		return "No command is run for this goal."
	case len(g.Checks()) == 0:
		return "The goal has no command to check it."
	}
	return ""
}

// reply is the reply the round r is in would post, or "".
func (d Deps) reply(r *Run) string {
	reply, _ := os.ReadFile(d.path(r, repliesFile))
	return strings.TrimSpace(string(reply))
}

// unsettledEntries is the digest entries of cards the reviewer has not let
// stand.
func unsettledEntries(cards []BriefCard) []BriefCard {
	var out []BriefCard
	for _, c := range cards {
		for _, e := range c.Entries {
			if !e.Settled {
				out = append(out, e)
			}
		}
	}
	return out
}

// unsettled counts the digest entries the reviewer has not let stand.
func (r *Run) unsettled() int { return len(unsettledEntries(r.Brief)) }

// decisionCount is "1 decision" or "n decisions"; isAre is the verb for n.
func decisionCount(n int) string { return fmt.Sprintf("%d decision%s", n, library.Plural(n)) }
func isAre(n int) string         { return map[bool]string{true: "is", false: "are"}[n == 1] }

// unsettledNote says how many decisions wait for the review before the merge,
// or "".
func (r *Run) unsettledNote() string {
	n := r.unsettled()
	if n == 0 {
		return ""
	}
	where := "listed at the review before the merge."
	if r.small() {
		where = "counted in the question before the merge."
	}
	return " " + decisionCount(n) + " made without you " + isAre(n) + " " + where
}

// unsettledList is the last review's line for the decisions the reviewer has
// not let stand yet, such as one added after the code review opened, or "".
func (r *Run) unsettledList() string {
	var lines []string
	for _, e := range unsettledEntries(r.Brief) {
		lines = append(lines, inertSpan(strings.TrimPrefix(e.listed(), "• ")))
	}
	if len(lines) == 0 {
		return ""
	}
	return " Decided without you, and not let stand yet: " + strings.Join(lines, "; ") + "."
}

// goOn takes the work as it is, with no review: the same approval the
// reviewer's tap gives, for the tree the checks passed on. It is said on the
// timeline, and the review before the merge shows what was decided. said is
// true when the caller told the user why no review opens.
func (d Deps) goOn(ctx context.Context, r *Run, said bool) (Stage, error) {
	tree, err := workTree(ctx, d.path(r, "approval.index"), r)
	if err != nil {
		return "", err
	}
	if unasked, err := unaskedCommit(ctx, r); err != nil {
		return "", err
	} else if unasked != "" {
		r.Notes = []string{unasked}
		return StageBuild, nil
	}
	// The cards were made from the work a moment ago. Work that changed since
	// in a way that needs another card is looked at again, not taken as it is.
	if code, late, err := d.briefChanged(ctx, r, tree); err != nil {
		return "", err
	} else if code {
		return StageCodeReview, nil
	} else if next, err := d.lateCards(ctx, r, tree, late); err != nil || next != "" {
		return next, err
	}
	ship, err := d.shipAllowed(r, nil)
	if ship == "" {
		return StageCodeReview, err
	}
	if err := acceptLocked(ctx, r, tree); err != nil {
		return "", err
	}
	r.Ship, r.CodeApproved = ship, tree
	note := "No question for you at the code review: the run goes on." + r.unsettledNote()
	if said || tree == r.SeenTree {
		note = ""
	}
	if note != "" {
		fmt.Fprintf(d.Out, "CODE   %s%s\n", note, r.suffix(" In "))
		d.Store.record(r.ID, Entry{Note: note})
	}
	if !r.multi() && tree == r.CheckedTree {
		return StageCommit, nil // the checks passed on exactly this
	}
	return StageCheck, nil
}

// mergeRule is the rule of the card that shows what the merge sends.
const mergeRule = "To be merged"

// mergeText is what the review before the merge shows on its card: the pull
// request text, and the commits pushed since the reviewer's last approval.
func (d Deps) mergeText(ctx context.Context, r *Run) (string, error) {
	text, err := os.ReadFile(d.path(r, d.prName(r)))
	if err != nil {
		return "", err
	}
	log, err := git(ctx, r.Worktree, "log", "--reverse", "--format=%h %s", r.Reviewed+".."+r.Pushed)
	if err != nil {
		return "", err
	}
	return "Pull request text, now:\n" + strings.TrimSpace(string(text)) + "\n\nPushed without your review:\n" + log, nil
}

// unseenPushes reports whether r's pull request holds commits the reviewer
// has not approved.
func (r *Run) unseenPushes() bool {
	return r.goesOn() && r.Pushed != "" && r.Reviewed != r.Pushed
}

// reviewBeforeMerge is the one review of a run that went on by itself: the
// change since the reviewer's last approval with its cards, and the pull
// request text and commits on a card. also is the merge's own questions.
// When the reviewer approves it as pushed, merge is true and the merge goes
// on; else the run goes to the stage returned.
func (d Deps) reviewBeforeMerge(ctx context.Context, r *Run, also []review.QuestionSet) (next Stage, merge bool, err error) {
	if !(r.Handed && d.Next) {
		if r.MergeText, err = d.mergeText(ctx, r); err != nil {
			return "", false, err
		}
		// What is not dealt with on the pull request is on the card too, and
		// kept as shown: the merge goes on only with nothing said since.
		r.SendCard = r.MergeText
		if left := d.outstanding(ctx, r); left != "" {
			r.SendCard += "\n\n" + strings.TrimSpace(left)
		}
	}
	out, err := d.openWorkReview(ctx, r, r.Worktree, also...)
	if err != nil {
		return "", false, err
	}
	if out.State == ReviewEndedUnapproved {
		r.MergeDeclined = r.Pushed
		fmt.Fprintln(d.Out, "MERGE  not yet; the pull request stays open")
		return StageWatch, false, nil
	}
	tree, err := workTree(ctx, d.path(r, "approval.index"), r)
	if err != nil {
		return "", false, err
	}
	work := map[string]string{}
	if err := approvalStates(ctx, r, tree, out.Files, "", work); err != nil {
		return "", false, err
	}
	if err := approved(r, out, "the change before the merge", work); err != nil {
		return "", false, err
	}
	switch next, err := d.briefVerdict(ctx, r, tree); {
	case err != nil:
		return "", false, err
	case next == StageCodeReview:
		return StageMerge, false, nil // this review opens again
	case next != "":
		return next, false, nil
	}
	if now, err := d.mergeText(ctx, r); err != nil {
		return "", false, err
	} else if now != r.MergeText {
		fmt.Fprintln(d.Out, "MERGE  The pull request text changed during the review. It opens again.")
		return StageMerge, false, nil
	}
	if d.quizHold(ctx, r) {
		return StageMerge, false, nil
	}
	pushed, err := git(ctx, r.Worktree, "rev-parse", r.Pushed+"^{tree}")
	if err != nil {
		return "", false, err
	}
	r.SeenTree, r.SeenMerge = tree, r.MergeTip
	r.codeSeen()
	if tree != pushed {
		// Their comments changed the work: it is sent as a round they have
		// seen, and the merge then asks with nothing left to review.
		r.CodeApproved, r.Ship, r.SendCard = tree, ShipCommit, ""
		fmt.Fprintln(d.Out, "MERGE  the work changed during the review; it is pushed first")
		return StageCheck, false, nil
	}
	r.Reviewed, r.SendCard, r.MergeText = r.Pushed, "", ""
	return "", true, nil
}

// goOnAll is goOn for the one code review of several repositories: every
// changed repository's work is taken as it is. went is false when the review
// must open: a card holds, no command checked the work, or a reply would be
// posted.
func (d Deps) goOnAll(ctx context.Context, r *Run, view RepoState, names []string) (next Stage, went bool, err error) {
	if err := r.viewing(view, func() error {
		_, err := d.briefQuestions(ctx, r)
		return err
	}); err != nil {
		return "", false, err
	}
	switch why := d.unchecked(r); {
	case why != "":
		fmt.Fprintf(d.Out, "CODE   %s You review the work before it is pushed.\n", why)
		return "", false, nil
	case d.reply(r) != "":
		fmt.Fprintln(d.Out, "CODE   This round posts a reply on a pull request. You review it before it is posted.")
		return "", false, nil
	case r.briefHolds():
		return "", false, nil
	}
	// As in goOn: work that changed since the cards were made, in a way that
	// needs another card, is looked at and not taken as it is.
	next = ""
	if err := r.viewing(view, func() error {
		tree, err := workTree(ctx, d.path(r, "approval.index"), r)
		if err != nil {
			return err
		}
		code, late, err := d.briefChanged(ctx, r, tree)
		switch {
		case err != nil:
			return err
		case code:
			next = StageCodeReview
		default:
			if next, err = d.lateCards(ctx, r, tree, late); err == nil && next == "" {
				err = acceptLocked(ctx, r, tree)
			}
		}
		return err
	}); err != nil || next == StageCodeReview {
		return "", false, err
	} else if next != "" {
		return next, true, nil
	}
	trees := map[string]string{}
	var notes []string
	if err := r.onNamed(names, func() error {
		tree, err := workTree(ctx, d.path(r, "approval.index"), r)
		if err != nil {
			return err
		}
		trees[r.Name] = tree
		unasked, err := unaskedCommit(ctx, r)
		if unasked != "" {
			notes = append(notes, unasked)
		}
		return err
	}); err != nil {
		return "", false, err
	}
	if notes != nil {
		r.Notes = notes
		return StageBuild, true, nil
	}
	ship, err := d.shipAllowed(r, names)
	if ship == "" {
		return StageCodeReview, true, err
	}
	for _, st := range r.Repos() {
		if slices.Contains(names, st.Name) {
			st.Ship, st.CodeApproved = ship, trees[st.Name]
		}
	}
	r.ReplySeen = "" // nobody read a reply
	note := "No question for you at the code review: the run goes on in " + strings.Join(names, ", ") + "." + r.unsettledNote()
	fmt.Fprintf(d.Out, "CODE   %s\n", note)
	d.Store.record(r.ID, Entry{Note: note})
	return StageCheck, true, nil
}

// mergeTexts is mergeText for each repository in names, under its name. card
// is the same with what is not dealt with yet on each pull request, read
// only when outstanding is set.
func (d Deps) mergeTexts(ctx context.Context, r *Run, names []string, outstanding bool) (text, card string, err error) {
	var texts, cards []string
	err = r.onNamed(names, func() error {
		one, err := d.mergeText(ctx, r)
		if err != nil {
			return err
		}
		one = "Repository " + r.Name + " (" + r.PR + ")\n\n" + one
		texts = append(texts, one)
		if outstanding {
			if left := d.outstanding(ctx, r); left != "" {
				one += "\n\n" + strings.TrimSpace(left)
			}
		}
		cards = append(cards, one)
		return nil
	})
	return strings.Join(texts, "\n\n"), strings.Join(cards, "\n\n"), err
}

// mergeApproval is what a merge approved at the one review holds: the tree,
// and the whole pull request text as the merge publishes it.
func mergeApproval(tree, text string) string {
	return tree + " " + hashBytes([]byte(strings.TrimSpace(text)))
}

// reviewAllBeforeMerge is the review before the merge of a run of several
// repositories: one page for every repository whose pull request is open,
// before the first of them is merged. Approving it as pushed approves each
// one's merge; merge is then true. A push after it brings the page back, with
// only what is new.
func (d Deps) reviewAllBeforeMerge(ctx context.Context, r *Run) (next Stage, merge bool, err error) {
	var names []string
	for _, st := range r.Repos() {
		if st.PR != "" && !st.Merged {
			names = append(names, st.Name)
		}
	}
	view, err := d.reviewRepo(ctx, r)
	if err != nil {
		return "", false, err
	}
	if !(r.Handed && d.Next) {
		// What is not dealt with on each pull request is on the card too.
		if r.MergeText, r.SendCard, err = d.mergeTexts(ctx, r, names, true); err != nil {
			return "", false, err
		}
	}
	var out ReviewOutcome
	if err := r.viewing(view, func() error {
		out, err = d.openWorkReview(ctx, r, r.Root)
		return err
	}); err != nil {
		return "", false, err
	}
	if out.State == ReviewEndedUnapproved {
		for _, st := range r.Repos() {
			if slices.Contains(names, st.Name) {
				st.MergeDeclined = st.Pushed
			}
		}
		fmt.Fprintln(d.Out, "MERGE  not yet; the pull requests stay open")
		return StageWatch, false, nil
	}
	trees, _, err := d.approvedTrees(ctx, r, names, out, "the change before the merge")
	if err != nil {
		return "", false, err
	}
	pushed, texts := map[string]string{}, map[string]string{}
	if err := r.onNamed(names, func() error {
		text, err := os.ReadFile(d.path(r, d.prName(r)))
		if err != nil {
			return err
		}
		texts[r.Name] = string(text)
		pushed[r.Name], err = git(ctx, r.Worktree, "rev-parse", r.Pushed+"^{tree}")
		return err
	}); err != nil {
		return "", false, err
	}
	verdict, err := d.verdictIn(ctx, r, view)
	if err != nil {
		return "", false, err
	}
	switch {
	case verdict == StageCodeReview:
		return StageMerge, false, nil // this review opens again
	case verdict != "":
		return verdict, false, nil
	}
	if now, _, err := d.mergeTexts(ctx, r, names, false); err != nil {
		return "", false, err
	} else if now != r.MergeText {
		fmt.Fprintln(d.Out, "MERGE  A pull request's text changed during the review. It opens again.")
		return StageMerge, false, nil
	}
	if d.quizHold(ctx, r) {
		return StageMerge, false, nil
	}
	changed := false
	for _, st := range r.Repos() {
		if !slices.Contains(names, st.Name) {
			continue
		}
		tree := trees[st.Name]
		// The approval is for this tree: its code, and its merge with the
		// pull request text the card showed.
		st.SeenTree, st.SeenMerge, st.MergeTree = tree, st.MergeTip, mergeApproval(tree, texts[st.Name])
		if tree != pushed[st.Name] {
			// Their comments changed the work: it is sent as a round they
			// have seen, and merged with no second page.
			st.CodeApproved, st.Ship, changed = tree, ShipCommit, true
			continue
		}
		st.Reviewed = st.Pushed
	}
	r.SendCard, r.MergeText = "", ""
	if changed {
		fmt.Fprintln(d.Out, "MERGE  the work changed during the review; it is pushed first")
		return StageCheck, false, nil
	}
	return "", true, nil
}

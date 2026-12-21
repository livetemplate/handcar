package execrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/review"
)

// toGoesOn is a run reviewed before the merge, with its build handed out and
// a remote to push to.
func toGoesOn(t *testing.T) (*session, *Run, string) {
	t.Helper()
	s, r := toBuild(t, buildGoal)
	r.ReviewAt, r.NoWatch = ReviewBeforeMerge, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	return s, r, origin(t, r)
}

// toOpenPR takes that run to its pull request, opened ready, with no review
// opened on the way.
func toOpenPR(t *testing.T) (*session, *Run, string) {
	t.Helper()
	s, r, bare := toGoesOn(t)
	opens := s.reviews.opens
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 1\n")
	s.write(decisionsFile, "- [low] One retry, as the goal says. login.go:3\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit || s.reviews.opens != opens ||
		!strings.Contains(out, "No question for you at the code review: the run goes on. 1 decision made without you is listed at the review before the merge.") {
		t.Fatalf("stage %q err %v opens %d\n%s", r.Stage, err, s.reviews.opens-opens, out)
	}
	commit(t, r, "Retry the login once")
	s.write(prFile, "Retry the login once\n\nIt retries.\n")
	out, r, err = s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || r.PR == "" || s.reviews.opens != opens {
		t.Fatalf("stage %q err %v opens %d\n%s", r.Stage, err, s.reviews.opens-opens, out)
	}
	if r.Draft || len(s.forge.prs) != 1 || r.Reviewed != r.Base || remoteHead(t, bare, r) != r.Pushed {
		t.Fatalf("draft %v (%d pull requests) reviewed %q base %q", r.Draft, len(s.forge.prs), r.Reviewed, r.Base)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed}
	return s, r, bare
}

// A run with no high card pushes and opens a ready pull request with no
// review, and stops once: at the review before the merge, which shows the
// whole change, the decision made without the reviewer, and the pull request
// text. Their approval there merges it.
func TestGoesOn_OneReviewBeforeTheMerge(t *testing.T) {
	s, r, _ := toOpenPR(t)
	opens := s.reviews.opens
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageMerge || s.reviews.opens != opens+1 || len(s.forge.merged) != 0 {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	if base := s.reviews.bases[len(s.reviews.bases)-1]; base != r.Base {
		t.Errorf("the review shows the change from %q, want the run's base %q", base, r.Base)
	}
	var card, digest bool
	for _, q := range s.reviews.asked {
		text := q.Steps[0].Prompt
		card = card || (strings.Contains(text, "Pull request text, now:\nRetry the login once") && strings.Contains(text, "Pushed without your review:") && strings.Contains(text, "Retry the login once"))
		digest = digest || (q.Steps[0].Header == "Decided for you" && strings.HasSuffix(text, ". Fine as is?"))
	}
	if !card || !digest {
		t.Fatalf("the review before the merge: text card %v, digest %v\n%+v", card, digest, s.reviews.asked)
	}
	if !strings.Contains(out, "They review it now, once, before the merge") || !strings.Contains(out, "write a quiz for the reviewer") {
		t.Errorf("the task does not say what this review is, or asks for no quiz:\n%s", out)
	}
	// The quiz is this review's: unanswered, nothing merges.
	s.noQuiz = true
	s.approve()
	if out, r, _ = s.call(true); r.Stage != StageMerge || len(s.forge.merged) != 0 || !strings.Contains(out, "QUIZ   The agent has not written the quiz yet") {
		t.Fatalf("no quiz: stage %q merged %v\n%s", r.Stage, s.forge.merged, out)
	}
	s.noQuiz = false
	pushed := r.Pushed
	s.approve()
	out, r, err = s.call(true)
	if err != nil || r.Stage != StageDone || len(s.forge.merged) != 1 || !strings.HasPrefix(s.forge.merged[0], pushed) || s.forge.readied != 0 {
		t.Fatalf("stage %q err %v merged %v readied %d\n%s", r.Stage, err, s.forge.merged, s.forge.readied, out)
	}
}

// A high decision stops the run at the code review, as a run reviewed before
// each push stops. What the reviewer approves there is pushed as seen, so
// the merge has nothing left to review.
func TestBrief_HighHoldsPush(t *testing.T) {
	s, r, _ := toGoesOn(t)
	opens := s.reviews.opens
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 1\n")
	s.write(decisionsFile, "- [high] The sign-in page now locks after one retry; not after three. login.go:3\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || s.reviews.opens != opens+1 || r.Pushed != "" {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	// Approved with the card unanswered: nothing goes on.
	s.approve()
	if out, r, _ = s.call(true); r.Stage != StageCodeReview || !strings.Contains(out, "1 marked card still to answer") {
		t.Fatalf("an unanswered high card: stage %q\n%s", r.Stage, out)
	}
	for _, c := range r.Brief {
		if c.high() {
			s.reviews.cards = map[string][]string{c.ID: {briefFine}}
		}
	}
	s.approve()
	if out, r, err = s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit {
		t.Fatalf("after the answer: stage %q err %v\n%s", r.Stage, err, out)
	}
	commit(t, r, "Lock the sign-in after one retry")
	s.write(prFile, "Lock after one retry\n\nIt locks.\n")
	if out, r, err = s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || r.Reviewed != r.Pushed {
		t.Fatalf("stage %q err %v reviewed %q pushed %q\n%s", r.Stage, err, r.Reviewed, r.Pushed, out)
	}
}

// A file that runs code on a server or at a commit is never pushed unseen,
// and neither is work no command checked.
func TestWatch_GuardedPathStops(t *testing.T) {
	for name, change := range map[string]func(*session, *Run){
		"a CI file": func(_ *session, r *Run) { work(t, r, ".circleci/config.yml", "jobs: {}\n") },
		"no check": func(s *session, r *Run) {
			r.SkipChecks = true
			if err := s.store.Save(r); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, r, _ := toGoesOn(t)
			opens := s.reviews.opens
			work(t, r, "done.txt", "ok\n")
			change(s, r)
			out, r, err := s.call(true)
			if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || s.reviews.opens != opens+1 || r.CodeApproved != "" {
				t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
			}
		})
	}
}

// A person's comment is fixed and pushed with no stop when the round posts
// nothing. A round with a reply is reviewed first: nothing the agent wrote in
// answer to someone else is posted unread.
func TestGoesOn_AReplyIsReviewedBeforeItIsPosted(t *testing.T) {
	s, r, bare := toOpenPR(t)
	first := r.Pushed
	s.forge.info.Items = []PRItem{{Key: "p1", Author: "dana", Body: "Close the login too."}}
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageFix || r.BotRound {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	opens := s.reviews.opens
	work(t, r, "login.go", "package login\n\nvar retries = 1\n\nfunc Close() {}\n")
	s.write(commitMsgName(r), "Close the login\n")
	s.write(repliesFile, "Closed in the same change.\n")
	out, r, err = s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || s.reviews.opens != opens+1 || r.Pushed != first || len(s.forge.comments) != 0 || !strings.Contains(out, "You review it before it is posted") {
		t.Fatalf("stage %q err %v opens %d pushed %q comments %q\n%s", r.Stage, err, s.reviews.opens-opens, r.Pushed, s.forge.comments, out)
	}
	if !slices.ContainsFunc(s.reviews.asked, func(q review.QuestionSet) bool {
		return strings.Contains(q.Steps[0].Prompt, "Closed in the same change.")
	}) {
		t.Errorf("the review does not show the reply: %+v", s.reviews.asked)
	}
	s.approve()
	out, r, err = s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || r.Pushed == first || remoteHead(t, bare, r) != r.Pushed {
		t.Fatalf("after the approval: stage %q err %v\n%s", r.Stage, err, out)
	}
	if len(s.forge.comments) != 1 || !strings.Contains(s.forge.comments[0], "Closed in the same change.") {
		t.Fatalf("comments %q", s.forge.comments)
	}
	if subject := execruntest.Git(t, r.Worktree, "log", "-1", "--format=%s"); subject != "Close the login" {
		t.Errorf("the round's commit is %q", subject)
	}
}

// The reply that is posted is the one the review showed. One the agent
// rewrote during the review opens the review again, with the new reply.
func TestGoesOn_AReplyChangedAfterTheApprovalIsNotPosted(t *testing.T) {
	s, r, _ := toOpenPR(t)
	first := r.Pushed
	s.forge.info.Items = []PRItem{{Key: "p1", Author: "dana", Body: "Close the login too."}}
	if out, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageFix {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	work(t, r, "login.go", "package login\n\nvar retries = 1\n\nfunc Close() {}\n")
	s.write(commitMsgName(r), "Close the login\n")
	s.write(repliesFile, "Closed in the same change.\n")
	if out, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	s.approve()
	s.write(repliesFile, "Closed. Also see https://example.com/elsewhere\n")
	opens := s.reviews.opens
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || s.reviews.opens != opens+1 || r.Pushed != first || len(s.forge.comments) != 0 {
		t.Fatalf("stage %q err %v opens %d pushed %q comments %q\n%s", r.Stage, err, s.reviews.opens-opens, r.Pushed, s.forge.comments, out)
	}
	if !slices.ContainsFunc(s.reviews.asked, func(q review.QuestionSet) bool { return strings.Contains(q.Steps[0].Prompt, "example.com/elsewhere") }) {
		t.Errorf("the review that opened again does not show the new reply: %+v", s.reviews.asked)
	}
	// The posting itself also refuses a reply no review showed.
	r.ReplySeen = ""
	if reply := (Deps{Store: s.store}).reply(r); reply == "" || hashBytes([]byte(reply)) == r.ReplySeen {
		t.Fatalf("reply %q", reply)
	}
}

// The pull request text cannot carry a reply of its own into a push with no
// review: a reply comes from the replies file, which a review shows.
func TestGoesOn_TheTextCannotAddAReply(t *testing.T) {
	s, r, _ := toGoesOn(t)
	work(t, r, "done.txt", "ok\n")
	if out, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	commit(t, r, "Retry the login once")
	s.write(prFile, "Retry the login once\n\nA failed login now retries.\n\n"+replyHeading+"\n\nSee https://example.com/elsewhere\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	if len(s.forge.comments) != 0 || strings.Contains(out, "REPLY ") {
		t.Fatalf("a reply no review showed was posted: %q\n%s", s.forge.comments, out)
	}
}

// A guarded file the reviewer let stand is asked about again when a later
// round changes it: the answer was for what the file held then.
func TestBrief_AnswerHoldsForTheContentSeen(t *testing.T) {
	s, r, _ := toGoesOn(t)
	work(t, r, "done.txt", "ok\n")
	work(t, r, ".github/workflows/ci.yml", "on: push\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	s.reviews.cards = map[string][]string{}
	for _, c := range r.Brief {
		if c.Rule != digestRule {
			s.reviews.cards[c.ID] = []string{briefFine}
		}
	}
	s.approve()
	if out, r, err = s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit {
		t.Fatalf("after the answer: stage %q err %v\n%s", r.Stage, err, out)
	}
	if r.briefHolds() {
		t.Fatal("the answered card still holds the run")
	}
	// The same file, changed: the same card, not answered for this content.
	work(t, r, ".github/workflows/ci.yml", "on: push\npermissions: write-all\n")
	r.Stage, r.Handed, r.CodeApproved, r.Ship = StageCodeReview, false, "", ""
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, err = s.call(false); !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || !r.briefHolds() {
		t.Fatalf("the changed file: stage %q err %v holds %v\n%s", r.Stage, err, r.briefHolds(), out)
	}
	// The review still holds "Fine as is" for what the file held before. An
	// approval with no new answer does not pass on it.
	s.approve()
	if out, r, err = s.call(true); r.Stage != StageCodeReview || !r.briefHolds() {
		t.Fatalf("approved on the old answer: stage %q err %v holds %v\n%s", r.Stage, err, r.briefHolds(), out)
	}
}

// A round starts once the checks have finished and the comments have stopped
// coming, so one round answers everything.
func TestWatch_WaitsUntilQuiet(t *testing.T) {
	s, _, _ := toWatch(t)
	s.gather = time.Hour
	s.forge.info.Items = []PRItem{bot("c1")}
	start := s.forge.reads
	s.forge.pendingReads = start + 3
	late := bot("c2")
	s.forge.late, s.forge.lateAt = &late, start+2
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageFix || r.Rounds != 1 {
		t.Fatalf("stage %q rounds %d err %v\n%s", r.Stage, r.Rounds, err, out)
	}
	if !slices.Contains(r.Batch, "c1") || !slices.Contains(r.Batch, "c2") {
		t.Errorf("the round answers %v, want both comments", r.Batch)
	}
	// Not before the checks finished, and then two reads that agree.
	if n := s.forge.reads - start; n < 4 {
		t.Errorf("the round started after %d reads, want the checks finished and two reads alike", n)
	}
}

// A check that never finishes does not hold a round for ever.
func TestWatch_QuietWaitEnds(t *testing.T) {
	s, _, _ := toWatch(t)
	s.gather = 20 * time.Millisecond
	s.forge.info.Items = []PRItem{bot("c1")}
	s.forge.info.Pending = true
	if out, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageFix {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
}

// A code review of work that is exactly what the reviewer approved is not
// opened a second time, and the timeline says so.
func TestWatch_UnchangedStopIsSkipped(t *testing.T) {
	s, r, _ := toPR(t)
	opens := s.reviews.opens
	// As after an interruption: the run is at the code review again.
	r.Stage, r.Handed, r.CodeApproved, r.Ship = StageCodeReview, false, "", ""
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	out, r, err := s.call(false)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCommit || s.reviews.opens != opens || !strings.Contains(out, "CODE   Skipped the code review: the work is as you approved it.") {
		t.Fatalf("stage %q err %v opens %d\n%s", r.Stage, err, s.reviews.opens-opens, out)
	}
	if !slices.ContainsFunc(s.store.Timeline(s.id), func(e Entry) bool { return strings.Contains(e.Note, "Skipped the code review") }) {
		t.Error("the timeline does not say the stop was skipped")
	}
	// A change since is reviewed.
	work(t, r, "extra.go", "package login\n\nvar extra = 1\n")
	r.Stage, r.Handed, r.CodeApproved, r.Ship = StageCodeReview, false, "", ""
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if out, r, err = s.call(false); !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || s.reviews.opens != opens+1 {
		t.Fatalf("changed work: stage %q err %v\n%s", r.Stage, err, out)
	}
}

// With one review before the merge, the pull request opens ready, not as a
// draft: the merge review comes next.
func TestOpenPR_GoesOnOpensReady(t *testing.T) {
	_, r, _ := toOpenPR(t) // it fails unless the pull request opened ready
	if r.Draft {
		t.Fatal("the run counts its pull request as a draft")
	}
}

// A draft an older handcar opened is still marked ready at the merge, before
// it is merged.
func TestMerge_OldDraftIsMarkedReady(t *testing.T) {
	s, r, _ := toOpenPR(t)
	r.Draft = true
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StageMerge {
		t.Fatalf("stage %q", r.Stage)
	}
	s.approve()
	out, r, err := s.call(true)
	if err != nil || r.Stage != StageDone || len(s.forge.merged) != 1 || s.forge.readied != 1 || r.Draft {
		t.Fatalf("stage %q err %v merged %v readied %d draft %v\n%s", r.Stage, err, s.forge.merged, s.forge.readied, r.Draft, out)
	}
}

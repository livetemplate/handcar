package execrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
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

// toDraft takes that run to its draft pull request, with no review opened
// on the way.
func toDraft(t *testing.T) (*session, *Run, string) {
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
	if !r.Draft || s.forge.drafts != 1 || r.Reviewed != r.Base || remoteHead(t, bare, r) != r.Pushed {
		t.Fatalf("draft %v (%d) reviewed %q base %q", r.Draft, s.forge.drafts, r.Reviewed, r.Base)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed}
	return s, r, bare
}

// A run with no high card pushes a draft pull request with no review, and
// stops once: at the review before the merge, which shows the whole change,
// the decision made without the reviewer, and the pull request text. Their
// approval there marks the draft ready and merges it.
func TestGoesOn_OneReviewBeforeTheMerge(t *testing.T) {
	s, r, _ := toDraft(t)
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
		digest = digest || strings.Contains(text, "made 1 decision without asking")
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
	if err != nil || r.Stage != StageDone || len(s.forge.merged) != 1 || !strings.HasPrefix(s.forge.merged[0], pushed) || s.forge.readied != 1 {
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

// A person's comment on the pull request is fixed and pushed with no stop,
// as a bot's is, and the review before the merge lists both pushes.
func TestGoesOn_PersonRoundPushesWithoutAStop(t *testing.T) {
	s, r, bare := toDraft(t)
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
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageWatch || s.reviews.opens != opens || r.Pushed == first || remoteHead(t, bare, r) != r.Pushed {
		t.Fatalf("stage %q err %v opens %d pushed %q\n%s", r.Stage, err, s.reviews.opens-opens, r.Pushed, out)
	}
	if r.Reviewed != r.Base || len(s.forge.comments) != 1 || !strings.Contains(s.forge.comments[0], "Closed in the same change.") {
		t.Fatalf("reviewed %q comments %q", r.Reviewed, s.forge.comments)
	}
	if subject := execruntest.Git(t, r.Worktree, "log", "-1", "--format=%s"); subject != "Close the login" {
		t.Errorf("the round's commit is %q", subject)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed, Items: s.forge.info.Items}
	if out, r, err = s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageMerge {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	found := false
	for _, q := range s.reviews.asked {
		text := q.Steps[0].Prompt
		found = found || (strings.Contains(text, "Retry the login once") && strings.Contains(text, "Close the login"))
	}
	if !found {
		t.Errorf("the review before the merge does not list both pushes: %+v", s.reviews.asked)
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

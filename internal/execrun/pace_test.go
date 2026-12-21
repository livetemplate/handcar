package execrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// own is the cards of r's brief that stand alone, by their text.
func own(r *Run) []string {
	var out []string
	for _, c := range r.Brief {
		if c.Rule != digestRule && c.Rule != sendRule {
			out = append(out, c.Text)
		}
	}
	return out
}

// listed is the entries of r's digest, by their text.
func listed(r *Run) []string {
	var out []string
	for _, c := range r.Brief {
		for _, e := range c.Entries {
			out = append(out, e.Text)
		}
	}
	return out
}

// reviewAgain puts the run back at its code review, as a round does.
func reviewAgain(t *testing.T, s *session, r *Run) (string, *Run) {
	t.Helper()
	r.Stage, r.Handed, r.CodeApproved, r.Ship = StageCodeReview, false, "", ""
	r.ToLearn = nil // learning from the last review is another test's subject
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	out, r, err := s.call(false)
	if !errors.Is(err, ErrHandedOff) {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	return out, r
}

// Two reversed decisions make the run ask design choices too: the next
// medium decision is a card of its own. It lasts for the run, and nothing is
// kept for the repository.
func TestExec_ReversalsRaiseAsk(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	s.lib = t.TempDir()
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 1\n\nvar wait = 2\n")
	s.write(decisionsFile, "- [medium] One retry; not three. login.go:3\n- [medium] Wait two seconds; not five. login.go:5\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || len(own(r)) != 0 || len(listed(r)) != 2 {
		t.Fatalf("stage %q err %v own %q listed %q\n%s", r.Stage, err, own(r), listed(r), out)
	}
	// Both entries, pulled out and reversed.
	s.reviews.cards = map[string][]string{}
	for _, c := range r.Brief {
		for _, e := range c.Entries {
			s.reviews.cards[e.ID] = []string{briefChange}
		}
	}
	s.approve()
	out, r, _ = s.call(true)
	if r.Pace.Reversals != 2 || !strings.Contains(r.Pace.Raised, "You reversed 2 decisions in this run") || !strings.Contains(out, "PACE   You reversed 2 decisions") {
		t.Fatalf("reversals %d raised %q\n%s", r.Pace.Reversals, r.Pace.Raised, out)
	}
	if r.Ask != "" || r.asks() != AskMedium {
		t.Fatalf("ask %q asks %q: a raise is the run's, not the reviewer's setting", r.Ask, r.asks())
	}
	// The next medium decision is asked.
	s.reviews.cards = nil
	s.write(decisionsFile, "- [medium] Log each retry; not only the last. login.go:3\n- [low] One file. login.go:1\n")
	_, r = reviewAgain(t, s, r)
	if got := own(r); len(got) != 1 || !strings.Contains(got[0], "Log each retry") {
		t.Fatalf("cards of their own %q, listed %q", got, listed(r))
	}
	if got := listed(r); len(got) != 1 || !strings.Contains(got[0], "One file") {
		t.Errorf("listed %q", got)
	}
	if kept := loadRepoSettings(s.lib)[repoKey(t.Context(), r.Repo)]; kept.Ask != "" {
		t.Errorf("kept for the repository: %q", kept.Ask)
	}
	// The reviewer takes it back on the run's page.
	if err := s.store.SetPace(r.ID, PaceChoice{Undo: true}); err != nil {
		t.Fatal(err)
	}
	_, r = reviewAgain(t, s, r)
	if r.asks() != AskHigh || len(own(r)) != 0 || r.Pace.Raised != "" {
		t.Fatalf("after the undo: asks %q own %q raised %q", r.asks(), own(r), r.Pace.Raised)
	}
}

// One "You should have asked" does the same.
func TestExec_AMarkRaisesAsk(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	s.lib = t.TempDir()
	work(t, r, "done.txt", "ok\n")
	s.write(decisionsFile, "- [medium] One retry; not three.\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	if err := review.AppendJSONL(r.ReviewStore+"/"+library.ShouldHaveAskedFile, library.AskedMark{ID: "e1", SetID: "d", Text: "One retry", At: 1}); err != nil {
		t.Fatal(err)
	}
	s.approve()
	if _, r, _ = s.call(true); !strings.Contains(r.Pace.Raised, "You should have asked") || r.asks() != AskMedium {
		t.Fatalf("marks %d raised %q", r.Pace.Marks, r.Pace.Raised)
	}
}

// Quick recommended answers make handcar offer to ask less, once. Only the
// reviewer's Yes lowers the level, and it is kept when they say so.
func TestExec_PaceNeverLowersItself(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	s.lib = t.TempDir()
	r.Ask = AskAll
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar a = 1\nvar b = 2\nvar c = 3\nvar d = 4\n")
	decide := func(from int) {
		var lines []string
		for i := from; i < from+4; i++ {
			lines = append(lines, "- [low] Decision "+string(rune('a'+i))+". login.go:"+string(rune('3'+i-from)))
		}
		s.write(decisionsFile, strings.Join(lines, "\n")+"\n")
	}
	answer := func(r *Run) {
		s.reviews.cards, s.reviews.at = map[string][]string{}, map[string]time.Time{}
		at := time.Now()
		for _, c := range r.Brief {
			if c.Rule != digestRule {
				at = at.Add(5 * time.Second)
				s.reviews.cards[c.ID], s.reviews.at[c.ID] = []string{briefFine}, at
			}
		}
	}
	decide(0)
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || len(own(r)) != 4 {
		t.Fatalf("stage %q err %v own %q\n%s", r.Stage, err, own(r), out)
	}
	answer(r)
	s.approve()
	if _, r, _ = s.call(true); r.Pace.Streak != 4 || r.Ask != AskAll {
		t.Fatalf("streak %d ask %q", r.Pace.Streak, r.Ask)
	}
	// An answer that took its time ends the streak.
	slow := *r
	slow.Pace.Counted = nil
	s.reviews.at[r.Brief[1].ID] = s.reviews.at[r.Brief[0].ID].Add(time.Minute)
	(Deps{Store: s.store, Reviews: s.reviews, Out: &s.out}).paceFrom(&slow, []paceAnswer{{card: r.Brief[0], fine: true, alone: true}, {card: r.Brief[1], fine: true, alone: true}})
	if slow.Pace.Streak != 0 {
		t.Errorf("streak %d after a slow answer", slow.Pace.Streak)
	}
	decide(4)
	_, r = reviewAgain(t, s, r)
	if askedWith(s, paceFast) != nil {
		t.Fatal("offered after four answers")
	}
	answer(r)
	s.approve()
	if _, r, _ = s.call(true); r.Pace.Streak != 8 || r.Ask != AskAll {
		t.Fatalf("streak %d ask %q: handcar lowered the level by itself", r.Pace.Streak, r.Ask)
	}
	// The next review carries the offer. Unanswered, nothing changes.
	s.reviews.cards, s.reviews.asked = nil, nil
	work(t, r, "more.go", "package login\n\nvar e = 5\n")
	_, r = reviewAgain(t, s, r)
	offer := askedWith(s, paceFast)
	if offer == nil || !strings.Contains(offer.Steps[0].Prompt, "You accepted 8 recommendations in a row") || offer.Level != review.LevelLow {
		t.Fatalf("no offer: %+v", s.reviews.asked)
	}
	s.reviews.cards = map[string][]string{}
	for _, c := range r.Brief {
		if c.Rule != digestRule {
			s.reviews.cards[c.ID] = []string{briefFine}
		}
	}
	s.approve()
	if _, r, _ = s.call(true); r.Ask != AskAll {
		t.Fatalf("ask %q with the offer unanswered", r.Ask)
	}
	// It is made once.
	s.reviews.asked = nil
	work(t, r, "more.go", "package login\n\nvar e = 6\n")
	if _, r = reviewAgain(t, s, r); askedWith(s, paceFast) != nil {
		t.Fatal("offered a second time")
	}
	// Yes, for the repository.
	r.Pace.Offered, r.Pace.Counted = false, nil
	work(t, r, "more.go", "package login\n\nvar e = 7\n")
	_, r = reviewAgain(t, s, r)
	s.reviews.cards[paceFast+r.ID] = []string{paceYes, paceKeep}
	s.reviews.at[paceFast+r.ID] = time.Now()
	s.approve()
	out, r, _ = s.call(true)
	if r.Ask != AskHigh || !strings.Contains(out, "PACE   You chose to be asked only what matters. Kept for this repository.") {
		t.Fatalf("ask %q\n%s", r.Ask, out)
	}
	if kept := loadRepoSettings(s.lib)[repoKey(t.Context(), r.Repo)]; kept.Ask != AskHigh {
		t.Errorf("kept %q", kept.Ask)
	}
}

// A fourth stop asks, once, which kinds of decision should stop a run. A
// kind left unticked is listed from then on; what handcar finds still stops.
func TestPace_SlowRunAsksKinds(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	s.lib = t.TempDir()
	r.Pace.Stops = slowStops - 1
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 1\n")
	s.write(decisionsFile, "- [high api] Login returns an error value; not a panic. login.go:3\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
	q := askedWith(s, paceSlow)
	if q == nil || !q.Steps[0].Multi || len(q.Steps[0].Options) != len(HighKinds) || !strings.Contains(q.Steps[0].Prompt, "4 stops so far") || q.Level != review.LevelLow {
		t.Fatalf("no question about kinds: %+v", s.reviews.asked)
	}
	if got := own(r); len(got) != 1 {
		t.Fatalf("own %q", got)
	}
	// Everything but the public API, for the repository.
	s.reviews.cards = map[string][]string{paceSlow + r.ID: {"A change to what a user can do", "Stored data and its format", "Architecture", paceKeep}}
	s.reviews.at = map[string]time.Time{paceSlow + r.ID: time.Now()}
	for _, c := range r.Brief {
		if c.Rule != digestRule {
			s.reviews.cards[c.ID] = []string{briefFine}
		}
	}
	s.approve()
	out, r, _ = s.call(true)
	if slices.Contains(r.Pace.Kinds, "api") || len(r.Pace.Kinds) != 3 || !strings.Contains(out, "PACE   You chose what stops a run") {
		t.Fatalf("kinds %v\n%s", r.Pace.Kinds, out)
	}
	if st := r.Pace.Stats["api"]; st.Asked != 1 || st.Fine != 1 {
		t.Errorf("stats %+v", r.Pace.Stats)
	}
	if kept := loadRepoSettings(s.lib)[repoKey(t.Context(), r.Repo)]; len(kept.Kinds) != 3 {
		t.Errorf("kept %+v", kept)
	}
	// The next API decision is listed. A skipped test and a change a user
	// sees still stop the run. The question is not asked again.
	s.reviews.cards, s.reviews.asked = nil, nil
	work(t, r, "login_test.go", "package login\n\nimport \"testing\"\n\nfunc TestLogin(t *testing.T) {\n\tt.Skip(\"later\")\n}\n")
	s.write(decisionsFile, "- [high api] Logout returns an error value too. login.go:3\n- [high user] The sign-in page shows the retry. login.go:1\n")
	_, r = reviewAgain(t, s, r)
	if askedWith(s, paceSlow) != nil {
		t.Error("asked about kinds a second time")
	}
	got := strings.Join(own(r), "\n")
	if !strings.Contains(got, "sign-in page shows the retry") || strings.Contains(got, "Logout returns") || !strings.Contains(strings.ToLower(got), "skip") {
		t.Errorf("cards of their own:\n%s", got)
	}
	if l := listed(r); len(l) != 1 || !strings.Contains(l[0], "Logout returns") {
		t.Errorf("listed %q", l)
	}
}

// The reviewer's choice on the run's page is taken up before the next
// question, and a kept one starts the next run in that repository.
func TestPace_SetOnTheRunPage(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	s.lib = t.TempDir()
	if err := s.store.SetPace(r.ID, PaceChoice{Level: "loud"}); err == nil {
		t.Fatal("a level that is none was taken")
	}
	work(t, r, "done.txt", "ok\n")
	s.write(decisionsFile, "- [medium] One retry; not three.\n")
	if err := s.store.SetPace(r.ID, PaceChoice{Level: AskMedium, Keep: true}); err != nil {
		t.Fatal(err)
	}
	if got := s.store.AskNow(r); got != AskMedium {
		t.Errorf("the page shows %q before the run took the choice up", got)
	}
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageCodeReview || r.Ask != AskMedium || len(own(r)) != 1 || !strings.Contains(out, "PACE   You set what stops the run: design choices too. Kept for this repository.") {
		t.Fatalf("stage %q err %v ask %q own %q\n%s", r.Stage, err, r.Ask, own(r), out)
	}
	if _, ok := s.store.PendingPace(r.ID); ok {
		t.Error("the choice still waits")
	}
	next := &Run{RepoState: RepoState{Repo: r.Repo}}
	(Deps{Store: s.store, Library: s.lib}).takePace(t.Context(), next)
	if next.Ask != AskMedium {
		t.Errorf("the next run here starts with %q", next.Ask)
	}
}

// Words in the task that ask to go slowly reach the reviewer as a proposal
// with the plan. Their Yes sets the run's pace, and nothing is kept.
func TestPace_PlanProposesFromTheTask(t *testing.T) {
	r := &Run{ID: "r-1"}
	q, level := paceProposal(r, "# Plan\n\n## Ask me\n\nmedium: \"go step by step\"\n\n## Steps\n\n1. Build.\n")
	if q == nil || level != AskMedium || !strings.Contains(q.Steps[0].Prompt, "design choices too") || !strings.Contains(q.Steps[0].Prompt, "\"go step by step\"") || q.Level != review.LevelLow {
		t.Fatalf("level %q question %+v", level, q)
	}
	if q, _ := paceProposal(r, "# Plan\n\n## Steps\n\n1. Build.\n"); q != nil {
		t.Error("a plan with no such part proposes a pace")
	}
	if q, _ := paceProposal(r, "## Ask me\n\nwhatever you like\n"); q != nil {
		t.Error("a line that names no level proposes a pace")
	}
	r.Ask = AskAll
	if q, _ := paceProposal(r, "## Ask me\n\nmedium\n"); q != nil {
		t.Error("proposed over a pace the reviewer set")
	}
}

// The plan's proposal is a card on the goal and plan page. The reviewer's Yes
// sets the run's pace and keeps nothing for the repository.
func TestPace_PlanProposalOnTheApprovalPage(t *testing.T) {
	old := samplePlan
	t.Cleanup(func() { samplePlan = old })
	samplePlan = old + "\n## Ask me\n\nmedium: \"take it step by step\"\n"
	s := toApproval(t)
	s.lib = t.TempDir()
	r, err := s.store.Load(s.id)
	if err != nil {
		t.Fatal(err)
	}
	q := askedWith(s, pacePlan)
	if q == nil || !strings.Contains(q.Steps[0].Prompt, "\"take it step by step\"") {
		t.Fatalf("no proposal on the page: %+v", s.reviews.asked)
	}
	s.reviews.cards = map[string][]string{pacePlan + r.ID: {pacePlanYes}}
	s.approvePage(approvalFile)
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageBuild || r.Ask != AskMedium || !strings.Contains(out, "PACE   You took the pace the plan proposed. What stops this run: design choices too.") {
		t.Fatalf("stage %q ask %q err %v\n%s", r.Stage, r.Ask, err, out)
	}
	if kept := loadRepoSettings(s.lib)[repoKey(t.Context(), r.Repo)]; kept.Ask != "" {
		t.Errorf("kept for the repository: %+v", kept)
	}
}

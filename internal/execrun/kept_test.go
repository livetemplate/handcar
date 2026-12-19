package execrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/review"
)

// approvalOn is a plan-first run on repo, at its goal and plan page, with the
// library at lib. goal is the goal the agent drafted.
func approvalOn(t *testing.T, repo, lib, goal string, plan ...string) *session {
	t.Helper()
	if repo == "" {
		repo = execruntest.GitRepo(t)
	}
	if plan == nil {
		plan = []string{samplePlan}
	}
	s := &session{t: t, store: newStore(t), reviews: &fakeReviews{}, forge: &fakeForge{}, notes: &fakeNotifier{}, lib: lib}
	r, err := s.store.Create(repo, "fix the login", Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.id = r.ID
	r.PlanFirst, r.NoWatch = true, true
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.call(false)
	s.write(planFile, plan[0])
	s.call(true)
	s.write(goalFile, goal)
	if _, r, err = s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageGoalReview {
		t.Fatalf("approval page: stage %q err %v", r.Stage, err)
	}
	return s
}

// next is `exec next`, past the learning task a run with a library hands out
// after an approval.
func (s *session) next() (string, *Run) {
	s.t.Helper()
	all := ""
	for range 3 {
		out, r, _ := s.call(true)
		all += out
		if !strings.Contains(out, "DO     learn") {
			return all, r
		}
	}
	s.t.Fatalf("still learning:\n%s", all)
	return "", nil
}

func askedWith(s *session, prefix string) *review.QuestionSet {
	for i, q := range s.reviews.asked {
		if strings.HasPrefix(q.ID, prefix) {
			return &s.reviews.asked[i]
		}
	}
	return nil
}

// The first run on a repository asks whether the goal's commands run. A later
// run there shows the kept answer on one card and asks nothing. A goal with a
// command the reviewer has not let run is asked about, and Ask me again
// forgets the kept answers.
func TestKept_SecondRunAsksNoSettings(t *testing.T) {
	first := toApproval(t)
	first.lib = t.TempDir()
	r, _ := first.store.Load(first.id)
	repo, lib := r.Repo, first.lib
	if askedWith(first, checksQuestion) == nil || askedWith(first, keptQuestion) != nil {
		t.Fatalf("the first run asked %+v", first.reviews.asked)
	}
	first.reviews.steps = map[string][]string{"run": {runThem}, stackStep: {stackNo}}
	first.approvePage(approvalFile)
	if _, r := first.next(); r.Stage != StageBuild {
		t.Fatalf("the first run's approval: stage %q", r.Stage)
	}
	kept := loadRepoSettings(lib)[repoKey(context.Background(), repo)]
	if !slices.Contains(kept.Checks, "test -f done.txt") || kept.NoChecks {
		t.Fatalf("kept = %+v", kept)
	}

	second := approvalOn(t, repo, lib, buildGoal)
	card := askedWith(second, keptQuestion)
	if card == nil || askedWith(second, checksQuestion) != nil {
		t.Fatalf("the second run asked %+v", second.reviews.asked)
	}
	if p := card.Steps[0].Prompt; !strings.Contains(p, "test -f done.txt") || card.Level != review.LevelLow {
		t.Errorf("the kept card: level %q, prompt %q", card.Level, p)
	}
	// Unanswered, the kept answers stand: the commands run.
	second.approvePage(approvalFile)
	out, r := second.next()
	if r.Stage != StageBuild || r.SkipChecks || !strings.Contains(out, "check(s) will be run") {
		t.Fatalf("stage %q skip %v\n%s", r.Stage, r.SkipChecks, out)
	}

	// A command the reviewer has not let run before is asked about.
	third := approvalOn(t, repo, lib, strings.ReplaceAll(buildGoal, "test -f done.txt", "test -f other.txt"))
	if askedWith(third, checksQuestion) == nil || askedWith(third, keptQuestion) != nil {
		t.Fatalf("a new command was not asked about: %+v", third.reviews.asked)
	}

	// Ask me again: the page opens again with the question, and nothing is kept.
	fourth := approvalOn(t, repo, lib, buildGoal)
	card = askedWith(fourth, keptQuestion)
	fourth.reviews.cards = map[string][]string{card.ID: {keptAsk}}
	fourth.approvePage(approvalFile)
	out, r = fourth.next()
	if r.Stage != StageGoalReview || !strings.Contains(out, "REVIEW opens again: the reviewer asked for the settings questions") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	if askedWith(fourth, checksQuestion) == nil {
		t.Errorf("the page did not ask again:\n%s", out)
	}
	if kept = loadRepoSettings(lib)[repoKey(context.Background(), repo)]; len(kept.Checks) != 0 {
		t.Errorf("still kept: %+v", kept)
	}
}

// A kept "Run them" does not cover a command added to the goal on the page.
func TestKept_GoalEditedOnThePageAsks(t *testing.T) {
	first := toApproval(t)
	first.lib = t.TempDir()
	r, _ := first.store.Load(first.id)
	first.reviews.steps = map[string][]string{"run": {runThem}, stackStep: {stackNo}}
	first.approvePage(approvalFile)
	if _, r := first.next(); r.Stage != StageBuild {
		t.Fatalf("the first run's approval: stage %q", r.Stage)
	}

	second := approvalOn(t, r.Repo, first.lib, buildGoal)
	second.write(approvalFile, strings.ReplaceAll(second.read(approvalFile), "test -f done.txt", "rm -rf build && test -f done.txt"))
	second.approvePage(approvalFile)
	out, r := second.next()
	if r.Stage != StageGoalReview || !strings.Contains(out, "REVIEW opens again: the kept settings are not the ones the page showed") {
		t.Fatalf("stage %q\n%s\n%s", r.Stage, out, second.read(approvalFile))
	}
	if askedWith(second, checksQuestion) == nil {
		t.Errorf("the new command was not asked about: %+v", second.reviews.asked)
	}
}

// A ticket's Send is kept beside its states: the first run on a tracker
// answers both on one page, and neither answer wipes the other.
func TestKept_TicketSendSurvivesTheStates(t *testing.T) {
	tr := &fakeTracker{}
	s := toTicketApproval(t, tr)
	s.reviews.steps = map[string][]string{"run": {runThem}, stackStep: {stackNo}, "send": {ticketSend}, stepStarted: {"In progress"}}
	s.approvePage(approvalFile)
	_, r := s.next()
	if r.Stage != StageBuild {
		t.Fatalf("stage %q", r.Stage)
	}
	var kept map[string]string
	for _, m := range loadTicketMaps(s.lib) {
		kept = m
	}
	if kept[ticketSendKey] != keptSend || kept[stepStarted] != "In progress" {
		t.Fatalf("kept for the tracker = %v", kept)
	}
	d := Deps{Library: s.lib, Trackers: s.trackers}
	if k := d.keptFor(context.Background(), r, ParseGoal(buildGoal)); k == nil || k.ticket != keptSend {
		t.Errorf("a later run would ask again: %+v", k)
	}
}

// The kept answers a run uses are the ones its page showed. When another run
// changes them while the page is open, the page opens again with them.
func TestKept_ChangedWhileThePageWasOpen(t *testing.T) {
	first := toApproval(t)
	first.lib = t.TempDir()
	r, _ := first.store.Load(first.id)
	first.reviews.steps = map[string][]string{"run": {runThem}, stackStep: {stackNo}}
	first.approvePage(approvalFile)
	if _, r := first.next(); r.Stage != StageBuild {
		t.Fatalf("the first run's approval: stage %q", r.Stage)
	}

	second := approvalOn(t, r.Repo, first.lib, buildGoal)
	shown := askedWith(second, keptQuestion)
	if shown == nil || !strings.Contains(shown.Steps[0].Prompt, "handcar runs") {
		t.Fatalf("the kept card: %+v", shown)
	}
	// Another run's reviewer answers "Run nothing" here meanwhile.
	key := repoKey(context.Background(), r.Repo)
	if err := updateRepoSettings(first.lib, func(all map[string]RepoSettings) (bool, error) {
		s := all[key]
		s.NoChecks = true
		all[key] = s
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	second.approvePage(approvalFile)
	out, r2 := second.next()
	if r2.Stage != StageGoalReview || r2.SkipChecks || !strings.Contains(out, "REVIEW opens again: the kept settings are not the ones the page showed") {
		t.Fatalf("stage %q skip %v\n%s", r2.Stage, r2.SkipChecks, out)
	}
	var again *review.QuestionSet
	for i, q := range second.reviews.asked {
		if strings.HasPrefix(q.ID, keptQuestion) {
			again = &second.reviews.asked[i]
		}
	}
	if again == nil || again.ID == shown.ID || !strings.Contains(again.Steps[0].Prompt, "no command is run") {
		t.Errorf("the page did not show the changed answers: %+v", again)
	}
}

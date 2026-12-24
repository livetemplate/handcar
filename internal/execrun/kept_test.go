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
	r, err := s.store.Create(repo, "fix the login", Options{Size: SizeLarge})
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

// With nothing kept, the page decides the plain answers and shows one card:
// the goal's commands run, and no question about them is asked. Nothing is
// kept by the decision, so the reviewer's own answer on a later run still wins.
func TestKept_DecidedWhenNothingKept(t *testing.T) {
	lib := t.TempDir()
	s := approvalOn(t, "", lib, buildGoal)
	r, _ := s.store.Load(s.id)
	card := askedWith(s, keptQuestion)
	if card == nil || askedWith(s, checksQuestion) != nil {
		t.Fatalf("the page asked %+v", s.reviews.asked)
	}
	if p := card.Steps[0].Prompt; !strings.Contains(p, "Settings for this run") || !slices.Equal(shownTexts(*card), []string{"test -f done.txt"}) || card.Level != review.LevelLow {
		t.Errorf("the card: level %q, prompt %q", card.Level, p)
	}
	s.approvePage(approvalFile)
	out, r := s.next()
	if r.Stage != StageBuild || r.SkipChecks || !strings.Contains(out, "check(s) will be run") {
		t.Fatalf("stage %q skip %v\n%s", r.Stage, r.SkipChecks, out)
	}
	if kept := loadRepoSettings(s.lib)[repoKey(context.Background(), r.Repo)]; len(kept.Checks) != 0 || kept.NoChecks {
		t.Errorf("a decision was kept as an answer: %+v", kept)
	}
}

// A stack found in the repository is a command the repository chose: the page
// asks about it until the reviewer has answered, and then it stands.
func TestKept_FoundStackIsAskedOnce(t *testing.T) {
	d := Deps{Library: t.TempDir()}
	repo := t.TempDir()
	r := &Run{M3: true, StackFound: "make dev"}
	r.Repo = repo
	g := ParseGoal(buildGoal)
	if k := d.keptFor(context.Background(), r, g, ""); k != nil {
		t.Fatalf("a stack the reviewer never approved was decided: %+v", k)
	}
	key := repoKey(context.Background(), repo)
	if err := updateRepoSettings(d.Library, func(all map[string]RepoSettings) (bool, error) {
		all[key] = RepoSettings{Stack: "make dev"}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if k := d.keptFor(context.Background(), r, g, ""); k == nil || k.stack != "make dev" {
		t.Fatalf("the approved stack did not stand: %+v", k)
	}
	// Forgetting touches this repository only, and never one with no answers.
	other := t.TempDir()
	if err := updateRepoSettings(d.Library, func(all map[string]RepoSettings) (bool, error) {
		all[repoKey(context.Background(), other)] = RepoSettings{Stack: "make other"}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.forgetAnswers(context.Background(), r, ""); err != nil {
		t.Fatal(err)
	}
	all := loadRepoSettings(d.Library)
	if all[key].Stack != "" || all[repoKey(context.Background(), other)].Stack != "make other" {
		t.Errorf("forget reset the wrong repository: %+v", all)
	}
	if _, ok := all[repoKey(context.Background(), "")]; ok {
		t.Error("forget wrote an entry for no repository")
	}
}

// An answer the reviewer gave on an earlier run wins over the decision, and
// Ask me again opens the page with each question and keeps it asking.
func TestKept_EarlierAnswerWins(t *testing.T) {
	lib := t.TempDir()
	s := approvalOn(t, "", lib, buildGoal)
	r, _ := s.store.Load(s.id)
	repo := r.Repo
	key := repoKey(context.Background(), repo)
	if err := updateRepoSettings(lib, func(all map[string]RepoSettings) (bool, error) {
		all[key] = RepoSettings{NoChecks: true}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	second := approvalOn(t, repo, lib, buildGoal)
	card := askedWith(second, keptQuestion)
	if card == nil || !strings.Contains(card.Steps[0].Prompt, "no command is run") {
		t.Fatalf("the card: %+v", card)
	}
	second.approvePage(approvalFile)
	if _, r := second.next(); r.Stage != StageBuild || !r.SkipChecks {
		t.Fatalf("stage %q skip %v: the kept answer was not used", r.Stage, r.SkipChecks)
	}

	// Ask me again: the page opens again with the question, nothing is kept,
	// and the decision does not come back.
	third := approvalOn(t, repo, lib, buildGoal)
	card = askedWith(third, keptQuestion)
	third.reviews.cards = map[string][]string{card.ID: {keptAsk}}
	third.approvePage(approvalFile)
	out, r := third.next()
	if r.Stage != StageGoalReview || !r.AskAgain || !strings.Contains(out, "REVIEW opens again: the reviewer asked for the settings questions") {
		t.Fatalf("stage %q ask again %v\n%s", r.Stage, r.AskAgain, out)
	}
	if askedWith(third, checksQuestion) == nil {
		t.Errorf("the page did not ask again:\n%s", out)
	}
	if kept := loadRepoSettings(lib)[key]; len(kept.Checks) != 0 || kept.NoChecks {
		t.Errorf("still kept: %+v", kept)
	}
}

// A goal edited on the page is not the goal the card listed: the page opens
// again with a card for the commands now in it.
func TestGoalChangeAsksAgain(t *testing.T) {
	s := approvalOn(t, "", t.TempDir(), buildGoal)
	s.write(approvalFile, strings.ReplaceAll(s.read(approvalFile), "test -f done.txt", "rm -rf build && test -f done.txt"))
	s.approvePage(approvalFile)
	out, r := s.next()
	if r.Stage != StageGoalReview || !strings.Contains(out, "REVIEW opens again: the kept settings are not the ones the page showed") {
		t.Fatalf("stage %q\n%s\n%s", r.Stage, out, s.read(approvalFile))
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
	if k := d.keptFor(context.Background(), r, ParseGoal(buildGoal), ""); k == nil || k.ticket != keptSend {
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

package execrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/review"
)

// Each rule of the brief finds its line, on the side it sits.
func TestBrief_Rules(t *testing.T) {
	repo := execruntest.GitRepo(t)
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("auth/login_test.go", "package auth\n\nfunc TestLogin(t *testing.T) {\n\tassert.True(t, ok)\n}\n")
	write("old_test.go", "package x\n\nfunc TestOld(t *testing.T) { assert.True(t, ok) }\n")
	write(".github/workflows/ci.yml", "on: push\n")
	write("go.mod", "module x\n\ngo 1.22\n")
	write(".githooks/pre-commit", "#!/bin/sh\n")
	execruntest.Git(t, repo, "add", ".")
	execruntest.Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-qm", "base")
	base := execruntest.Git(t, repo, "rev-parse", "HEAD")

	write("auth/login_test.go", "package auth\n\nfunc TestLogin(t *testing.T) {\n\tt.Skip(\"flaky\")\n}\n")
	write("auth/login.go", "package auth\n\nfunc f() { //nolint:errcheck\n}\n")
	write(".github/workflows/ci.yml", "on: [push, pull_request]\n")
	write("go.mod", "module x\n\ngo 1.22\n\nrequire github.com/acme/retry v1.2.0\n")
	if err := os.Remove(filepath.Join(repo, "old_test.go")); err != nil {
		t.Fatal(err)
	}
	// A hook made executable: a mode change, with no line in the diff.
	if err := os.Chmod(filepath.Join(repo, ".githooks", "pre-commit"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo, Base: base}}
	tree, err := workTree(context.Background(), filepath.Join(t.TempDir(), "i"), r)
	if err != nil {
		t.Fatal(err)
	}
	cards, err := briefFindings(context.Background(), r, r.from(), tree)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]BriefCard{}
	hook := false
	for _, c := range cards {
		if c.File == ".githooks/pre-commit" {
			hook = c.Rule == "CI or hook change"
			continue
		}
		got[c.Rule] = c
	}
	if !hook {
		t.Error("a hook made executable got no card")
	}
	for rule, want := range map[string]BriefCard{
		"skipped test":      {High: true, File: "auth/login_test.go", Line: 4, Side: "new"},
		"removed assertion": {High: true, File: "auth/login_test.go", Line: 4, Side: "old"},
		"lint suppression":  {High: true, File: "auth/login.go", Line: 3, Side: "new"},
		"CI or hook change": {High: true, File: ".github/workflows/ci.yml"},
		"new dependency":    {File: "go.mod", Line: 5, Side: "new"},
		"deleted file":      {File: "old_test.go"},
	} {
		c, ok := got[rule]
		if !ok || c.high() != want.high() || c.File != want.File || c.Line != want.Line || c.Side != want.Side {
			t.Errorf("%s: got %+v (found %v)", rule, c, ok)
		}
	}
	if len(cards) != 7 {
		t.Errorf("%d cards: %+v", len(cards), cards)
	}
}

// The agent's decisions sit at the lines they name. High cards stand alone,
// past six in one card that lists them; every medium and low one is an entry
// of the one digest card.
func TestBrief_Limit(t *testing.T) {
	repo := execruntest.GitRepo(t)
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo}}
	ds := briefDecisions(r, "- Kept the old API. a.txt:1\n- Chose a map over a slice.\n- Moved it. nowhere.go:3\n")
	if ds[0].File != "a.txt" || ds[0].Line != 1 || ds[1].File != "" || ds[2].File != "" || !ds[0].Agent {
		t.Fatalf("decisions = %+v", ds)
	}
	var found []BriefCard
	for i := 0; i < 7; i++ {
		found = append(found, BriefCard{Rule: "new dependency", File: "go.mod", Line: i + 1, Side: "new", Text: "x"})
	}
	found = append(found, BriefCard{Rule: "lint suppression", High: true, File: "a.go", Line: 9, Side: "new", Text: "y"})
	cards := r.briefCards(found, ds, "")
	if len(cards) != 2 || !cards[0].high() || cards[1].Rule != digestRule || len(cards[1].Entries) != 10 {
		t.Fatalf("cards = %+v", cards)
	}
	q := cards[1].question()
	// The prompt says what was decided, in 50 words at most, and counts only
	// what it has no room for.
	p := q.Steps[0].Prompt
	if want := "Kept the old API. Chose a map over a slice. Moved it. New dependency in go.mod (7). Fine as is?"; p != want {
		t.Errorf("the digest's prompt = %q\n   want %q", p, want)
	}
	if err := review.ValidateQuestionSet(review.NormalizeQuestionSet(q)); err != nil {
		t.Errorf("the digest is not a valid question: %v", err)
	}
	ids := map[string]bool{}
	for _, c := range flat(cards) {
		if ids[c.ID] || !strings.HasPrefix(c.ID, besideQuestion+"brief-") {
			t.Errorf("id %q", c.ID)
		}
		ids[c.ID] = true
	}

	// Seven high decisions: five stand alone, the rest are listed on one card.
	var high []BriefCard
	for i := 0; i < 7; i++ {
		high = append(high, BriefCard{Rule: "the agent's decision", Agent: true, Level: review.LevelHigh, File: "a.go", Line: i + 1, Side: "new", Text: "Decision " + string(rune('A'+i))})
	}
	cards = r.briefCards(nil, high, "")
	more := cards[len(cards)-1]
	if len(cards) != briefMax || more.Rule != "more" || !more.high() {
		t.Fatalf("cards = %+v", cards)
	}
	if lines := strings.Split(more.Text, "\n"); len(lines) != 2 || lines[1] != "• Decision G (a.go:7)" {
		t.Errorf("the card's list = %q", more.Text)
	}
	if p := more.question().Steps[0].Prompt; !strings.HasPrefix(p, "More for you to judge:\n• ") || !strings.HasSuffix(p, "\n\nFine as is?") {
		t.Errorf("the card's prompt = %q", p)
	}
}

// TestBrief_Levels covers every row of the plan's contract: what handcar sets
// from the diff, and what the agent sets in its decisions file.
func TestBrief_Levels(t *testing.T) {
	repo := execruntest.GitRepo(t)
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo}}
	for rule, want := range map[string]string{
		"CI or hook change": review.LevelHigh, "skipped test": review.LevelHigh, "removed assertion": review.LevelHigh,
		"lint suppression": review.LevelHigh, "new dependency": review.LevelMedium, "deleted file": review.LevelMedium,
	} {
		// A finding as briefFindings makes it: high or not.
		c := BriefCard{Rule: rule, High: want == review.LevelHigh, File: "x", Text: "t"}
		if got := r.briefCards([]BriefCard{c}, nil, ""); flat(got)[len(flat(got))-1].level() != want {
			t.Errorf("%s: %+v, want %s", rule, got, want)
		}
	}
	ds := briefDecisions(r, "- [high] One saved copy per session; not a copy per tab (about 1 hour to redo). a.txt:1\n"+
		"- [medium] A map, not a slice.\n- [low] Renamed the helper.\n- Said nothing about its level.\n")
	for i, want := range []string{review.LevelHigh, review.LevelMedium, review.LevelLow, review.LevelMedium} {
		if ds[i].level() != want || strings.HasPrefix(ds[i].Text, "[") {
			t.Errorf("decision %d: level %q text %q, want %s", i, ds[i].level(), ds[i].Text, want)
		}
	}
	// What the agent did not build is the card's other option, with its cost.
	if ds[0].Alt != "a copy per tab" || ds[0].Cost != "about 1 hour to redo" {
		t.Fatalf("alt %q cost %q", ds[0].Alt, ds[0].Cost)
	}
	cards := r.briefCards(nil, ds, "")
	if len(cards) != 2 || !cards[0].high() || len(cards[1].Entries) != 3 {
		t.Fatalf("cards = %+v", cards)
	}
	opts := cards[0].question().Steps[0].Options
	if opts[0].Label != briefFine || opts[1].Label != "A copy per tab" || !strings.Contains(opts[1].Detail, "about 1 hour to redo") {
		t.Errorf("options = %+v", opts)
	}
	if q := cards[0].question(); q.Level != review.LevelHigh {
		t.Errorf("the question's level = %q", q.Level)
	}
}

// The agent can raise a level and cannot lower one: a decision it calls low,
// on a line or a file where a rule found something high, is high.
func TestBrief_AgentCannotLower(t *testing.T) {
	repo := execruntest.GitRepo(t)
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo}}
	if err := os.MkdirAll(filepath.Join(repo, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"a_test.go": "package a\n\nfunc TestA(t *testing.T) { t.Skip() }\n", ".github/ci.yml": "on: push\n", "b.go": "package b\n"} {
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	skip := BriefCard{Rule: "skipped test", High: true, File: "a_test.go", Line: 3, Side: "new", Text: "This line skips a test.", Key: "x"}
	ci := BriefCard{Rule: "CI or hook change", High: true, File: ".github/ci.yml", Text: "The work changes a CI or hook file."}
	ds := briefDecisions(r, "- [low] Skipped the flaky test. a_test.go:3\n- [low] Run CI on push only. .github/ci.yml:1\n- [low] A helper. b.go:1\n- [high] Raised by the agent. b.go:1\n")
	levels := map[string]string{}
	for _, c := range flat(r.briefCards([]BriefCard{skip, ci}, ds, "")) {
		if c.Agent {
			levels[c.said()] = c.level()
		}
	}
	want := map[string]string{"Skipped the flaky test.": review.LevelHigh, "Run CI on push only.": review.LevelHigh, "A helper.": review.LevelLow, "Raised by the agent.": review.LevelHigh}
	for said, level := range want {
		if levels[said] != level {
			t.Errorf("%q is %q, want %q (all: %v)", said, levels[said], level, levels)
		}
	}
}

// A card's id does not hold its line's number: a card that moved keeps its
// id, and with it the reviewer's answer.
func TestBrief_MovedCardKeepsAnswer(t *testing.T) {
	repo := execruntest.GitRepo(t)
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo}}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(found []BriefCard, decisions string) []string {
		var out []string
		for _, c := range flat(r.briefCards(found, briefDecisions(r, decisions), "")) {
			if c.Rule != digestRule {
				out = append(out, c.ID)
			}
		}
		return out
	}
	lint := func(line int) []BriefCard {
		return []BriefCard{{Rule: "lint suppression", High: true, File: "a.go", Line: line, Side: "new", Text: "This line turns a lint check off.", Key: "f() //nolint"}}
	}
	write("package a\nvar limit = 3\n")
	before := ids(lint(2), "- [high] The limit is three. a.go:2\n- A helper. a.go:1\n")
	write("package a\n\n// moved down\nvar limit = 3\n")
	after := ids(lint(4), "- [high] The limit is three. a.go:4\n- A helper. a.go:1\n")
	if !slices.Equal(before, after) {
		t.Fatalf("the cards moved and their ids changed:\n%v\n%v", before, after)
	}
	// Two findings that say the same of the same text stay two cards.
	two := append(lint(2), lint(9)...)
	two[0].High, two[1].High = false, false // entries, not one grouped card
	if got := ids(two, ""); len(got) != 2 || got[0] == got[1] {
		t.Errorf("two like findings: ids %v", got)
	}
}

// A settled card comes back only when the line under it changed, and then
// says what the line was.
func TestBrief_ChangedLinesAskAgain(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 2\n")
	s.write(decisionsFile, "- Retry twice. login.go:3\n- [low] A second one. login.go:1\n")
	_, r, _ = s.call(true)
	if r.Stage != StageCodeReview || len(r.Brief) != 1 || r.Brief[0].Rule != digestRule || len(r.Brief[0].Entries) != 2 {
		t.Fatalf("stage %q brief %+v", r.Stage, r.Brief)
	}
	digest, entry := r.Brief[0].ID, r.Brief[0].Entries[0].ID
	// Fine as is on the digest settles its entries. A comment sends the work back.
	s.reviews.cards = map[string][]string{digest: {briefFine}}
	s.approve()
	if _, r, _ = s.call(true); !r.BriefSettled[entry] {
		t.Fatalf("Fine as is did not settle the entries: %+v", r.BriefSettled)
	}
	// The same work reviewed again: the digest keeps its id, so its answer stands.
	r.Stage, r.Handed = StageCodeReview, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	_, r, _ = s.call(true)
	if r.Brief[0].ID != digest || !r.Brief[0].Entries[0].Settled {
		t.Fatalf("the settled digest was asked again as %q (was %q): %+v", r.Brief[0].ID, digest, r.Brief[0])
	}
	// The line under the first entry changes: that entry is asked again, new,
	// with what the line was; the other stays settled.
	work(t, r, "login.go", "package login\n\nvar retries = 5\n")
	r.Stage, r.Handed = StageCodeReview, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	out, r, _ := s.call(true)
	e := r.Brief[0].Entries
	if r.Brief[0].ID == digest || e[0].ID == entry || e[0].Settled || !e[0].New || !strings.Contains(e[0].Note, "var retries = 2") || !e[1].Settled || e[1].New {
		t.Fatalf("after the line changed: digest %q entries %+v", r.Brief[0].ID, e)
	}
	if !strings.Contains(out, "BRIEF  1 new since the last round") {
		t.Errorf("the task does not say how many are new:\n%s", out)
	}
	if p := r.Brief[0].question().Steps[0].Prompt; !strings.HasPrefix(p, "New: ") || !strings.Contains(p, " Earlier: ") {
		t.Errorf("the digest's prompt = %q", p)
	}
}

// A digest entry the reviewer pulled out and answered with what the agent did
// not build sends the work back once; the other entries stand.
func TestBrief_ReversedEntryGoesBackOnce(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 2\n")
	s.write(decisionsFile, "- Retry twice; not three times (10 minutes to redo). login.go:3\n- [low] A second one. login.go:1\n")
	_, r, _ = s.call(true)
	d := r.Brief[0]
	s.reviews.cards = map[string][]string{d.ID: {briefFine}, d.Entries[0].ID: {"Three times"}}
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !strings.Contains(out, "They chose what you did not build: Three times.") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	if r.BriefSettled[d.Entries[0].ID] || !r.BriefSettled[d.Entries[1].ID] {
		t.Fatalf("settled = %v", r.BriefSettled)
	}
	// Built again: the reversed entry comes back under a new id, saying so, and
	// its used answer sends nothing back a second time.
	if _, r, _ = s.call(true); r.Stage != StageCodeReview {
		t.Fatalf("stage %q", r.Stage)
	}
	e := r.Brief[0].Entries
	if e[0].ID == d.Entries[0].ID || e[0].Note != "Changed at your word." || !e[1].Settled {
		t.Fatalf("entries = %+v", e)
	}
	s.approve()
	if _, r, _ = s.call(true); r.Stage == StageBuild {
		t.Fatal("the used answer sent the work back again")
	}
}

// An unanswered high card holds the code review's approval; Fine as is lets it
// go on, and Change it sends the work back with the card.
func TestBrief_UnansweredHoldsApproval(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nfunc f() { //nolint\n}\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(r.Brief) != 1 || !r.Brief[0].high() {
		t.Fatalf("stage %q brief %+v", r.Stage, r.Brief)
	}
	if !slices.ContainsFunc(s.reviews.asked, func(q review.QuestionSet) bool { return q.ID == r.Brief[0].ID && q.FromLine == 3 }) {
		t.Fatalf("the card is not on its line: %+v", s.reviews.asked)
	}
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || !strings.Contains(out, "BRIEF  1 marked card still to answer") {
		t.Fatalf("unanswered: stage %q\n%s", r.Stage, out)
	}
	s.reviews.steps = map[string][]string{"judge": {briefFine}}
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageCheck && r.Stage != StageCommit {
		t.Fatalf("answered: stage %q", r.Stage)
	}
}

func TestBrief_ChangeItGoesBack(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nfunc f() { //nolint\n}\n")
	s.call(true)
	s.reviews.steps = map[string][]string{"judge": {briefChange}}
	s.approve()
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageBuild || !strings.Contains(out, "The reviewer asked for a change at login.go:3 (lint suppression") {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
}

// An answer that sent the work back is used up: the next review asks the card
// again, so the old answer can't send the work back a second time.
func TestBrief_ChangeItAsksAgain(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nfunc f() { //nolint\n}\n")
	_, r, _ = s.call(true)
	ids := []string{r.Brief[0].ID}
	for range 2 {
		s.reviews.steps = map[string][]string{"judge": {briefChange}}
		s.approve()
		if _, r, _ = s.call(true); r.Stage != StageBuild {
			t.Fatalf("Change it: stage %q", r.Stage)
		}
		if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(r.Brief) != 1 {
			t.Fatalf("the next review: stage %q brief %+v", r.Stage, r.Brief)
		}
		id := r.Brief[0].ID
		if slices.Contains(ids, id) {
			t.Fatalf("the card came back as %q, which holds the used answer (%v)", id, ids)
		}
		if family := ids[0][:strings.LastIndex(ids[0], "-")+1]; !strings.HasPrefix(id, family) {
			t.Errorf("card %q is not of the family %q, so the earlier card stays open", id, family)
		}
		ids = append(ids, id)
	}
	s.reviews.steps = map[string][]string{"judge": {briefFine}}
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageCheck && r.Stage != StageCommit {
		t.Fatalf("Fine as is: stage %q", r.Stage)
	}
}

// A Change it the agent already handled on the review, and marked done, is no
// open request: the approval goes on (#356).
func TestBrief_DoneCardDoesNotSendBack(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nfunc f() { //nolint\n}\n")
	_, r, _ = s.call(true)
	s.reviews.steps = map[string][]string{"judge": {briefChange}}
	s.reviews.handled = map[string]bool{r.Brief[0].ID: true}
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage != StageCheck && r.Stage != StageCommit {
		t.Fatalf("a handled Change it sent the work back: stage %q\n%s", r.Stage, out)
	}
	if len(r.BriefBack) != 0 {
		t.Errorf("the handled answer was counted as sent back: %v", r.BriefBack)
	}
}

// fmt.Errorf ends in "t.Errorf", and is no assertion.
func TestBrief_AssertionPattern(t *testing.T) {
	for line, want := range map[string]bool{
		`	t.Errorf("got %d", n)`:            true,
		`	if err != nil { t.Fatal(err) }`:   true,
		`	return fmt.Errorf("GET %s", url)`: false,
		`	result.Error = "no such file"`:    false,
		`	assert.Equal(t, 1, n)`:            true,
	} {
		if got := assertRE.MatchString(line); got != want {
			t.Errorf("%q: assertion = %v, want %v", line, got, want)
		}
	}
}

// A line that needs a card, added while the review was open, opens the review
// again with the new card; the approval does not count.
func TestBrief_ChangedDuringReview(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(r.Brief) != 0 {
		t.Fatalf("stage %q brief %+v", r.Stage, r.Brief)
	}
	work(t, r, "login.go", "package login\n\nfunc f() { //nolint\n}\n")
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || !strings.Contains(out, "BRIEF  The work changed during the review") || len(r.Brief) != 1 {
		t.Fatalf("stage %q brief %+v\n%s", r.Stage, r.Brief, out)
	}
}

// What the work's own .gitattributes or the repository's git settings say
// does not hide a line from the rules, and an added line that looks like a
// diff header is read as the line it is.
func TestBrief_RepositorySettingsHideNothing(t *testing.T) {
	repo := execruntest.GitRepo(t)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a_test.go", "package a\n\nfunc TestA(t *testing.T) {\n}\n")
	write("b_test.go", "package a\n")
	write("c d_test.go", "package a\n")
	write(`e "f"_test.go`, "package a\n")
	execruntest.Git(t, repo, "add", ".")
	execruntest.Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-qm", "base")
	base := execruntest.Git(t, repo, "rev-parse", "HEAD")

	write(".gitattributes", "*.go -diff\n")
	execruntest.Git(t, repo, "config", "diff.noprefix", "true")
	write("a_test.go", "package a\n\nfunc TestA(t *testing.T) {\n\tt.Skip(\"later\")\n}\n")
	// "++ b/notes.txt" as an added line reads "+++ b/notes.txt" in the diff.
	write("b_test.go", "package a\n++ b/notes.txt\nfunc TestB(t *testing.T) { t.Skip(\"later\") }\n")
	// A space in a name, and a space with a quote: git writes each its own way.
	write("c d_test.go", "package a\n\nfunc TestC(t *testing.T) { t.Skip(\"later\") }\n")
	write(`e "f"_test.go`, "package a\n\nfunc TestE(t *testing.T) { t.Skip(\"later\") }\n")
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo, Base: base}}
	tree, err := workTree(context.Background(), filepath.Join(t.TempDir(), "i"), r)
	if err != nil {
		t.Fatal(err)
	}
	cards, err := briefFindings(context.Background(), r, r.from(), tree)
	if err != nil {
		t.Fatal(err)
	}
	skips := map[string]bool{}
	attrs := false
	for _, c := range cards {
		if c.Rule == "skipped test" {
			skips[c.File] = true
		}
		attrs = attrs || (c.File == ".gitattributes" && c.high())
	}
	for _, name := range []string{"a_test.go", "b_test.go", "c d_test.go", `e "f"_test.go`} {
		if !skips[name] {
			t.Errorf("no skipped test found in %q; found in %v", name, skips)
		}
	}
	if !attrs {
		t.Error("a changed .gitattributes has no high card")
	}
}

// The digest's prompt is a summary of at most 50 words: each decision's first
// clause, the new ones first, and a count of what does not fit.
func TestBrief_DigestSummary(t *testing.T) {
	agent := func(text string, fresh bool) BriefCard {
		return BriefCard{Rule: "the agent's decision", Agent: true, Text: text, New: fresh}
	}
	got := digestSummary([]BriefCard{
		agent("One file for the login; not a package (an hour to redo). login.go:1", false),
		agent("The reason is a comment; not a page in the docs. why.go:3", true),
		{Rule: "new dependency", File: "go.mod", Line: 5, Text: "This line adds a dependency."},
		{Rule: "the agent's decision", Agent: true, Text: "Retry once.", Chosen: "Retry once"},
	})
	if want := "New: The reason is a comment. Earlier: One file for the login. New dependency in go.mod. Plus 1 you chose with the plan. Fine as is?"; got != want {
		t.Errorf("summary = %q\n   want   %q", got, want)
	}
	var many []BriefCard
	for i := 0; i < 30; i++ {
		many = append(many, agent(fmt.Sprintf("Decision %d keeps the old name for the login handler in this package; not a new one.", i), false))
	}
	got = digestSummary(many)
	if n := len(strings.Fields(got)); n > digestWords || len(got) > maxPrompt || !strings.Contains(got, " more in the list. Fine as is?") || !strings.HasPrefix(got, "Decision 0 keeps") {
		t.Errorf("summary of 30 (%d words) = %q", n, got)
	}
	if got := digestSummary([]BriefCard{agent(strings.Repeat("word ", 40), false)}); !strings.Contains(got, "…") || len(strings.Fields(got)) > digestWords {
		t.Errorf("a long decision = %q", got)
	}
}

// A path git quotes is matched as the path it is.
func TestBrief_QuotedPath(t *testing.T) {
	if got := diffPath(`"b/.github/wf \"x\".yml"`, "b/"); got != `.github/wf "x".yml` {
		t.Errorf("diffPath = %q", got)
	}
	if !ciFileRE.MatchString(diffPath(`"b/.github/wf \"x\".yml"`, "b/")) {
		t.Error("a quoted CI path was not matched")
	}
}

// A high decision that names no file still gets a card, on a changed file,
// and holds the approval. One added while the review is open reopens it.
func TestBrief_PlacelessHighIsShown(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	s.write(decisionsFile, "- [high] Dropped the old sign-in page; not kept it.\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(r.Brief) != 1 || r.Brief[0].File == "" {
		t.Fatalf("stage %q brief %+v", r.Stage, r.Brief)
	}
	if !slices.ContainsFunc(s.reviews.asked, func(q review.QuestionSet) bool { return q.ID == r.Brief[0].ID }) {
		t.Fatalf("the card was not asked: %+v", s.reviews.asked)
	}
	s.approve()
	if out, r, _ := s.call(true); r.Stage != StageCodeReview || !strings.Contains(out, "still to answer") {
		t.Fatalf("an unanswered card with no place let the approval pass: stage %q\n%s", r.Stage, out)
	}
	// Answered; then the agent adds a decision with no place during the review.
	s.reviews.cards = map[string][]string{r.Brief[0].ID: {briefFine}}
	s.write(decisionsFile, "- [high] Dropped the old sign-in page; not kept it.\n- [low] Renamed a helper.\n")
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage == StageCodeReview || len(flat(r.Brief)) != 3 || !strings.Contains(out, "BRIEF  1 decision added during the review is listed at the next review.") {
		t.Fatalf("the new low decision was not listed, or reopened the review: stage %q brief %+v\n%s", r.Stage, r.Brief, out)
	}
}

// What the agent did not build is an option's label. One that reads as "Fine
// as is" would be taken for it, so the card offers Change it instead.
func TestBrief_AltCannotPoseAsFine(t *testing.T) {
	c := briefDecisions(&Run{}, "- [high] Kept the page; not fine as is.\n")[0]
	if c.Alt != "" {
		t.Fatalf("alt = %q", c.Alt)
	}
	if q := c.question(); q.Steps[0].Options[1].Label != briefChange {
		t.Errorf("options = %+v", q.Steps[0].Options)
	}
}

// The same line in another function is another card: an answer to a skipped
// test does not cover a different test skipped with the same words.
func TestBrief_SameLineElsewhereAsksAgain(t *testing.T) {
	a := BriefCard{Rule: "skipped test", File: "a_test.go", Key: `t.Skip("flaky")`, In: "func TestA(t *testing.T) {"}
	b := a
	b.In = "func TestB(t *testing.T) {"
	moved := a
	moved.Line = 40
	if a.id() == b.id() || a.id() != moved.id() {
		t.Errorf("ids: a %s, in another function %s, moved %s", a.id(), b.id(), moved.id())
	}
}

// Work that leaves the plan's files is asked about once, as a high card: more
// than a fifth of the changed lines in files the plan does not name.
func TestBuild_LeavesPlanFilesAsksOnce(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	// What the approved plan named; the run keeps it, not the plan's file.
	r.PlanPaths = planPaths("Change `login.go` and the files under `auth/`. See e.g. v1.2.\n")
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar a = 1\n")
	work(t, r, "login_test.go", "package login\n")
	work(t, r, "auth/token.go", "package auth\n")
	scope := func(r *Run) *BriefCard {
		for i, c := range r.Brief {
			if c.Rule == scopeRule {
				return &r.Brief[i]
			}
		}
		return nil
	}
	// done.txt alone is one line of seven: a small fix elsewhere is no card.
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || scope(r) != nil {
		t.Fatalf("stage %q brief %+v", r.Stage, r.Brief)
	}
	// New files with most of the lines, which the plan does not name: listed,
	// for a plan seldom names each new file.
	r.Handed = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	work(t, r, "billing/rates.go", "package billing\n"+strings.Repeat("\nvar b = 1", 11)+"\n")
	work(t, r, "e2e/shot.png", "\x00\x01\x02")
	_, r, _ = s.call(true)
	if scope(r) != nil {
		t.Fatalf("new files alone stop the run: %+v", r.Brief)
	}
	listed := slices.IndexFunc(flat(r.Brief), func(c BriefCard) bool { return c.Rule == scopeRule })
	if listed < 0 || !strings.Contains(flat(r.Brief)[listed].Text, "billing/rates.go (13)") {
		t.Fatalf("the new files are not listed: %+v", r.Brief)
	}
	first := flat(r.Brief)[listed]
	r.settle(first) // let stand: that is no answer to a later file, or to the card below
	work(t, r, "billing/admin.go", "package billing\n"+strings.Repeat("\nvar c = 1", 11)+"\n")
	r.Handed = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); slices.ContainsFunc(flat(r.Brief), func(c BriefCard) bool { return c.ID == first.ID || c.Rule == scopeRule && c.Settled }) {
		t.Fatalf("a yes to one new file covers another: %+v", r.Brief)
	}
	for _, name := range []string{"billing/rates.go", "billing/admin.go", "e2e/shot.png"} {
		if err := os.Remove(filepath.Join(r.Worktree, name)); err != nil {
			t.Fatal(err)
		}
	}
	// A file that was there, which the plan does not name, with most of the lines.
	r.Handed = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	work(t, r, "a.txt", "one\n"+strings.Repeat("more\n", 13))
	_, r, _ = s.call(true)
	c := scope(r)
	if c == nil || !c.high() || c.File == "" || !strings.Contains(c.Text, "14 of the 19 changed lines") || !strings.Contains(c.Text, "a.txt (13)") {
		t.Fatalf("scope card = %+v\nbrief %+v", c, r.Brief)
	}
	q := c.question()
	if got := q.Steps[0].Options[1].Label; got != "Split the rest into a follow-up" {
		t.Errorf("the other option = %q", got)
	}
	// Answered once; more work outside the plan does not ask again.
	id := c.ID
	s.reviews.cards = map[string][]string{id: {briefFine}}
	work(t, r, "billing/tax.go", "package billing\n")
	r.Handed = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	_, r, _ = s.call(true)
	if c = scope(r); c == nil || c.ID != id {
		t.Fatalf("the card changed its id, so it is asked again: %+v", c)
	}
	// The work changes during the review, and the reviewer approves what the page shows: the answer is
	// there, so nothing is left to judge on a card that the page no longer shows.
	for _, c := range r.Brief {
		s.reviews.cards[c.ID] = []string{briefFine}
	}
	work(t, r, "billing/tax.go", "package billing\n\nvar rate = 1\n")
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage == StageCodeReview || strings.Contains(out, "new lines for you to judge") || !r.BriefSettled[id] {
		t.Fatalf("the answered card opens the review again: stage %q, settled %v\n%s", r.Stage, r.BriefSettled, out)
	}
}

// An answer that v0.56.0 kept with the work's content still counts.
func TestBrief_ScopeAnswerOfAnOlderRun(t *testing.T) {
	r := &Run{BriefSettled: map[string]bool{"exec-page-brief-1-c@tree": true}}
	if !r.answeredBefore("exec-page-brief-1-c") || r.answeredBefore("exec-page-brief-1") || r.answeredBefore("exec-page-brief-1-c2") {
		t.Error("an older answer is not read by its card's id")
	}
}

// Split: the work goes back with the files to take out.
func TestBuild_LeavesPlanFilesSplit(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	r.PlanPaths = planPaths("Change `login.go`.\n")
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n")
	work(t, r, "a.txt", "one\n"+strings.Repeat("more\n", 13))
	_, r, _ = s.call(true)
	i := slices.IndexFunc(r.Brief, func(c BriefCard) bool { return c.Rule == scopeRule })
	if i < 0 {
		t.Fatalf("no card: %+v", r.Brief)
	}
	id := r.Brief[i].ID
	s.reviews.cards = map[string][]string{id: {"Split the rest into a follow-up"}}
	s.approve()
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !strings.Contains(out, "wants the rest split off") || !strings.Contains(out, followUpFile) {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
}

// An answered card takes none of a review's places: the next round's cards
// each stand alone, up to the same number.
func TestBrief_AnsweredCardsTakeNoPlace(t *testing.T) {
	r := &Run{ID: "r-1", Ask: AskAll, BriefSettled: map[string]bool{}}
	var decided []BriefCard
	for i := range 4 {
		decided = append(decided, BriefCard{Agent: true, Level: review.LevelLow, File: "a.go", Line: i + 1, Key: fmt.Sprint("a", i), Text: fmt.Sprint("Decision ", i)})
	}
	for _, c := range r.briefCards(nil, decided, "a.go") {
		r.BriefSettled[c.settled()] = true
	}
	for i := range 4 {
		decided = append(decided, BriefCard{Agent: true, Level: review.LevelLow, File: "b.go", Line: i + 1, Key: fmt.Sprint("b", i), Text: fmt.Sprint("Later decision ", i)})
	}
	cards := r.briefCards(nil, decided, "a.go")
	if len(cards) != 8 {
		t.Fatalf("%d cards, want 8 of their own: %+v", len(cards), cards)
	}
	for _, c := range cards {
		if c.Rule == "more" || c.Rule == digestRule {
			t.Errorf("a card that lists others: %+v", c)
		}
	}
}

// toLateReview opens a code review with one answered high card on the same
// tree, then the agent adds the line late to the decisions file while the
// review is open. The reviewer approves.
func toLateReview(t *testing.T, ask, late string) (*session, *Run) {
	t.Helper()
	s, r := toBuild(t, buildGoal)
	s.page = true
	if ask != "" {
		r.Ask = ask
		if err := s.store.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	work(t, r, "done.txt", "ok\n")
	work(t, r, "login.go", "package login\n\nvar retries = 1\n")
	s.write(decisionsFile, "- [high user] One retry; not two. login.go:3\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(r.Brief) != 1 {
		t.Fatalf("stage %q brief %+v", r.Stage, r.Brief)
	}
	s.reviews.cards = map[string][]string{r.Brief[0].ID: {briefFine}}
	s.write(decisionsFile, "- [high user] One retry; not two. login.go:3\n"+late+"\n")
	s.approve()
	return s, r
}

// A decision added during the review, on code the reviewer approved, keeps
// their approval: it is asked alone on the run's page, and one answer moves
// the run on. No review opens again.
func TestBrief_LateDecisionKeepsTheApproval(t *testing.T) {
	s, approved := toLateReview(t, "", "- [high user] The retry shows a toast; not a banner. login.go:1")
	opens := s.reviews.opens
	// While the question waits, the run on disk keeps the approved review: a
	// resume reads the approval from it again.
	var kept string
	answered, q := answerOnPageWith(t, s, func(string) StepPick {
		if r, err := s.store.Load(s.id); err == nil && kept == "" {
			kept = r.ReviewStore
		}
		return StepPick{Picked: []string{briefFine}}
	})
	out, r, err := s.call(true)
	if aerr := <-answered; aerr != nil {
		t.Fatalf("%v\n%s", aerr, out)
	}
	if r.Stage == StageCodeReview || r.Stage == StageBuild || s.reviews.opens != opens {
		t.Fatalf("stage %q err %v, %d review(s) opened again\n%s", r.Stage, err, s.reviews.opens-opens, out)
	}
	if !strings.Contains(out, "ASK    on the run's page") || strings.Contains(out, "The work changed during the review") {
		t.Errorf("the late decision was not asked on the page:\n%s", out)
	}
	if r.briefHolds() || len(r.Brief) != 2 {
		t.Errorf("the answered late card still holds the run: %+v", r.Brief)
	}
	if len(q.Steps) != 1 || !strings.Contains(q.Steps[0].Prompt, "Added after you opened the review, at login.go:1") {
		t.Errorf("the page question = %+v", q)
	}
	if kept != approved.ReviewStore || slices.Contains(s.stopped, approved.ReviewStore) || r.ReviewStore != approved.ReviewStore {
		t.Errorf("the approved review %q was not kept while the question waited: on disk %q, stopped %v", approved.ReviewStore, kept, s.stopped)
	}
}

// A late low line stops nothing. A run reviewed before the merge counts it
// for that review; a run reviewed before each push lists it at the last review.
func TestBrief_LateLowLineIsListed(t *testing.T) {
	for _, at := range []string{ReviewBeforeMerge, ReviewBeforePush} {
		t.Run(at, func(t *testing.T) {
			s, r := toLateReview(t, "", "- [low] Named the counter retries. login.go:3")
			r.ReviewAt = at
			if err := s.store.Save(r); err != nil {
				t.Fatal(err)
			}
			s.approve()
			opens := s.reviews.opens
			out, r, _ := s.call(true)
			if r.Stage == StageCodeReview || s.reviews.opens != opens || strings.Contains(out, "ASK ") {
				t.Fatalf("a late low line stopped the run: stage %q\n%s", r.Stage, out)
			}
			if !strings.Contains(out, "BRIEF  1 decision added during the review is listed at the next review.") {
				t.Errorf("not said:\n%s", out)
			}
			switch at {
			case ReviewBeforeMerge:
				if r.unsettled() != 1 || !strings.Contains(r.unsettledNote(), "1 decision made without you is listed") {
					t.Errorf("the review before the merge does not count it: %d %q", r.unsettled(), r.unsettledNote())
				}
			case ReviewBeforePush:
				if got := lastBanner(r, "x"); !strings.Contains(got, "Named the counter retries.") {
					t.Errorf("the last review does not list it:\n%s", got)
				}
			}
		})
	}
}

// A run that asks medium decisions asks a late medium line on the page, and
// what the reviewer types there sends the work back with their words.
func TestBrief_LateMediumStopsAtMedium(t *testing.T) {
	s, _ := toLateReview(t, AskMedium, "- [medium] A map for the counts; not a slice. login.go:1")
	answered, _ := answerOnPageWith(t, s, func(string) StepPick { return StepPick{Typed: "use a slice"} })
	out, r, _ := s.call(true)
	if aerr := <-answered; aerr != nil {
		t.Fatalf("%v\n%s", aerr, out)
	}
	if r.Stage != StageBuild || !strings.Contains(out, "They said: use a slice") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
}

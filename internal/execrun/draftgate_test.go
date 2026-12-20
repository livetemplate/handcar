package execrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/review"
)

// fakeReader answers the questions it is asked, in turn; the last answer
// repeats. An answer is the lines after the one that names the text.
type fakeReader struct {
	answers []string
	err     error
	asked   []string
	stale   bool // name another text
}

func (f *fakeReader) Read(_ context.Context, task string) (string, error) {
	f.asked = append(f.asked, task)
	if f.err != nil {
		return "", f.err
	}
	a := f.answers[0]
	if len(f.answers) > 1 {
		f.answers = f.answers[1:]
	}
	if f.stale {
		return "TEXT 000000000000\n" + a, nil
	}
	return textLine(task) + "\n" + a, nil
}

// textLine is the line of a reader's task that names the text.
func textLine(task string) string {
	for _, l := range strings.Split(task, "\n") {
		if strings.HasPrefix(l, "TEXT ") {
			return l
		}
	}
	return ""
}

const (
	gatePlan = "# The login tries again\n\n## What will happen\n\nA failed login is tried once more.\n\n" + plain.AgentHeading + "\n\n## Progress\n\n- [ ] Try once more\n\nThe `retryOnce` helper leverages the robust token store.\n"
	gateGoal = "## Done when\n\n- A failed login is tried once more, then the user signs in again.\n\n## Must stay true\n\n- A right password signs in at once.\n\n## Stop and ask when\n\n- The token store cannot be read.\n"
)

// gated is a plan-first run whose drafts are read, with its plan written.
func gated(t *testing.T, reader Reader) *session {
	t.Helper()
	s := newSession(t, "retry the login once", Options{})
	s.planFirst()
	s.reader = reader
	if out, _, err := s.call(false); !errors.Is(err, ErrHandedOff) || !strings.Contains(out, "DO     plan-draft") {
		t.Fatalf("the run does not start with its plan: %v\n%s", err, out)
	}
	return s
}

// planFirst makes the run one that writes its plan before its goal.
func (s *session) planFirst() {
	s.t.Helper()
	r, err := s.store.Load(s.id)
	if err != nil {
		s.t.Fatal(err)
	}
	r.PlanFirst = true
	if err := s.store.Save(r); err != nil {
		s.t.Fatal(err)
	}
}

// repo is the checkout the run was started on.
func (s *session) repo() string {
	s.t.Helper()
	r, err := s.store.Load(s.id)
	if err != nil {
		s.t.Fatal(err)
	}
	return r.Repo
}

func (s *session) hasPage() bool {
	_, err := os.Stat(filepath.Join(s.store.Dir(s.id), approvalFile))
	return err == nil
}

func TestDraft_HeldUntilClear(t *testing.T) {
	reader := &fakeReader{answers: []string{
		"BIG plan: \"tried once more\" the goal says the user signs in again, the plan does not\nsmall goal: \"token store\" not explained\nNOT CLEAR",
		"CLEAR",
	}}
	s := gated(t, reader)

	// The counts come first, on the reviewer's part only.
	s.write(planFile, strings.Replace(gatePlan, "A failed login", "In order to help, a failed login", 1))
	out, r, _ := s.call(true)
	if r.Stage != StagePlanDraft || !strings.Contains(out, "'In order to' is a stock phrase") || strings.Contains(out, "'leverages'") {
		t.Fatalf("a plan that fails the counts: stage %q\n%s", r.Stage, out)
	}
	s.write(planFile, gatePlan)
	if out, r, _ = s.call(true); r.Stage != StageGoalDraft {
		t.Fatalf("a plan that passes the counts: stage %q\n%s", r.Stage, out)
	}
	if len(reader.asked) != 0 {
		t.Error("the reader read a plan without its goal")
	}

	// The reader finds something in the plan: it goes back, and nothing is shown.
	s.write(goalFile, gateGoal)
	out, r, _ = s.call(true)
	if r.Stage != StagePlanDraft || s.hasPage() {
		t.Fatalf("NOT CLEAR: stage %q page %v\n%s", r.Stage, s.hasPage(), out)
	}
	if !strings.Contains(out, "the goal says the user signs in again") || strings.Contains(out, "a small problem") {
		t.Errorf("the agent is not told what the reader found:\n%s", out)
	}
	if !strings.Contains(reader.asked[0], "The token store cannot be read.") || strings.Contains(reader.asked[0], "retryOnce") {
		t.Errorf("the reader must get the goal and the reviewer's part of the plan, and no more:\n%s", reader.asked[0])
	}

	// Fixed, the goal is looked at again, read again, and then shown.
	s.write(planFile, strings.Replace(gatePlan, "once more.", "once more. Then the user signs in again.", 1))
	if out, r, _ = s.call(true); r.Stage != StageGoalDraft || !strings.Contains(out, "still agrees with the plan") || !strings.Contains(out, "a small problem") {
		t.Fatalf("after the fix: stage %q\n%s", r.Stage, out)
	}
	if out, r, _ = s.call(true); r.Stage != StageGoalReview || !s.hasPage() {
		t.Fatalf("CLEAR: stage %q\n%s", r.Stage, out)
	}
	if page := s.read(approvalFile); strings.Contains(page, "still find") || strings.Contains(page, "No new reader") {
		t.Errorf("a clean page says something is open:\n%s", page)
	}
}

func TestDraft_ShownAfterThreeTries(t *testing.T) {
	reader := &fakeReader{answers: []string{"BIG goal: \"signs in again\" the user may not expect this\nNOT CLEAR"}}
	s := gated(t, reader)
	s.write(planFile, gatePlan)
	s.call(true)
	s.write(goalFile, gateGoal)
	for try := 1; try < plain.MaxTries; try++ {
		if out, r, _ := s.call(true); r.Stage != StageGoalDraft || s.hasPage() {
			t.Fatalf("try %d: stage %q\n%s", try, r.Stage, out)
		}
	}
	out, r, _ := s.call(true)
	if r.Stage != StageGoalReview || len(reader.asked) != plain.MaxTries {
		t.Fatalf("after %d tries: stage %q, read %d times\n%s", plain.MaxTries, r.Stage, len(reader.asked), out)
	}
	banner, _, _ := strings.Cut(s.read(approvalFile), bannerEnd)
	if !strings.Contains(banner, "the user may not expect this") {
		t.Errorf("the top of the page does not say what is open:\n%s", banner)
	}
	// The banner says it too at the approval, so the approval counts.
	if !keptBanner(s.read(approvalFile), approvalBanner(r, "")) {
		t.Error("the page's banner is not the one the approval expects")
	}
}

func TestDraft_SaysNoReader(t *testing.T) {
	s := gated(t, &fakeReader{err: errors.New("Claude Code was not found")})
	s.write(planFile, gatePlan)
	s.call(true)
	s.write(goalFile, gateGoal)

	// handcar cannot start one: the calling agent is asked to.
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || r.Stage != StageGoalDraft || !strings.Contains(out, "DO     start a new reader") || s.hasPage() {
		t.Fatalf("no Claude Code: stage %q err %v\n%s", r.Stage, err, out)
	}
	if !strings.Contains(s.read(readerTaskFile), "The token store cannot be read.") {
		t.Error("the reader's task lacks the goal")
	}
	// Resumed before the answer, the same task is handed out, not the draft.
	if out, _, _ = s.call(false); !strings.Contains(out, "DO     start a new reader") || strings.Contains(out, "DO     goal-draft") {
		t.Fatalf("resumed:\n%s", out)
	}
	s.write(readerAnswerFile, "NO READER: this client has no sub-agents")
	if out, r, _ = s.call(true); r.Stage != StageGoalReview {
		t.Fatalf("no reader at all: stage %q\n%s", r.Stage, out)
	}
	banner, _, _ := strings.Cut(s.read(approvalFile), bannerEnd)
	if !strings.Contains(banner, "No new reader checked this page before you: `this client has no sub-agents`.") {
		t.Errorf("the page does not say that no reader checked it:\n%s", banner)
	}
}

func TestReader_AnswerIsForThisText(t *testing.T) {
	s := gated(t, &fakeReader{err: errors.New("not found")})
	s.write(planFile, gatePlan)
	s.call(true)
	s.write(goalFile, gateGoal)
	s.call(true)
	forOld := textLine(s.read(readerTaskFile)) + "\nCLEAR"

	// The goal changes after the question was asked: the answer is refused.
	s.write(goalFile, strings.Replace(gateGoal, "once more", "three times", 1))
	s.write(readerAnswerFile, forOld)
	out, r, _ := s.call(true)
	if r.Stage != StageGoalDraft || s.hasPage() || !strings.Contains(out, "for another version of the text") {
		t.Fatalf("an answer for the older text was taken: stage %q\n%s", r.Stage, out)
	}
	s.write(readerAnswerFile, textLine(s.read(readerTaskFile))+"\nCLEAR")
	if out, r, _ = s.call(true); r.Stage != StageGoalReview {
		t.Fatalf("an answer for this text: stage %q\n%s", r.Stage, out)
	}

	// The same from a reader handcar starts: it never counts as clear.
	s = gated(t, &fakeReader{answers: []string{"CLEAR"}, stale: true})
	s.write(planFile, gatePlan)
	s.call(true)
	s.write(goalFile, gateGoal)
	if _, r, _ = s.call(true); r.Stage != StageGoalDraft || !r.Reading {
		t.Fatalf("a stale answer from handcar's reader: stage %q reading %v", r.Stage, r.Reading)
	}
}

func TestDraft_YourRuleWins(t *testing.T) {
	long := strings.Replace(gatePlan, "A failed login is tried once more.", "A failed login is tried once more "+strings.Repeat("and then again ", 8)+"until it works.", 1)
	stage := func(lib string) (string, Stage) {
		s := gated(t, &fakeReader{answers: []string{"CLEAR"}})
		s.lib = lib
		s.write(planFile, long)
		out, r, _ := s.call(true)
		return out, r.Stage
	}
	if out, at := stage(t.TempDir()); at != StagePlanDraft || !strings.Contains(out, "more than 25 words") {
		t.Fatalf("with no rule of the reviewer's: stage %q\n%s", at, out)
	}

	lib := t.TempDir()
	mine := library.Learning{ID: library.NewID(), Text: "Long sentences are fine in a plan.", Scope: library.PlanText.Scope, Status: library.StatusAccepted, Changes: []string{"short-sentences"}}
	if err := library.Append(filepath.Join(lib, library.LearningsFile), mine); err != nil {
		t.Fatal(err)
	}
	if out, at := stage(lib); at != StageGoalDraft {
		t.Fatalf("the reviewer's rule does not win in the checks: stage %q\n%s", at, out)
	}
	d := Deps{Library: lib}
	if w := d.writingFill(planFile)["Writing"]; !strings.Contains(w, mine.Text) || strings.Contains(w, "A sentence has at most") {
		t.Errorf("the reviewer's rule does not win in the draft's guide:\n%s", w)
	}
	if w := d.writingFill(goalFile)["Writing"]; strings.Contains(w, mine.Text) {
		t.Error("a rule about plans reached the goal")
	}
}

// A goal changed while a reader is out is a new draft: the agent is asked for
// it, and the run does not spin or use up its tries on its own.
func TestReader_GoalChangedWhileOut(t *testing.T) {
	s := gated(t, &fakeReader{err: errors.New("not found")})
	s.write(planFile, gatePlan)
	s.call(true)
	s.write(goalFile, gateGoal)
	s.call(true)
	s.write(goalFile, "## Done when\n\n- In order to help, it works.\n")
	out, r, err := s.call(true)
	if !errors.Is(err, ErrHandedOff) || !strings.Contains(out, "DO     goal-draft") || r.Reading || r.DraftTries[goalFile] != 1 {
		t.Fatalf("err %v reading %v tries %v\n%s", err, r.Reading, r.DraftTries, out)
	}
}

// One answer about both drafts reaches each of them.
func TestReader_FindsSomethingInBoth(t *testing.T) {
	s := gated(t, &fakeReader{answers: []string{"BIG plan: \"a\" plan problem\nBIG goal: \"b\" goal problem\nNOT CLEAR", "CLEAR"}})
	s.write(planFile, gatePlan)
	s.call(true)
	s.write(goalFile, gateGoal)
	out, r, _ := s.call(true)
	_, task, _ := strings.Cut(out, "DO ")
	if r.Stage != StagePlanDraft || !strings.Contains(task, "plan problem") || strings.Contains(task, "goal problem") {
		t.Fatalf("the plan's task: stage %q\n%s", r.Stage, out)
	}
	if out, r, _ = s.call(true); r.Stage != StageGoalDraft || !strings.Contains(out, "goal problem") {
		t.Fatalf("the goal's task: stage %q\n%s", r.Stage, out)
	}
	// Approved, nothing of it is left for a later page.
	s.call(true)
	s.approvePage(approvalFile)
	if _, r, _ = s.call(true); r.Stage != StageBuild || r.stillFound() != "" || len(r.DraftTries) != 0 {
		t.Fatalf("after approval: stage %q, %q, tries %v", r.Stage, r.stillFound(), r.DraftTries)
	}
}

// A run that had its draft out when handcar learned to read the past first:
// the draft is accepted, not taken for the learning's hand-off.
func TestFirstDraft_WaitsForADraftThatIsOut(t *testing.T) {
	s := newSession(t, "retry the login once", Options{})
	s.lib = t.TempDir()
	s.call(false) // the goal draft is handed out by a version that does not learn first
	r, err := s.store.Load(s.id)
	if err != nil {
		t.Fatal(err)
	}
	r.Primed = false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.past = func() []string { return []string{t.TempDir()} }
	s.write(planFile, gatePlan)
	out, r, _ := s.call(true)
	if r.Stage != StageGoalDraft || len(r.ToLearn) != 1 || !strings.Contains(out, "DO     learn") {
		t.Fatalf("stage %q, to learn %v\n%s", r.Stage, r.ToLearn, out)
	}
}

// The first draft waits until the past reviews are read, or the reading fails.
func TestFirstDraft_LearnsFirst(t *testing.T) {
	past := func(t *testing.T) (*session, string) {
		s := newSession(t, "retry the login once", Options{})
		s.lib = t.TempDir()
		store := t.TempDir()
		s.past = func() []string { return []string{store} }
		out, r, err := s.call(false)
		if !errors.Is(err, ErrHandedOff) || !strings.Contains(out, "DO     learn from your past reviews") || strings.Contains(out, "DO     goal-draft") || !strings.Contains(out, store) {
			t.Fatalf("the first task: %v\n%s", err, out)
		}
		return s, r.ToLearn[0].Job
	}
	s, job := past(t)
	if err := library.FinishJob(s.lib, job); err != nil {
		t.Fatal(err)
	}
	if out, r, _ := s.call(true); !strings.Contains(out, "DO     goal-draft") || len(r.ToLearn) != 0 || s.synced != 1 {
		t.Fatalf("after learning: to learn %+v, synced %d\n%s", r.ToLearn, s.synced, out)
	}

	// Never finished: handed out once more, then the draft goes on without it.
	s, _ = past(t)
	if out, _, _ := s.call(true); !strings.Contains(out, "DO     learn from your past reviews") {
		t.Fatalf("second try:\n%s", out)
	}
	if out, _, _ := s.call(true); !strings.Contains(out, "DO     goal-draft") {
		t.Fatalf("after two tries:\n%s", out)
	}

	// A machine that has read them does not read them again.
	next := newSession(t, "another task", Options{})
	next.lib, next.past = s.lib, func() []string { t.Error("the past reviews were looked for again"); return nil }
	if out, _, _ := next.call(false); !strings.Contains(out, "DO     goal-draft") {
		t.Fatalf("a later run:\n%s", out)
	}
}

// The reader can change no file: it has no tools and starts in an empty folder.
func TestReader_ReadOnly(t *testing.T) {
	bin, calls := fakeClaude(t, `cat > "$(dirname "$0")/input"; ls -A | wc -l > "$(dirname "$0")/files"; printf '%s\n' '{"result":"CLEAR","is_error":false,"subtype":"success"}'`)
	got, err := ClaudeReader{Bin: bin}.Read(context.Background(), "the question")
	if err != nil || got != "CLEAR" {
		t.Fatalf("Read = %q, %v", got, err)
	}
	at := func(name string) string {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(bin), name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if at("input") != "the question" || at("files") != "0" {
		t.Errorf("input %q, files in its folder %s", at("input"), at("files"))
	}
	log, _ := os.ReadFile(calls)
	lines := strings.Split(string(log), "\n")
	i := slices.Index(lines, "--tools")
	if i < 0 || lines[i+1] != "" || !slices.Contains(lines, "--strict-mcp-config") {
		t.Errorf("the reader was started with tools:\n%s", log)
	}
	for _, bad := range []string{"--allowedTools", "--add-dir", "auto", "bypassPermissions"} {
		if slices.Contains(lines, bad) {
			t.Errorf("the reader was started with %s", bad)
		}
	}
	if _, err := os.Stat(lines[0]); !os.IsNotExist(err) {
		t.Errorf("its folder %s is left behind", lines[0])
	}
	if _, err := (ClaudeReader{Bin: filepath.Join(t.TempDir(), "none")}).Read(context.Background(), "q"); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Errorf("no Claude Code: %v", err)
	}
}

// myComments is a host that can list what the reviewer wrote.
type myComments struct{ asked int }

func (f *myComments) MyComments(context.Context, string, int) ([]PRItem, error) {
	f.asked++
	return []PRItem{{Key: "l1@t", Author: "me", Body: "Say what changes before you say why.", Path: "a.txt", Line: 1}}, nil
}

// handcar reads pull request comments only after the reviewer said yes, and asks
// once.
func TestScan_PullRequestsNeedYes(t *testing.T) {
	for _, c := range []struct {
		pick  []string
		asked int
		keeps string
	}{{[]string{readYes}, 1, "yes"}, {[]string{readNo}, 0, "no"}, {nil, 0, ""}} {
		s := newSession(t, "fix the login", Options{})
		host := &myComments{}
		s.history, s.lib = host, t.TempDir()
		s.planFirst()
		git(t.Context(), s.repo(), "remote", "add", "origin", "https://github.com/o/app")
		s.call(false)
		s.write(planFile, samplePlan)
		s.call(true)
		s.write(goalFile, buildGoal)
		s.call(true)
		if host.asked != 0 {
			t.Fatal("comments were read before the question was answered")
		}
		shown := slices.ContainsFunc(s.reviews.asked, func(q review.QuestionSet) bool { return q.ID == readQuestion })
		if !shown {
			t.Fatalf("the page does not ask: %+v", s.reviews.asked)
		}
		s.reviews.steps = map[string][]string{"read": c.pick}
		s.approvePage(approvalFile)
		out, r, err := s.call(true)
		if r.Stage != StageBuild || host.asked != c.asked {
			t.Fatalf("%v: stage %q, read %d times, %v\n%s", c.pick, r.Stage, host.asked, err, out)
		}
		if got := loadLibJSON[pullRequests](s.lib, pullRequestsFile).Answer; got != c.keeps {
			t.Errorf("%v: kept %q", c.pick, got)
		}
		learns := slices.ContainsFunc(r.ToLearn, func(l ToLearn) bool { return l.What == learnPullRequests })
		if learns != (c.asked == 1) {
			t.Errorf("%v: to learn %+v\n%s", c.pick, r.ToLearn, out)
		}
		if !learns {
			continue
		}
		j, ok := library.JobByID(s.lib, r.ToLearn[len(r.ToLearn)-1].Job)
		if !ok || len(j.Stores) != 1 || library.ReviewerSignals(j.Stores[0]) != 1 {
			t.Errorf("the job does not hold the comment as the reviewer's: %+v", j)
		}
		if q := (Deps{Library: s.lib, Forge: s.forge}).readQuestionFor(t.Context(), r, ""); q != nil {
			t.Error("asked again after a yes")
		}
	}
}

// A comment on an issue, or by someone else, is not read as the reviewer's.
func TestScan_OnlyTheReviewersOwn(t *testing.T) {
	page := `[{"id":1,"body":"mine","html_url":"https://github.com/o/a/pull/3#r1","path":"a.md","line":4,"updated_at":"t","user":{"login":"Me","type":"User"}},
	{"id":2,"body":"theirs","html_url":"https://github.com/o/a/pull/3#r2","updated_at":"t","user":{"login":"you","type":"User"}},
	{"id":4,"body":"an answer","html_url":"https://github.com/o/a/pull/3#r4","in_reply_to_id":2,"updated_at":"t","user":{"login":"me","type":"User"}},
	{"id":3,"body":"on an issue","html_url":"https://github.com/o/a/issues/9#c3","updated_at":"t","user":{"login":"me","type":"User"}}]`
	got, n, err := myItems("l", []byte(page), "me")
	if err != nil || n != 4 || len(got) != 1 || got[0].Body != "mine" || got[0].Path != "a.md" {
		t.Fatalf("myItems = %+v, %d, %v", got, n, err)
	}
}

// Two rules that disagree are asked about on the plan's page, and the answer
// settles them.
func TestDraft_RulesThatDisagreeAreAsked(t *testing.T) {
	lib := t.TempDir()
	older := library.Learning{ID: library.NewID(), Text: "Use a table for choices.", Status: library.StatusAccepted}
	newer := library.Learning{ID: library.NewID(), Text: "Never use a table.", Status: library.StatusAccepted}
	for _, l := range []library.Learning{older, newer} {
		if err := library.Append(filepath.Join(lib, library.LearningsFile), l); err != nil {
			t.Fatal(err)
		}
	}
	if err := library.SaveCopied(lib, library.Copied{From: "/old", IDs: []string{older.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := library.Compare(lib, nil, [][2]string{{older.ID, newer.ID}}); err != nil {
		t.Fatal(err)
	}
	reviews := &fakeReviews{steps: map[string][]string{}}
	synced := 0
	d := Deps{Library: lib, Reviews: reviews, Sync: func() error { synced++; return nil }}
	qs := d.clashQuestions()
	if len(qs) != 1 || len(qs[0].Steps) != 1 || qs[0].Steps[0].Options[1].Detail != older.Text {
		t.Fatalf("questions = %+v", qs)
	}
	if err := d.keepClashes("", qs); err != nil || len(library.OpenClashes(lib)) != 1 || synced != 0 {
		t.Fatalf("no answer settled it: %v", err)
	}
	reviews.steps[qs[0].Steps[0].ID] = []string{clashOld}
	if err := d.keepClashes("", qs); err != nil || len(library.OpenClashes(lib)) != 0 || synced != 1 {
		t.Fatalf("the answer did not settle it: %v", err)
	}
	using := library.Accepted(library.LoadLearnings(lib))
	if !slices.ContainsFunc(using, func(l library.Learning) bool { return l.ID == older.ID }) || slices.ContainsFunc(using, func(l library.Learning) bool { return l.ID == newer.ID }) {
		t.Errorf("in use: %+v", using)
	}
}

// What was open on a page the reviewer approved is not said again later.
func TestDraft_ApprovedLeavesNothingOpen(t *testing.T) {
	r := &Run{Findings: map[string][]string{planFile: {"plan.md:3: too long"}, goalFile: {"goal.md:4: too long"}, readerKey: {"not clear"}}, NoReader: "not found"}
	if r.freshDrafts(); r.stillFound() != "" {
		t.Errorf("still said: %s", r.stillFound())
	}
}

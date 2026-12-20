package execrun

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/review"
)

// protectedIn is the code review's cards about protected files.
func protectedIn(r *Run) []BriefCard {
	var out []BriefCard
	for _, c := range r.Brief {
		if c.Rule == protectedRule {
			out = append(out, c)
		}
	}
	return out
}

// answer gives the reviewer's answer to card c.
func (s *session) answer(c BriefCard, label string) {
	if s.reviews.cards == nil {
		s.reviews.cards = map[string][]string{}
	}
	s.reviews.cards[c.ID] = []string{label}
}

// A changed protected file does not pause the run. The code review asks about
// it, and no approval counts until the reviewer answers. "Change it" has the
// agent put the file back; "Fine as is" accepts that content, and the file
// stays protected from there on.
func TestProtectedFile_AskedAtCodeReview(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "a.txt", "changed\n")
	work(t, r, "done.txt", "ok\n")
	out, r, _ := s.call(true)
	cards := protectedIn(r)
	if r.Stage != StageCodeReview || len(cards) != 1 || cards[0].File != "a.txt" || !cards[0].high() {
		t.Fatalf("stage %q cards %+v\n%s", r.Stage, r.Brief, out)
	}
	s.approve()
	if out, r, _ = s.call(true); r.Stage != StageCodeReview || r.CodeApproved != "" || !strings.Contains(out, "still to answer") {
		t.Fatalf("approved with the card open: stage %q\n%s", r.Stage, out)
	}

	s.answer(cards[0], briefChange)
	s.approve()
	if out, r, _ = s.call(true); r.Stage != StageBuild || !strings.Contains(out, "Put it back as it was") || !strings.Contains(out, "a.txt") {
		t.Fatalf("change it: stage %q\n%s", r.Stage, out)
	}
	before := r.Locked["a.txt"]

	// The agent changed it another way, and that is fine.
	work(t, r, "a.txt", "changed again\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(protectedIn(r)) != 1 {
		t.Fatalf("stage %q cards %+v", r.Stage, r.Brief)
	}
	s.answer(protectedIn(r)[0], briefFine)
	s.approve()
	if out, r, _ = s.call(true); r.Stage != StageCommit || r.CodeApproved == "" {
		t.Fatalf("fine as is: stage %q\n%s", r.Stage, out)
	}
	if got := r.Locked["a.txt"]; got == "" || got == before || changedLocked(r) != nil {
		t.Errorf("the file is not protected as the reviewer accepted it: %v", r.Locked)
	}
	// Put back as it first was, it is no change; anything else is one.
	first := execruntest.Git(t, r.Worktree, "show", "HEAD:a.txt")
	work(t, r, "a.txt", first+"\n")
	if got := changedLocked(r); got != nil {
		t.Errorf("a file put back as it was counts as changed: %v", got)
	}
	work(t, r, "a.txt", "a third time\n")
	if !slices.Equal(changedLocked(r), []string{"a.txt"}) {
		t.Error("a later change to the file goes unseen")
	}
}

// A deleted protected file is asked about too.
func TestProtectedFile_Deleted(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "done.txt", "ok\n")
	if err := os.Remove(filepath.Join(r.Worktree, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(protectedIn(r)) != 1 {
		t.Fatalf("stage %q cards %+v", r.Stage, r.Brief)
	}
}

// A protected file that git ignores is in no review's diff, so its change
// pauses the run.
func TestProtectedFile_UnseenPauses(t *testing.T) {
	s := newSession(t, "fix the login", Options{NoPlan: true})
	s.call(false)
	_, r, _ := s.call(false)
	work(t, r, ".gitignore", "local.env\n")
	work(t, r, "local.env", "a\n")
	s.write(goalFile, strings.Replace(buildGoal, "`a.txt`", "`local.env`", 1))
	s.call(true)
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageBuild || r.Locked["local.env"] == "" {
		t.Fatalf("stage %q locks %v", r.Stage, r.Locked)
	}
	work(t, r, "local.env", "b\n")
	work(t, r, "done.txt", "ok\n")
	if _, r, _ = s.call(true); r.Stage != StagePaused || !slices.Equal(r.PausedFiles, []string{"local.env"}) {
		t.Fatalf("stage %q files %v", r.Stage, r.PausedFiles)
	}
	if q := s.reviews.asked[len(s.reviews.asked)-1].Steps[0]; q.Options[0].Label != allowChange || !strings.Contains(q.Options[1].Detail, "puts local.env back") {
		t.Errorf("question %+v", q)
	}
}

// A bot's fix that changes a protected file is not pushed before the reviewer
// rules on it.
func TestWatch_BotRuleProtectedFile(t *testing.T) {
	s, r, bare := toWatch(t)
	if r.Locked["a.txt"] == "" {
		t.Fatalf("locks = %v", r.Locked)
	}
	pushed := r.Pushed
	s.forge.info.Items = []PRItem{bot("c1")}
	_, r, _ = s.call(true)
	work(t, r, "a.txt", "changed\n")
	commit(t, r, "a")
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || !strings.Contains(out, "a file the goal protects changed") || r.Pushed != pushed || remoteHead(t, bare, r) != pushed || len(protectedIn(r)) != 1 {
		t.Fatalf("stage %q pushed %q cards %+v\n%s", r.Stage, r.Pushed, r.Brief, out)
	}
}

// The agent's word that it acted does not settle a protected file: the file
// itself says whether the change is still there.
func TestProtectedFile_DoneMarkDoesNotSettleIt(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	first := execruntest.Git(t, r.Worktree, "show", "HEAD:a.txt")
	work(t, r, "a.txt", "changed\n")
	work(t, r, "done.txt", "ok\n")
	_, r, _ = s.call(true)
	c := protectedIn(r)[0]
	s.answer(c, briefChange)
	s.reviews.handled = map[string]bool{c.ID: true}
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageBuild || r.CodeApproved != "" {
		t.Fatalf("a done mark let a refused change through: stage %q", r.Stage)
	}
	// Put back during the review and marked done, it is settled.
	work(t, r, "a.txt", "changed another way\n")
	_, r, _ = s.call(true)
	c = protectedIn(r)[0]
	s.answer(c, briefChange)
	s.reviews.handled[c.ID] = true
	work(t, r, "a.txt", first+"\n")
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageCommit {
		t.Fatalf("put back: stage %q", r.Stage)
	}
}

// Several protected files are one card. Putting one back does not settle it.
func TestProtectedFile_SeveralAreOneCard(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	r.Locked["b.txt"] = hashBytes([]byte("as approved\n"))
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	first := execruntest.Git(t, r.Worktree, "show", "HEAD:a.txt")
	work(t, r, "a.txt", "changed\n")
	work(t, r, "b.txt", "changed\n")
	work(t, r, "done.txt", "ok\n")
	_, r, _ = s.call(true)
	cards := protectedIn(r)
	if len(cards) != 1 || !strings.Contains(cards[0].Text, "a.txt") || !strings.Contains(cards[0].Text, "b.txt") {
		t.Fatalf("cards %+v", r.Brief)
	}
	s.answer(cards[0], briefChange)
	s.reviews.handled = map[string]bool{cards[0].ID: true}
	work(t, r, "a.txt", first+"\n")
	s.approve()
	if _, r, _ = s.call(true); r.Stage != StageBuild && r.Stage != StageCodeReview || r.CodeApproved != "" {
		t.Fatalf("one file is still changed: stage %q", r.Stage)
	}
}

// A protected file that changes once the work is approved was on no card: the
// approval does not cover it.
func TestProtectedFile_ChangedAfterTheCards(t *testing.T) {
	s, r := toBuild(t, buildGoal)
	work(t, r, "a.txt", "changed\n")
	work(t, r, "done.txt", "ok\n")
	tree, err := workTree(t.Context(), filepath.Join(s.store.Dir(s.id), "x.index"), r)
	if err != nil {
		t.Fatal(err)
	}
	r.Stage, r.CodeApproved, r.Ship, r.Handed = StageCheck, tree, ShipCommit, false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || r.CodeApproved != "" || len(protectedIn(r)) != 1 {
		t.Fatalf("stage %q approved %q cards %+v", r.Stage, r.CodeApproved, r.Brief)
	}
}

// A protected file that the base branch changed came with the merge. The work
// did not change it, so nothing stops, and it is protected as merged.
func TestProtectedFile_ChangedByTheBase(t *testing.T) {
	s, r, bare := toWatch(t)
	clone := cloneAtBase(t, r, bare)
	for name, text := range map[string]string{"a.txt": "the base's\n", "login.go": "package login\n\nconst Main = 1\n"} {
		if err := os.WriteFile(filepath.Join(clone, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	execruntest.Git(t, clone, "add", "-A")
	execruntest.Git(t, clone, "commit", "-q", "-m", "The base moves on")
	execruntest.Git(t, clone, "push", "-q", "-f", "origin", r.BaseBranch)
	execruntest.Git(t, bare, "symbolic-ref", "HEAD", "refs/heads/"+r.BaseBranch)
	// The reviewer accepted a change to the file before the merge.
	r.LockedFirst = map[string]string{"a.txt": hashBytes([]byte("the first\n"))}
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if _, r, _ = s.call(true); r.Stage != StageFix || r.ReviewBase == "" {
		t.Fatalf("no merge started: stage %q", r.Stage)
	}
	// Resolved to what it held before that change, it drops the base's.
	work(t, r, "a.txt", "the first\n")
	if got := changedLocked(r); !slices.Equal(got, []string{"a.txt"}) {
		t.Errorf("resolved to the first content, and not asked about: %v", got)
	}
	work(t, r, "a.txt", "the base's\n")
	work(t, r, "login.go", "package login\n\nconst Main = 1\n")
	if _, r, _ = s.call(true); r.Stage != StageCodeReview || len(protectedIn(r)) != 0 {
		t.Fatalf("stage %q reason %q cards %+v", r.Stage, r.PausedReason, r.Brief)
	}
	if got := changedLocked(r); got != nil {
		t.Errorf("not protected as merged: %v", got)
	}
	// Back to what it was before the merge undoes the base's change.
	work(t, r, "a.txt", execruntest.Git(t, r.Worktree, "show", r.Base+":a.txt")+"\n")
	if got := changedLocked(r); !slices.Equal(got, []string{"a.txt"}) {
		t.Errorf("the base's change undone, and not asked about: %v", got)
	}

	// A file git ignores is in no tree. Deleted during a merge, it was not the
	// merge that deleted it.
	r.Locked = map[string]string{"local.env": hashBytes([]byte("a\n"))}
	tree, err := workTree(t.Context(), filepath.Join(t.TempDir(), "index"), r)
	if err != nil {
		t.Fatal(err)
	}
	if shown, fromBase, err := lockedIn(t.Context(), r, tree, changedLocked(r)); err != nil || shown != nil || fromBase != nil {
		t.Errorf("an ignored file deleted: shown %v from the base %v err %v", shown, fromBase, err)
	}
}

const promisePlan = "# Plan\n\n## Guards\n\n| Guard | Enforced by |\n|---|---|\n| Old rows are kept | new `TestRows_Kept` |\n"

// toPromise takes a run to its build under promisePlan.
func toPromise(t *testing.T) (*session, *Run) {
	t.Helper()
	was := samplePlan
	samplePlan = promisePlan
	t.Cleanup(func() { samplePlan = was })
	s := toApproval(t)
	r := s.toBuildFromApproval()
	if len(r.Guards) != 1 {
		t.Fatalf("guards = %+v", r.Guards)
	}
	work(t, r, "done.txt", "ok\n")
	return s, r
}

// The plan named a test the work has under another name. The run reads the
// table as it is now, so the agent's correction is enough: nothing pauses, and
// the reviewer finds it among what was decided.
func TestGuards_ReadFromTheCurrentPlan(t *testing.T) {
	s, r := toPromise(t)
	work(t, r, "rows_test.go", "package x\n\nfunc TestRows_AreKept() {}\n")
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !strings.Contains(out, "`TestRows_Kept`") || !strings.Contains(out, "correct that name in "+filepath.Join(s.store.Dir(s.id), planFile)) {
		t.Fatalf("the wrong name: stage %q\n%s", r.Stage, out)
	}
	s.write(planFile, strings.Replace(s.read(planFile), "TestRows_Kept", "TestRows_AreKept", 1))
	if out, r, _ = s.call(true); r.Stage != StageCodeReview {
		t.Fatalf("corrected: stage %q reason %q\n%s", r.Stage, r.PausedReason, out)
	}
	for _, c := range r.Brief {
		if c.Rule == droppedRule {
			t.Errorf("a correction is asked about: %+v", c)
		}
		for _, e := range c.Entries {
			if e.Rule == correctedRule && strings.Contains(e.Text, "`TestRows_AreKept` checks it, not `TestRows_Kept`") {
				return
			}
		}
	}
	t.Errorf("the correction is not listed: %+v", r.Brief)
}

// A promise taken out of the plan, or left to the agent, is asked about.
func TestGuards_DroppedPromiseIsAsked(t *testing.T) {
	for name, plan := range map[string]string{
		"the row is gone":   "# Plan\n",
		"left to the agent": strings.Replace(promisePlan, "new `TestRows_Kept`", "the agent", 1),
		"left to exec":      strings.Replace(promisePlan, "new `TestRows_Kept`", "exec", 1),
		"only a command":    strings.Replace(promisePlan, "new `TestRows_Kept`", "`go test ./...`", 1),
	} {
		t.Run(name, func(t *testing.T) {
			s, r := toPromise(t)
			s.write(planFile, plan)
			_, r, _ = s.call(true)
			if r.Stage != StageCodeReview {
				t.Fatalf("stage %q reason %q", r.Stage, r.PausedReason)
			}
			i := slices.IndexFunc(r.Brief, func(c BriefCard) bool { return c.Rule == droppedRule })
			if i < 0 || r.Brief[i].level() != review.LevelHigh || !strings.Contains(r.Brief[i].Text, "Old rows are kept") {
				t.Fatalf("cards %+v", r.Brief)
			}
			// A done mark does not keep the promise.
			s.answer(r.Brief[i], briefChange)
			s.reviews.handled = map[string]bool{r.Brief[i].ID: true}
			s.approve()
			if _, r, _ = s.call(true); r.Stage != StageBuild {
				t.Fatalf("marked done: stage %q", r.Stage)
			}
			_, r, _ = s.call(true)
			i = slices.IndexFunc(r.Brief, func(c BriefCard) bool { return c.Rule == droppedRule })
			if r.Stage != StageCodeReview || i < 0 {
				t.Fatalf("asked again: stage %q cards %+v", r.Stage, r.Brief)
			}
			s.answer(r.Brief[i], briefFine)
			s.approve()
			if _, r, _ = s.call(true); r.Stage != StageCommit {
				t.Fatalf("answered: stage %q", r.Stage)
			}
		})
	}
}

// A fix for a bot that takes a promised test out is not pushed without review.
func TestWatch_BotRuleDroppedPromise(t *testing.T) {
	s, r, bare := toWatch(t)
	work(t, r, "rows_test.go", "package login\n\nfunc TestRows_Kept() {}\n")
	commit(t, r, "Keep the rows")
	execruntest.Git(t, r.Worktree, "push", "-q", bare, "HEAD:"+r.Branch)
	r.Pushed = execruntest.Git(t, r.Worktree, "rev-parse", "HEAD")
	r.Guards, r.NoPlan = planGuards(promisePlan), false
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.write(planFile, promisePlan)
	s.forge.info.Head = r.Pushed
	s.forge.info.Items = []PRItem{bot("c1")}
	s.call(true)
	if err := os.Remove(filepath.Join(r.Worktree, "rows_test.go")); err != nil {
		t.Fatal(err)
	}
	commit(t, r, "Drop the test")
	out, now, _ := s.call(true)
	if now.Pushed != r.Pushed || remoteHead(t, bare, r) != r.Pushed || !strings.Contains(out, "a promise of the plan lost its check") {
		t.Fatalf("stage %q pushed %q\n%s", now.Stage, now.Pushed, out)
	}
}

// Nor is one that has another test check the promise, until the reviewer has
// had the card that says so.
func TestWatch_BotRuleCorrectedPromise(t *testing.T) {
	plan := strings.Replace(promisePlan, "new `TestRows_Kept`", "`TestRows_Other`", 1)
	for name, had := range map[string]bool{"not shown yet": false, "shown": true} {
		t.Run(name, func(t *testing.T) {
			s, r, bare := toWatch(t)
			work(t, r, "rows_test.go", "package login\n\nfunc TestRows_Kept() {}\n\nfunc TestRows_Other() {}\n")
			commit(t, r, "Keep the rows")
			execruntest.Git(t, r.Worktree, "push", "-q", bare, "HEAD:"+r.Branch)
			r.Pushed = execruntest.Git(t, r.Worktree, "rev-parse", "HEAD")
			r.Guards, r.NoPlan = planGuards(promisePlan), false
			if err := s.store.Save(r); err != nil {
				t.Fatal(err)
			}
			s.write(planFile, promisePlan)
			s.forge.info.Head = r.Pushed
			s.forge.info.Items = []PRItem{bot("c1")}
			_, r, _ = s.call(true)
			work(t, r, "rows_test.go", "package login\n\nfunc TestRows_Other() {}\n")
			commit(t, r, "Check it another way")
			s.write(planFile, plan)
			cards := droppedPromises(t.Context(), r, plan)
			if len(cards) != 1 || cards[0].Rule != correctedRule {
				t.Fatalf("cards %+v", cards)
			}
			if had {
				r.BriefAsked = map[string]bool{r.cardID(cards[0]): true}
				if err := s.store.Save(r); err != nil {
					t.Fatal(err)
				}
			}
			out, now, _ := s.call(true)
			if sent := now.Pushed != r.Pushed; sent != had || strings.Contains(out, "a promise of the plan is checked another way") == had {
				t.Fatalf("stage %q sent %v\n%s", now.Stage, sent, out)
			}
		})
	}
}

// "Fine as is" covers what a promise had lost when it was asked about, and not
// what it loses later. A change asked for stands until the promise is kept.
func TestGuards_DroppedPromiseLosesMore(t *testing.T) {
	_, r := toPromise(t)
	plan := strings.Replace(promisePlan, "new `TestRows_Kept`", "new `TestRows_Kept` and `TestRows_Order`", 1)
	r.Guards = planGuards(plan)
	work(t, r, "rows_test.go", "package x\n\nfunc TestRows_Order() {}\n")
	one := droppedPromises(t.Context(), r, plan)
	work(t, r, "rows_test.go", "package x\n")
	both := droppedPromises(t.Context(), r, plan)
	if len(one) != 1 || len(both) != 1 || one[0].Rule != droppedRule || both[0].Rule != droppedRule {
		t.Fatalf("one gone %+v, both gone %+v", one, both)
	}
	if one[0].id() == both[0].id() {
		t.Error("the answer for one lost test covers the second")
	}
	if p := one[0].promise(); p == "" || p != both[0].promise() {
		t.Errorf("the promise is %q, then %q", p, both[0].promise())
	}
}

// A run from before the cards is held to the names the reviewer approved: a
// plan the agent edits does not release it.
func TestGuards_OldRunKeepsTheApprovedNames(t *testing.T) {
	_, r := toPromise(t)
	r.M4 = false
	for name, set := range map[string]func(){
		"approved table": func() {},
		"names only":     func() { r.Guards, r.PlannedGuards = nil, []string{"TestRows_Kept"} },
	} {
		set()
		if missing := missingPlanned(t.Context(), r, "# Plan\n"); !slices.Equal(missing, []string{"TestRows_Kept"}) {
			t.Errorf("%s: missing %q", name, missing)
		}
	}
}

// A goal whose command starts in a folder that does not exist goes back to the
// agent, once: the folder can be one the work makes.
func TestGoalDraft_CommandFolderMissing(t *testing.T) {
	s := newSession(t, "fix the login", Options{NoPlan: true})
	s.call(false)
	s.write(goalFile, strings.Replace(buildGoal, "test -f done.txt", "cd handcar && test -f done.txt", 1))
	out, r, _ := s.call(true)
	if r.Stage != StageGoalDraft || !strings.Contains(out, `starts in the folder "handcar", which does not exist`) || s.reviews.opens != 0 {
		t.Fatalf("stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
	if _, r, _ = s.call(true); r.Stage != StageGoalReview {
		t.Fatalf("sent back twice: stage %q", r.Stage)
	}
}

// Before a workspace run has its worktrees, the plan's repositories say where
// the commands will run: inside the one, or in a folder that holds them all.
func TestFolderProblems_Workspace(t *testing.T) {
	ws := t.TempDir()
	for _, d := range []string{"client/src", "server"} {
		if err := os.MkdirAll(filepath.Join(ws, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	one, two := "## Repositories\n\n1. client\n", "## Repositories\n\n1. client\n2. server\n"
	for _, c := range []struct {
		plan, cmd string
		bad       bool
	}{
		{one, "cd client && npm test", true},
		{one, "cd src && npm test", false},
		{one, "npm test", false},
		{two, "cd client && npm test", false},
		{two, "cd 'client/src' ; npm test", false},
		{two, "cd src && npm test", true},
		{two, "cd /tmp && npm test", false},
		{two, "cd $DIR && npm test", false},
		{"# Plan\n", "cd nowhere && npm test", false},
	} {
		g := ParseGoal("## Done when\n- `" + c.cmd + "` exits 0.\n")
		if got := folderProblems(&Run{Workspace: ws}, g.Checks(), c.plan); (got != nil) != c.bad {
			t.Errorf("%q with %q: %q", c.cmd, c.plan, got)
		}
	}
}

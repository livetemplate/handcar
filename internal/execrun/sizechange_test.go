package execrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/review"
)

// resize is `exec size`: it records the size, and drives a run that stands at
// a stop it changes, as the command does.
func (s *session) resize(size string, askNothing bool) (string, *Run, error) {
	s.t.Helper()
	d := Deps{Store: s.store, Out: &s.out, Agent: Session{Out: &s.out}, Forge: s.forge, Reviews: s.reviews, Library: s.lib}
	drive, err := d.RequestSize(context.Background(), s.id, size, askNothing)
	if err != nil {
		s.t.Fatal(err)
	}
	if drive {
		return s.call(false)
	}
	r, err := s.store.Load(s.id)
	return "", r, err
}

// refused is why `exec size` does not take size, "" when it does.
func (s *session) refused(size string) string {
	d := Deps{Store: s.store, Out: &s.out, Agent: Session{Out: &s.out}, Forge: s.forge, Reviews: s.reviews, Library: s.lib}
	if _, err := d.RequestSize(context.Background(), s.id, size, false); err != nil {
		return err.Error()
	}
	return ""
}

// While the build is out, the size is only recorded. Large is then planned
// before the code review, with the work kept, and can become small again.
func TestSizeChange_DuringTheBuild(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{}, nil, nil)
	work(t, r, "done.txt", "ok\n")
	out, r, _ := s.resize(SizeLarge, false)
	if out != "" || r.Stage != StageBuild || !r.Handed || r.Size != SizeSmall {
		t.Fatalf("the unfinished build was driven: stage %q size %q\n%s", r.Stage, r.Size, out)
	}
	wt := r.Worktree
	out, r, _ = s.call(true)
	if r.Stage != StagePlanDraft || r.small() || r.SizeBy != sizeByUser || r.NoPlan || !r.PlanFirst || r.GoalHash != "" || r.Worktree != wt || !strings.Contains(out, "DO     plan-draft") || !strings.Contains(out, "large after the work on it began") {
		t.Fatalf("large: stage %q\n%+v\n%s", r.Stage, r, out)
	}
	if _, err := os.Stat(filepath.Join(wt, "done.txt")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
	s.write(planFile, samplePlan)
	if out, r, _ = s.call(true); r.Stage != StageGoalDraft {
		t.Fatalf("the plan: stage %q\n%s", r.Stage, out)
	}
	s.write(goalFile, buildGoal)
	if out, r, _ = s.call(true); r.Stage != StageGoalReview || s.reviews.opens != 1 {
		t.Fatalf("goal and plan page: stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}

	// Small again, before the goal is approved: the page closes, and the task
	// is sized with the user's word.
	store := r.ReviewStore
	out, r, _ = s.resize(SizeSmall, false)
	if r.Stage != StageSize || !r.small() || r.ReviewStore != "" || len(s.stopped) == 0 || s.stopped[len(s.stopped)-1] != store || !strings.Contains(out, "DO     size") {
		t.Fatalf("small: stage %q stopped %v\n%s", r.Stage, s.stopped, out)
	}
	s.write(sizeFile, smallFacts(t, nil))
	if out, r, _ = s.call(true); r.Stage != StageBuild || !r.small() || r.Worktree != wt || !r.GoalFromTask {
		t.Fatalf("sized: stage %q\n%s", r.Stage, out)
	}
}

// A plan or a goal draft is not work on the code: small takes its place at once.
func TestSizeChange_SmallAtADraft(t *testing.T) {
	s := newSized(t, Options{Size: SizeLarge}, nil)
	s.call(false)
	if out, r, _ := s.resize(SizeSmall, true); r.Stage != StageSize || !r.small() || !r.AskNothing || !strings.Contains(out, "DO     size") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	// And large in place of the sizing.
	s = newSized(t, Options{}, nil)
	s.call(false)
	if out, r, _ := s.resize(SizeLarge, false); r.Stage != StagePlanDraft || r.SizeBy != sizeByUser || !strings.Contains(out, "DO     plan-draft") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
}

// At the push question nothing is committed yet, so large plans the change
// first. The question no longer counts.
func TestSizeChange_LargeAtThePushQuestion(t *testing.T) {
	s, _ := toSmallPush(t, Options{})
	id := s.question().ID
	out, r, _ := s.resize(SizeLarge, false)
	if r.Stage != StagePlanDraft || r.ChatAsk != nil || !strings.Contains(out, "DO     plan-draft") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	if err := s.store.AnswerInChat(s.id, id, pushIt, "yes"); !errors.Is(err, ErrStaleQuestion) {
		t.Errorf("the old question takes an answer: %v", err)
	}
}

// After the first commit only the later stops change: large opens the page
// before the merge, and small closes it and asks in the chat.
func TestSizeChange_AtTheMerge(t *testing.T) {
	s, _ := toSmallMerge(t, Options{})
	out, r, _ := s.resize(SizeLarge, false)
	if r.Stage != StageMerge || r.ChatAsk != nil || r.small() || s.reviews.opens != 1 || !strings.Contains(out, "DO     merge") {
		t.Fatalf("large: stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
	s.resize(SizeSmall, false)
	r = s.asks(StageMerge, 1)
	if len(s.stopped) == 0 || r.ReviewStore != "" {
		t.Errorf("the page was left open: %v", s.stopped)
	}
	// "Ask me nothing" at the question merges with none.
	s.resize(SizeSmall, true)
	s.merged(r.Pushed)

	// The call that waits for the answer takes the size up by itself.
	s, _ = toSmallMerge(t, Options{})
	asked := make(chan error, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		_, err := (Deps{Store: s.store, Forge: s.forge, Reviews: s.reviews, Library: s.lib}).RequestSize(context.Background(), s.id, SizeLarge, false)
		asked <- err
	}()
	out, r, _ = s.call(true)
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	if r.Stage != StageMerge || r.small() || s.reviews.opens != 1 || !strings.Contains(out, "DO     merge") {
		t.Fatalf("while it waits: stage %q opens %d\n%s", r.Stage, s.reviews.opens, out)
	}
}

// A goal the user approved stands when the change becomes small: the open
// code review closes, and only a risk is asked about, in the chat.
func TestSizeChange_SmallAtTheCodeReview(t *testing.T) {
	for _, comments := range []bool{true, false} {
		s, r, _ := toGoesOn(t)
		work(t, r, "done.txt", "ok\n")
		work(t, r, "login.go", "package login\n")
		s.write(decisionsFile, "- [high design] One retry; not three. login.go:1\n")
		_, r, _ = s.call(true)
		opens := s.reviews.opens
		if r.Stage != StageCodeReview {
			t.Fatalf("stage %q", r.Stage)
		}
		if comments {
			// The review's comments would be lost with it.
			if err := os.MkdirAll(r.ReviewStore, 0o700); err != nil {
				t.Fatal(err)
			}
			row := "id,file,from_line,to_line,side,body,created_at,resolved\nc1,login.go,1,1,new,Say why,2026-01-02T03:04:05Z,false\n"
			if err := os.WriteFile(filepath.Join(r.ReviewStore, review.CommentsFileName), []byte(row), 0o600); err != nil {
				t.Fatal(err)
			}
			if why := s.refused(SizeSmall); !strings.Contains(why, "has 1 comment that you have not worked") {
				t.Errorf("comments left: %q", why)
			}
			continue
		}
		s.resize(SizeSmall, false)
		r = s.asks(StageCodeReview, opens)
		if r.GoalFromTask || r.GoalHash == "" {
			t.Error("the approved goal did not stand")
		}
		if out := s.out.String(); !strings.Contains(out, "The agent decided: One retry; not three.") {
			t.Errorf("the risk is not asked about:\n%s", out)
		}
	}
}

// Small is refused where the run cannot do it, with the reason, and nothing
// is recorded.
func TestSizeChange_Refused(t *testing.T) {
	s, r := toBuild(t, buildGoal) // reviewed before each push
	if why := s.refused(SizeSmall); !strings.Contains(why, "it has no merge to ask about") {
		t.Errorf("no watch: %q", why)
	}
	r.NoWatch = false
	r.ReviewAt = ReviewBeforePush
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if why := s.refused(SizeSmall); !strings.Contains(why, "reviewed before each push") {
		t.Errorf("before each push: %q", why)
	}
	// More than one repository, before the approval and after it.
	s = newSized(t, Options{Size: SizeLarge, Workspace: workspaceOf(t, "app", "client")}, nil)
	s.call(false)
	s.write(planFile, samplePlan+"\n## Repositories\n\n1. app\n2. client\n")
	if why := s.refused(SizeSmall); !strings.Contains(why, "its plan names 2 repositories") {
		t.Errorf("before the approval: %q", why)
	}
	r, _ = s.store.Load(s.id)
	r.GoalHash, r.Stage, r.More = "x", StageBuild, []*RepoState{{Name: "client"}}
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if why := s.refused(SizeSmall); !strings.Contains(why, "more than one repository") {
		t.Errorf("after the approval: %q", why)
	}
	r.Stage = StageDone
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	if why := s.refused(SizeLarge); !strings.Contains(why, "is done") {
		t.Errorf("a finished run: %q", why)
	}
	if _, ok := s.store.sizeAsked(r); ok {
		t.Error("a refused size was recorded")
	}
}

// Headless, the exec that waits in an open review takes the size up: the
// review ends for it, and the run goes on in the new size.
func TestSizeChange_HeadlessReview(t *testing.T) {
	s := newSized(t, Options{Size: SizeLarge, NoPlan: true}, nil)
	r, _ := s.store.Load(s.id)
	origin(t, r)
	sized := false
	stop := errors.New("sized")
	a := &scripted{t: t, s: s}
	agent := agentFunc(func(ctx context.Context, task Task) error {
		switch {
		case task.Stage == StageSize:
			sized = true
			return stop
		case task.Kind == TaskReview:
			if _, err := (Deps{Store: s.store, Forge: s.forge, Reviews: s.reviews}).RequestSize(ctx, s.id, SizeSmall, false); err != nil {
				t.Error(err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
				return errors.New("the review did not end")
			}
		}
		return a.Do(ctx, task)
	})
	out, r, err, _ := s.headless(agent)
	if !errors.Is(err, stop) || !sized || r.Stage != StageSize || !r.small() {
		t.Fatalf("stage %q err %v\n%s", r.Stage, err, out)
	}
}

// At a pause, large plans the change in place of the paused question, which
// no longer waits on the run's page.
func TestSizeChange_LargeAtAPause(t *testing.T) {
	s, _, _ := toSmallBuild(t, Options{}, nil, nil)
	s.page = true
	if err := s.store.RequestPause(s.id, "it needs a decision"); err != nil {
		t.Fatal(err)
	}
	asked := make(chan error, 1)
	go func() {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if _, ok := s.store.PendingQuestion(s.id); ok {
				break
			}
		}
		_, err := (Deps{Store: s.store, Forge: s.forge, Reviews: s.reviews, Library: s.lib}).RequestSize(context.Background(), s.id, SizeLarge, false)
		asked <- err
	}()
	out, r, _ := s.call(true)
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	if _, open := s.store.PendingQuestion(s.id); open || r.Stage != StagePlanDraft || r.small() || r.PausedReason != "" {
		t.Fatalf("stage %q question open %v paused %q\n%s", r.Stage, open, r.PausedReason, out)
	}
}

// writerFunc is an io.Writer made of a function.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A size that comes while an earlier one is taken up is not lost, and neither
// is one that moved the run when the run was not saved after it.
func TestSizeChange_RequestIsNotLost(t *testing.T) {
	s, _ := toSmallMerge(t, Options{})
	r, _ := s.store.Load(s.id)
	d := Deps{Store: s.store, Forge: s.forge, Reviews: s.reviews, Agent: Session{}}
	ask := func(size string) {
		t.Helper()
		if _, err := d.RequestSize(context.Background(), s.id, size, size == SizeSmall); err != nil {
			t.Fatal(err)
		}
	}
	ask(SizeSmall)
	first := true
	taking := d
	taking.Out = writerFunc(func(p []byte) (int, error) {
		if first {
			first = false
			ask(SizeLarge)
		}
		return len(p), nil
	})
	if _, err := taking.takeSize(context.Background(), r); err != nil || !r.small() || !r.AskNothing {
		t.Fatalf("the first: size %q err %v", r.Size, err)
	}
	if _, err := taking.takeSize(context.Background(), r); err != nil || r.small() || r.AskNothing {
		t.Fatalf("the second is lost: size %q err %v", r.Size, err)
	}
	if _, ok := s.store.sizeAsked(r); ok {
		t.Error("taken up, it still waits")
	}

	s, _, _ = toSmallBuild(t, Options{}, nil, nil)
	r, _ = s.store.Load(s.id)
	d = Deps{Store: s.store, Out: &s.out, Forge: s.forge, Reviews: s.reviews, Agent: Session{}}
	ask(SizeLarge)
	if next, err := d.takeSize(context.Background(), r); next != StagePlanDraft || err != nil {
		t.Fatalf("next %q err %v", next, err)
	}
	saved, _ := s.store.Load(s.id) // as after a crash
	if _, ok := s.store.sizeAsked(saved); !ok {
		t.Error("the request is lost with the run not saved")
	}
}

// A large run made small while a reader has its drafts, and then large again,
// gets a plan task of its own.
func TestSizeChange_ReaderIsForgotten(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{}, nil, nil)
	r.Reading = true
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.write(planFile, samplePlan) // from before the work
	s.resize(SizeLarge, false)
	out, r, _ := s.call(true)
	if r.Stage != StagePlanDraft || r.Reading || !strings.Contains(out, "DO     plan-draft") || !strings.Contains(out, "large after the work on it began") {
		t.Fatalf("stage %q reading %v\n%s", r.Stage, r.Reading, out)
	}
	if out, r, _ = s.call(true); r.Stage != StagePlanDraft || !strings.Contains(out, "There is no plan at") {
		t.Errorf("the old plan is taken: stage %q\n%s", r.Stage, out)
	}
}

// The commit the run itself asked for is no work of the adopted branch.
func TestSizeChange_AdoptedAtTheCommit(t *testing.T) {
	s, r := toSmallMerge(t, Options{})
	r.Adopt, r.Committed, r.Pushed, r.Stage = r.Worktree, "", "", StageCommit
	if why, err := (Deps{Store: s.store, Forge: s.forge}).notSmall(context.Background(), r); why != "" || err != nil {
		t.Errorf("refused: %q %v", why, err)
	}
	r.Stage = StageBuild
	if why, _ := (Deps{Store: s.store, Forge: s.forge}).notSmall(context.Background(), r); !strings.Contains(why, "commits of its own") {
		t.Errorf("own commits during the build: %q", why)
	}
}

package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/checks"
)

// scriptReader says "no" to a line that has the word in no, and "yes" to others.
type scriptReader struct {
	mu    sync.Mutex
	no    string
	quote string
	tasks []string
	raw   string // the answer, whatever is asked
	err   error
	block chan struct{}
}

var (
	taskCheck = regexp.MustCompile(`(?m)^\{"check": "([0-9a-f]+)"`)
	taskLine  = regexp.MustCompile(`(?m)^(\d+)\. Section "(.*)": (.*)$`)
)

func (r *scriptReader) Read(ctx context.Context, task string) (string, error) {
	r.mu.Lock()
	r.tasks = append(r.tasks, task)
	r.mu.Unlock()
	if r.block != nil {
		select {
		case <-r.block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if r.err != nil || r.raw != "" {
		return r.raw, r.err
	}
	return r.answer(task), nil
}

func (r *scriptReader) answer(task string) string {
	var lines []string
	for _, m := range taskLine.FindAllStringSubmatch(task, -1) {
		holds, why, quote := "yes", "", ""
		if r.no != "" && strings.Contains(m[3], r.no) {
			holds, why, quote = "no", "The point is not there.", r.quote
		}
		q, _ := json.Marshal(quote)
		lines = append(lines, fmt.Sprintf(`{"n":%s,"holds":%q,"says":"Something.","why":%q,"quote":%s}`, m[1], holds, why, q))
	}
	return fmt.Sprintf(`{"check":%q,"lines":[%s]}`, taskCheck.FindStringSubmatch(task)[1], strings.Join(lines, ","))
}

func (r *scriptReader) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.tasks)
}

// checkedReview is a review with the line "Say MISSING things." for Risks and "The
// cost." for Costs, sent, and the agent done with the outline.
func checkedReview(t *testing.T) (*HandcarController, HandcarState, *scriptReader) {
	t.Helper()
	c, st := outlineEditReview(t)
	r := &scriptReader{no: "MISSING"}
	c.OutlineReader = r
	c.UIPrefsPath = filepath.Join(t.TempDir(), "ui-prefs.json")
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "Say MISSING things."})
	st = act(t, st, c.SetOutlineItem, "Costs", map[string]any{"s": "The cost."})
	st, err := c.SendOutline(st, regionCtx("x", nil))
	if err != nil {
		t.Fatal(err)
	}
	return c, st, r
}

// batch is a batch of the agent's edits with its end, and what the check does then.
func batch(t *testing.T, c *HandcarController, st HandcarState, doc string) HandcarState {
	t.Helper()
	if doc != "" {
		writePlan(t, c, doc)
	}
	st = agentDone(t, c, st)
	c.outlineRuns.quiet.Store(true)
	if err := c.compareOutline(context.Background(), "plan.md", false); err != nil {
		t.Fatal(err)
	}
	return remount(t, c, st)
}

func outlineRes(t *testing.T, st HandcarState) checks.Result {
	t.Helper()
	r, ok := st.checkResult(OutlineCheckID)
	if !ok {
		t.Fatal("the check is not there")
	}
	return r
}

var planEdited = strings.Replace(planDoc, "The queue can be full.", "The queue can be full. Then mail waits.", 1)

func TestOutlineWants_StayAfterTheMatch(t *testing.T) {
	c, st, _ := checkedReview(t)
	st = batch(t, c, st, planEdited)
	if st.OutlineEdit.SentAt != "" {
		t.Fatal("the outline is not settled")
	}
	// The agent's own line for the section does not hide it.
	o, err := NewOutlineLines("plan.md", planEdited, []SectionSays{{Line: 17, Says: "The agent's words."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := AppendJSONL(OutlinePath(c.CSVPath), o); err != nil {
		t.Fatal(err)
	}
	st = remount(t, c, st)
	shows := func(when string) {
		t.Helper()
		if got := editRows(st); !strings.Contains(got, "## Risks <Say MISSING things.>") || strings.Contains(got, "new line") {
			t.Errorf("%s:\n%s", when, got)
		}
	}
	st, err = c.EditOutline(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	shows("after the match")
	st = act(t, st, c.CutOutlineItem, "Design", nil)
	if st, err = c.ResetOutline(st, regionCtx("x", nil)); err != nil {
		t.Fatal(err)
	}
	shows("after Start over")
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "Another."})
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "Say MISSING things."})
	shows("typed again")
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": ""})
	if got := editRows(st); strings.Contains(got, "MISSING") {
		t.Errorf("an emptied line stays:\n%s", got)
	}
}

func TestOutlineWants_FollowTheirSection(t *testing.T) {
	c, st, r := checkedReview(t)
	st = batch(t, c, st, planEdited)
	// In steps the section gets another place, name and text. No tab saves it.
	for _, doc := range []string{
		"# Plan\n\nWe move email to a queue.\n\n## Risks\n\nThe queue can be full. Then mail waits.\n\n## Design\n\nWorkers take one job.\n\n## Costs\n\nOne server.\n",
		"# Plan\n\nWe move email to a queue.\n\n## Dangers\n\nThe queue can be full. Then mail waits.\n\n## Design\n\nWorkers take one job.\n\n## Costs\n\nOne server.\n",
		"# Plan\n\nWe move email to a queue.\n\n## Dangers\n\nAll of this is new.\n\n## Design\n\nWorkers take one job.\n\n## Costs\n\nOne server.\n",
	} {
		writePlan(t, c, doc)
		if err := c.compareOutline(context.Background(), "plan.md", false); err != nil {
			t.Fatal(err)
		}
	}
	if last := r.asked()[len(r.asked())-1]; !strings.Contains(last, `Section "Plan > Dangers": Say MISSING things.`) {
		t.Errorf("the line is not with its section:\n%s", last)
	}
	if got := outlineRes(t, remount(t, c, st)); len(got.Findings) != 1 || !strings.Contains(got.Findings[0].Message, "“Dangers” must say: Say MISSING things.") {
		t.Errorf("%+v", got.Findings)
	}
}

func TestOutlineWants_SectionIsGone(t *testing.T) {
	c, st, r := checkedReview(t)
	st = batch(t, c, st, planEdited)
	n := len(r.asked())
	gone := planDoc[:strings.Index(planDoc, "## Risks")]
	st = batch(t, c, st, gone)
	res := outlineRes(t, st)
	if len(res.Findings) != 1 || !strings.Contains(res.Findings[0].Message, "The section “Risks” is not in the document any more. Your line for it: Say MISSING things.") {
		t.Fatalf("%+v", res.Findings)
	}
	if len(r.asked()) != n {
		t.Error("a reader was asked about a section that is gone")
	}
	st = batch(t, c, st, planEdited)
	if res := outlineRes(t, st); len(res.Findings) != 1 || strings.Contains(res.Findings[0].Message, "any more") {
		t.Errorf("it is back: %+v", res.Findings)
	}
}

func TestOutlineCheck_OnlyChangedSections(t *testing.T) {
	c, st, r := checkedReview(t)
	// Not while the agent has the outline.
	c.outlineRuns.quiet.Store(true)
	if err := c.compareOutline(context.Background(), "plan.md", false); err != nil || len(r.asked()) != 0 {
		t.Fatalf("%d readers before the agent is done, %v", len(r.asked()), err)
	}
	// The agent left the sections as they were: the new lines are compared all the same.
	st = batch(t, c, st, "")
	if n := len(r.asked()); n != 1 || strings.Count(r.asked()[0], ". Section ") != 2 {
		t.Fatalf("%d readers for two new lines", n)
	}
	st = batch(t, c, st, strings.Replace(planDoc, "Five tries.", "Six tries.", 1))
	if n := len(r.asked()); n != 1 {
		t.Fatalf("a batch that touched no section with a line started a reader")
	}
	st = batch(t, c, st, planEdited)
	if n := len(r.asked()); n != 2 || strings.Contains(r.asked()[1], "The cost.") {
		t.Fatalf("%d readers, and the last was asked:\n%s", n, r.asked()[n-1])
	}
	// The line of the title is about all of the document, and that of a section
	// about its parts.
	st, err := c.EditOutline(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	st = act(t, st, c.SetOutlineItem, "Plan", map[string]any{"s": "Email waits."})
	st = act(t, st, c.SetOutlineItem, "Design", map[string]any{"s": "How it works."})
	if st, err = c.SendOutline(st, regionCtx("x", nil)); err != nil {
		t.Fatal(err)
	}
	st = batch(t, c, st, "")
	n := len(r.asked())
	batch(t, c, st, strings.Replace(planEdited, "Five tries.", "Six tries.", 1))
	if got := r.asked(); len(got) != n+1 || !strings.Contains(got[n], "Email waits.") || !strings.Contains(got[n], "How it works.") || strings.Contains(got[n], "The cost.") {
		t.Errorf("%d readers after a part changed", len(got)-n)
	}
}

// Each sign that a batch ended starts the check, and a tick between them does not.
func TestOutlineCheck_EachEndOfABatch(t *testing.T) {
	c, _, _ := checkedReview(t)
	woke := func() bool {
		select {
		case <-c.outlineRuns.woken():
			return true
		default:
			return false
		}
	}
	for i, step := range []struct{ quiet, signal, wakes bool }{
		{false, true, false}, // the agent works
		{true, false, true},  // it became quiet
		{true, false, false},
		{true, true, true}, // it says "done" after that
		{false, false, false},
		{true, true, true},
	} {
		c.outlineTick(step.quiet, step.signal)
		if got := woke(); got != step.wakes {
			t.Errorf("step %d wakes: %v", i, got)
		}
	}
}

func TestOutlineCheck_OneAtATime(t *testing.T) {
	c, st, r := checkedReview(t)
	r.block = make(chan struct{})
	agentDone(t, c, st)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.RunOutlineChecks(ctx); close(done) }()
	for range 5 {
		c.outlineTick(false, false)
		c.outlineTick(true, true)
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	wait("no reader started", func() bool { return len(r.asked()) == 1 })
	if res := outlineRes(t, remount(t, c, st)); res.Status != checks.StatusRunning {
		t.Errorf("while it reads: %s", res.Status)
	}
	writePlan(t, c, planEdited) // while the reader reads the text before
	close(r.block)
	wait("the new text is not read", func() bool { return len(r.asked()) == 2 })
	wait("no answer", func() bool { return len(loadOutlineChecks(c.CSVPath, "plan.md").Answers) == 3 })
	stop()
	<-done
	if n := len(r.asked()); n != 2 {
		t.Errorf("%d readers", n)
	}
}

func TestOutlineCheck_BadAnswer(t *testing.T) {
	for name, r := range map[string]*scriptReader{"no JSON": {raw: "I think so."}, "it ended": {err: errors.New("Claude Code ended with an error")}} {
		c, st, _ := checkedReview(t)
		c.OutlineReader = r
		agentDone(t, c, st)
		c.outlineRuns.quiet.Store(true)
		if err := c.compareOutline(context.Background(), "plan.md", false); err == nil {
			t.Errorf("%s: no error", name)
		}
		if n, want := len(r.asked()), map[bool]int{true: 2, false: 1}[r.err == nil]; n != want {
			t.Errorf("%s: asked %d times, want %d", name, n, want)
		}
		st = remount(t, c, st)
		if res := outlineRes(t, st); res.Status != checks.StatusError || res.Err == "" {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

func TestOutlineCheck_OffStartsNoReader(t *testing.T) {
	c, st, r := checkedReview(t)
	st, err := c.ToggleCheckEnabled(st, regionCtx("x", map[string]any{"id": OutlineCheckID}))
	if err != nil {
		t.Fatal(err)
	}
	st = batch(t, c, st, planEdited)
	if st, err = c.CheckOutline(st, regionCtx("x", nil)); err != nil || len(r.asked()) != 0 {
		t.Fatalf("%d readers, %v", len(r.asked()), err)
	}
	outlineRes(t, st) // its row is there, to turn it on again
	if st, err = c.ToggleCheckEnabled(st, regionCtx("x", map[string]any{"id": OutlineCheckID})); err != nil {
		t.Fatal(err)
	}
	if batch(t, c, st, ""); len(r.asked()) != 1 {
		t.Error("it does not run when it is on again")
	}
}

func TestOutlineCheck_IgnoreEndsWithAChange(t *testing.T) {
	c, st, r := checkedReview(t)
	st = batch(t, c, st, planEdited)
	if m := st.OutlineCheck.Marks[17]; !m.Fails || m.Why == "" || !st.OutlineCheck.Marks[13].Holds {
		t.Fatalf("the marks: %+v", st.OutlineCheck.Marks)
	}
	st, err := c.DismissFinding(st, regionCtx("x", map[string]any{"path": "plan.md", "id": OutlineCheckID, "index": 0}))
	if err != nil || st.Flash != "Ignored: Risks" {
		t.Fatalf("%q, %v", st.Flash, err)
	}
	quiet := func(when string, want int) {
		t.Helper()
		if res := outlineRes(t, st); len(res.Findings) != want || st.OutlineCheck.Failing != want {
			t.Errorf("%s: %d findings, %d marked, want %d", when, len(res.Findings), st.OutlineCheck.Failing, want)
		}
	}
	quiet("ignored", 0)
	st = batch(t, c, st, strings.Replace(planEdited, "Five tries.", "Six tries.", 1))
	quiet("another section changed", 0)
	st = batch(t, c, st, strings.Replace(planEdited, "mail waits.", "mail is late.", 1))
	quiet("the section changed", 1)
	_ = r
}

// When the agent changed a section and it still does not say the line, the new
// finding can be queued as the first was.
func TestOutlineCheck_QueueAgain(t *testing.T) {
	c, st, _ := checkedReview(t)
	st = batch(t, c, st, planEdited)
	queue := func() {
		t.Helper()
		var err error
		if st, err = c.QueueFinding(st, regionCtx("x", map[string]any{"path": "plan.md", "id": OutlineCheckID, "index": 0})); err != nil {
			t.Fatal(err)
		}
	}
	queue()
	n := len(st.Comments)
	if cm := st.Comments[n-1]; cm.Check != OutlineCheckID || !strings.Contains(cm.Body, "“Risks” must say: Say MISSING things.") || len(st.queuedFindings()) != 1 {
		t.Fatalf("queued: %+v", cm)
	}
	st = batch(t, c, st, strings.Replace(planEdited, "mail waits.", "mail is late.", 1))
	if len(st.queuedFindings()) != 0 {
		t.Error("the new finding reads as queued")
	}
	if queue(); len(st.Comments) != n+1 {
		t.Error("it cannot be queued again")
	}
}

func TestOutlineCheck_QuoteIsInTheSection(t *testing.T) {
	for quote, want := range map[string][4]int{
		"queue can  be": {19, 4, 19, 16},
		"full. Then":    {19, 17, 20, 4},
		"One server.":   {17, 0, 17, 0}, // of another section
		"made up":       {17, 0, 17, 0},
		"":              {17, 0, 17, 0},
	} {
		c, st, r := checkedReview(t)
		r.quote = quote
		st = batch(t, c, st, strings.Replace(planEdited, "full. Then", "full.\nThen", 1))
		f := outlineRes(t, st).Findings[0]
		if got := [4]int{f.Line, f.FromCol, f.EndLine, f.ToCol}; got != want {
			t.Errorf("%q is at %v, want %v", quote, got, want)
		}
	}
}

func TestOutlineCheck_SendsNothing(t *testing.T) {
	c, st, _ := checkedReview(t)
	n := len(st.Comments)
	st = batch(t, c, st, planEdited)
	if len(st.Comments) != n || len(c.loadCommentsFromDisk()) != n {
		t.Error("the check added a comment")
	}
	// Also when no reader can start.
	c.OutlineReader = nil
	c.outlineTick(false, true)
	c.outlineTick(true, true)
	if len(c.loadCommentsFromDisk()) != n {
		t.Error("the agent was asked by itself")
	}
}

func TestOutlineCheck_StaleResultIsGone(t *testing.T) {
	c, st, _ := checkedReview(t)
	st = batch(t, c, st, planEdited)
	writePlan(t, c, strings.Replace(planEdited, "mail waits.", "mail is late.", 1))
	st = remount(t, c, st)
	if res := outlineRes(t, st); len(res.Findings) != 0 || res.Status == checks.StatusPass || st.OutlineCheck.Missing != 1 {
		t.Errorf("an answer for another text: %+v", res)
	}
	writePlan(t, c, planEdited)
	if res := outlineRes(t, remount(t, c, st)); len(res.Findings) != 1 {
		t.Errorf("the answer for this text is gone: %+v", res)
	}
}

// Each of these cost readers, or lost a line, in a review of this check.
func TestOutlineCheck_Findings(t *testing.T) {
	during := func(c *HandcarController, r *scriptReader, edit func(n int)) {
		c.OutlineReader = readerFunc(func(ctx context.Context, task string) (string, error) {
			n := len(r.asked())
			if n > 10 {
				return "", errors.New("too many readers")
			}
			edit(n)
			return r.Read(ctx, task)
		})
	}
	t.Run("one press is one reading while the agent works", func(t *testing.T) {
		c, st, r := checkedReview(t)
		agentDone(t, c, st)
		during(c, r, func(n int) {
			writePlan(t, c, strings.Replace(planEdited, "mail waits", fmt.Sprintf("mail waits %d", n), 1))
		})
		if err := c.compareOutline(context.Background(), "plan.md", true); err != nil || len(r.asked()) != 1 {
			t.Errorf("%d readers, %v", len(r.asked()), err)
		}
	})
	t.Run("a change by the reviewer ends it", func(t *testing.T) {
		c, st, r := checkedReview(t)
		agentDone(t, c, st)
		c.outlineRuns.quiet.Store(true)
		during(c, r, func(n int) {
			c.outlineTick(false, false) // the reviewer writes
			writePlan(t, c, planEdited)
		})
		if err := c.compareOutline(context.Background(), "plan.md", false); err != nil || len(r.asked()) != 1 {
			t.Errorf("%d readers, %v", len(r.asked()), err)
		}
	})
	t.Run("a question with no answer is not asked again by itself", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		bad := &scriptReader{raw: "no JSON"}
		c.OutlineReader = bad
		agentDone(t, c, st)
		c.outlineRuns.quiet.Store(true)
		for range 4 {
			_ = c.compareOutline(context.Background(), "plan.md", false)
		}
		if n := len(bad.asked()); n != 2 {
			t.Errorf("asked %d times", n)
		}
		writePlan(t, c, planEdited)
		if _ = c.compareOutline(context.Background(), "plan.md", false); len(bad.asked()) != 4 {
			t.Error("a new text is not read")
		}
	})
	t.Run("a question for each document", func(t *testing.T) {
		c, st, r := checkedReview(t)
		c.OutlineReader = nil
		if err := os.WriteFile(filepath.Join(c.RepoPath, "other.md"), []byte("# Other\n\n## One\n\n1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		c.SingleFile = ""
		st = agentDone(t, c, remount(t, c, st))
		st, err := c.CheckOutline(st, regionCtx("x", nil))
		if err != nil {
			t.Fatal(err)
		}
		if st, err = c.selectFile(st, "other.md"); err != nil {
			t.Fatal(err)
		}
		if st, err = c.EditOutline(st, nil); err != nil {
			t.Fatal(err)
		}
		row := outlineList(st)[1]
		if _, err = c.CheckOutline(st, regionCtx("x", map[string]any{"s-" + fileTag("other.md") + "-" + row.ID: "One."})); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"plan.md", "other.md"} {
			task, err := os.ReadFile(outlineQuestionPath(c.CSVPath, loadOutlineChecks(c.CSVPath, file).Ask))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := AnswerOutline(c.CSVPath, file, r.answer(string(task))); err != nil {
				t.Errorf("%s: %v", file, err)
			}
		}
	})
	t.Run("typing a line back keeps it", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		o, err := NewOutlineLines("plan.md", planEdited, []SectionSays{{Line: 17, Says: "Say MISSING things."}})
		if err != nil {
			t.Fatal(err)
		}
		if err := AppendJSONL(OutlinePath(c.CSVPath), o); err != nil {
			t.Fatal(err)
		}
		if st, err = c.EditOutline(remount(t, c, st), nil); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"Say MISSING things. x", "Say MISSING things."} {
			st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": s})
		}
		if n := len(outlineRes(t, remount(t, c, st)).Findings); n != 1 {
			t.Errorf("%d findings: the line is gone", n)
		}
	})
	t.Run("typing back a line that was only compared", func(t *testing.T) {
		c, st := outlineEditReview(t)
		c.OutlineReader = &scriptReader{}
		row := outlineList(st)[4]
		st, err := c.CheckOutline(st, regionCtx("x", map[string]any{"s-" + fileTag("plan.md") + "-" + row.ID: "A new one."}))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"A new one. x", "A new one."} {
			st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": s})
		}
		if st, err = c.SendOutline(st, regionCtx("x", nil)); err != nil || len(st.Comments) != 1 {
			t.Errorf("it is not sent: %q, %v", st.Flash, err)
		}
	})
	t.Run("two sections are gone", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		st = batch(t, c, st, planDoc[:strings.Index(planDoc, "## Costs")])
		st, err := c.QueueFinding(st, regionCtx("x", map[string]any{"path": "plan.md", "id": OutlineCheckID, "index": 0}))
		if err != nil {
			t.Fatal(err)
		}
		n := len(st.Comments)
		if st, err = c.QueueAllFindings(st, regionCtx("x", map[string]any{"id": OutlineCheckID})); err != nil || len(st.Comments) != n+1 {
			t.Errorf("the other cannot be queued: %d comments, %v", len(st.Comments)-n, err)
		}
	})
	t.Run("an ignored finding hides no line that is not compared", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		st, err := c.DismissFinding(st, regionCtx("x", map[string]any{"path": "plan.md", "id": OutlineCheckID, "index": 0}))
		if err != nil {
			t.Fatal(err)
		}
		writePlan(t, c, strings.Replace(planEdited, "One server.", "Free of charge.", 1))
		if res := outlineRes(t, remount(t, c, st)); res.Status != checks.StatusNotRun {
			t.Errorf("the check says %q", res.Status)
		}
	})
	t.Run("off and on show in the Outline at once", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		marks := func() (n int) {
			for _, r := range st.OutlineRows() {
				if r.Mark.Holds || r.Mark.Fails {
					n++
				}
			}
			return n
		}
		for _, want := range []int{0, 2} {
			var err error
			if st, err = c.ToggleCheckEnabled(st, regionCtx("x", map[string]any{"id": OutlineCheckID})); err != nil {
				t.Fatal(err)
			}
			if got := marks(); got != want || strings.Contains(st.OutlineBar().Text, "See Checks") != (want > 0) {
				t.Errorf("%d marks, want %d, and the bar says %q", got, want, st.OutlineBar().Text)
			}
		}
	})
	t.Run("sections are followed without a reader", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		c.OutlineReader = nil
		st = batch(t, c, st, planEdited)
		moved := "# Plan\n\nWe move email to a queue.\n\n## Risks\n\nThe queue can be full. Then mail waits.\n\n## Design\n\nWorkers take one job.\n\n## Costs\n\nOne server.\n"
		st = batch(t, c, st, moved)
		st = batch(t, c, st, strings.Replace(moved, "## Risks", "## Dangers", 1))
		st = batch(t, c, st, strings.NewReplacer("## Risks", "## Dangers", "The queue can be full. Then mail waits.", "All new.").Replace(moved))
		if res := outlineRes(t, st); len(res.Findings) != 0 {
			t.Errorf("%+v", res.Findings)
		}
	})
	t.Run("a cut that is not sent changes no result", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		st, err := c.EditOutline(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		st = act(t, st, c.CutOutlineItem, "Risks", nil)
		if res := outlineRes(t, remount(t, c, st)); len(res.Findings) != 1 {
			t.Errorf("%+v", res)
		}
	})
	t.Run("a section that is gone is no edit of the outline", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		st = batch(t, c, st, planDoc[:strings.Index(planDoc, "## Risks")])
		st, err := c.EditOutline(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		st = act(t, st, c.SetOutlineItem, "Design", map[string]any{"s": "How it works."})
		if st, err = c.SendOutline(st, regionCtx("x", nil)); err != nil {
			t.Fatal(err)
		}
		if body := st.Comments[len(st.Comments)-1].Body; strings.Contains(body, "Risks") {
			t.Errorf("the request:\n%s", body)
		}
		if res := outlineRes(t, st); len(res.Findings) != 1 {
			t.Errorf("the check does not say it any more: %+v", res)
		}
	})
}

// What stays of the lines when the reviewer changes their mind.
func TestOutlineWants_ChangeOfMind(t *testing.T) {
	reset := func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
		t.Helper()
		st, err := c.EditOutline(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		if st, err = c.ResetOutline(st, regionCtx("x", nil)); err != nil {
			t.Fatal(err)
		}
		return st
	}
	t.Run("Start over keeps the order", func(t *testing.T) {
		c, st := outlineEditReview(t)
		c.OutlineReader = &scriptReader{}
		st = act(t, st, c.SetOutlineItem, "Retries", map[string]any{"s": "How often."})
		st, err := c.SendOutline(st, regionCtx("x", nil))
		if err != nil {
			t.Fatal(err)
		}
		st = reset(t, c, batch(t, c, st, strings.Replace(planDoc, "Five tries.", "Six tries.", 1)))
		if v := st.OutlineEditView(); v.Changed != 0 || !strings.Contains(editRows(st), "### Retries <How often.>") {
			t.Errorf("%d changes:\n%s", v.Changed, editRows(st))
		}
	})
	t.Run("a section that the reviewer added back", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		st = batch(t, c, st, planDoc[:strings.Index(planDoc, "## Risks")])
		st, err := c.EditOutline(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		if st, err = c.AddOutlineItem(st, regionCtx("x", nil)); err != nil {
			t.Fatal(err)
		}
		st = act(t, st, c.SetOutlineItem, "New section", map[string]any{"h": "Risks", "s": "Say what fails."})
		if st, err = c.SendOutline(st, regionCtx("x", nil)); err != nil {
			t.Fatal(err)
		}
		st = batch(t, c, st, planEdited)
		if res := outlineRes(t, st); res.Status != checks.StatusPass {
			t.Errorf("%+v", res)
		}
	})
	t.Run("Start over after Check now keeps the line that was sent", func(t *testing.T) {
		c, st, _ := checkedReview(t)
		st = batch(t, c, st, planEdited)
		st, err := c.EditOutline(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "Another line."})
		if st, err = c.CheckOutline(st, regionCtx("x", nil)); err != nil {
			t.Fatal(err)
		}
		if err := c.compareOutline(context.Background(), "plan.md", true); err != nil {
			t.Fatal(err)
		}
		if res := outlineRes(t, remount(t, c, st)); res.Status != checks.StatusPass {
			t.Errorf("the line that was tried: %+v", res)
		}
		st = reset(t, c, remount(t, c, st))
		if res := outlineRes(t, remount(t, c, st)); len(res.Findings) != 1 || !strings.Contains(editRows(st), "<Say MISSING things.>") {
			t.Errorf("%+v\n%s", res, editRows(st))
		}
	})
	t.Run("a request that is taken back", func(t *testing.T) {
		c, st, r := checkedReview(t)
		st, err := c.DeleteComment(st, regionCtx("x", map[string]any{"id": st.Comments[0].ID}))
		if err != nil {
			t.Fatal(err)
		}
		st.LastDeletedComment = nil // Undo is over
		st = remount(t, c, st)
		if st, err = c.EditOutline(st, nil); err != nil || !strings.Contains(editRows(st), "<Say MISSING things.> [new line]") {
			t.Fatalf("the edits are gone, %v:\n%s", err, editRows(st))
		}
		c.outlineRuns.quiet.Store(true)
		if err := c.compareOutline(context.Background(), "plan.md", false); err != nil || len(r.asked()) != 0 {
			t.Errorf("%d readers for lines that were not sent, %v", len(r.asked()), err)
		}
		if st = reset(t, c, st); strings.Contains(editRows(st), "MISSING") {
			t.Errorf("Start over keeps it:\n%s", editRows(st))
		}
	})
}

type readerFunc func(ctx context.Context, task string) (string, error)

func (f readerFunc) Read(ctx context.Context, task string) (string, error) { return f(ctx, task) }

// Check now also takes a line that was typed and not sent.
func TestOutlineCheck_Now(t *testing.T) {
	c, st := outlineEditReview(t)
	r := &scriptReader{no: "MISSING"}
	c.OutlineReader = r
	st, err := c.CheckOutline(st, regionCtx("x", nil))
	if err != nil || st.Flash != "Write a line for a section first" {
		t.Fatalf("%q, %v", st.Flash, err)
	}
	row := outlineList(st)[4]
	if st, err = c.CheckOutline(st, regionCtx("x", map[string]any{"s-" + fileTag("plan.md") + "-" + row.ID: "A MISSING one."})); err != nil {
		t.Fatal(err)
	}
	if !c.outlineRuns.asked("plan.md") || len(st.Comments) != 0 {
		t.Fatal("no reader is on its way")
	}
	if err := c.compareOutline(context.Background(), "plan.md", true); err != nil {
		t.Fatal(err)
	}
	st = remount(t, c, st)
	if res := outlineRes(t, st); len(res.Findings) != 1 || len(r.asked()) != 1 {
		t.Errorf("%+v", res)
	}
	if got := editRows(st); !strings.Contains(got, "## Risks <A MISSING one.> [new line]") {
		t.Errorf("the line is no edit any more:\n%s", got)
	}
	if st, err = c.CheckOutline(st, regionCtx("x", nil)); err != nil || st.Flash != "Each of your lines is compared with this text already" {
		t.Errorf("%q, %v", st.Flash, err)
	}
}

func TestOutlineCheck_AgentStartsTheReader(t *testing.T) {
	c, st, r := checkedReview(t)
	c.OutlineReader = nil
	st = batch(t, c, st, planEdited) // nothing runs
	n := len(st.Comments)
	st, err := c.CheckOutline(st, regionCtx("x", nil))
	if err != nil || len(st.Comments) != n+1 || st.Comments[n].Request != csv.RequestOutlineCheck {
		t.Fatalf("the agent is not asked: %v", err)
	}
	if st, err = c.CheckOutline(st, regionCtx("x", nil)); err != nil || len(st.Comments) != n+1 {
		t.Fatalf("asked twice: %v", err)
	}
	if res := outlineRes(t, st); res.Status != checks.StatusRunning {
		t.Errorf("while the agent has it: %s", res.Status)
	}
	task, err := os.ReadFile(outlineQuestionPath(c.CSVPath, loadOutlineChecks(c.CSVPath, "plan.md").Ask))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Comments[n].Body, outlineQuestionPath(c.CSVPath, loadOutlineChecks(c.CSVPath, "plan.md").Ask)) || !strings.Contains(string(task), "Then mail waits.") {
		t.Errorf("the request:\n%s", st.Comments[n].Body)
	}
	if _, err := AnswerOutline(c.CSVPath, "plan.md", "yes to all"); err == nil {
		t.Error("an answer of another shape is taken")
	}
	if _, err := AnswerOutline(c.CSVPath, "other.md", r.answer(string(task))); err == nil {
		t.Error("an answer for another document is taken")
	}
	if k, err := AnswerOutline(c.CSVPath, "plan.md", r.answer(string(task))); err != nil || k != 2 {
		t.Fatalf("%d lines, %v", k, err)
	}
	st = agentDone(t, c, st)
	if res := outlineRes(t, st); len(res.Findings) != 1 || st.OutlineCheck.Marks[17].By != readByAgent {
		t.Errorf("%+v, read by %q", res, st.OutlineCheck.Marks[17].By)
	}
	if d := outlineRes(t, st).Description; !strings.Contains(d, "your agent did") || !strings.Contains(st.OutlineCheck.text(), "Your agent started the reader.") {
		t.Errorf("the page does not say who started the reader: %q", d)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(c.CSVPath), "outline-question-*")); len(left) != 0 {
		t.Errorf("the question is left: %v", left)
	}
}

// A review of a folder shows the check too, for a document that no rule is for.
func TestOutlineCheck_InAFolder(t *testing.T) {
	c, st, _ := checkedReview(t)
	st = batch(t, c, st, planEdited)
	if err := os.WriteFile(filepath.Join(c.RepoPath, "other.md"), []byte("# Other\n\n## One\n\n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.SingleFile = ""
	st, err := c.selectFile(remount(t, c, st), "other.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.checkResult(OutlineCheckID); ok {
		t.Error("a document with no line has the check")
	}
	st.ShowLibrary, st.LibraryTab = true, libTabChecks
	c.reapplyChecks(&st)
	if _, f, ok := st.findingIn("plan.md", OutlineCheckID, 0); !ok || !strings.Contains(f.Message, "MISSING") {
		t.Errorf("the Checks page does not have it: %+v", st.ReviewChecks)
	}
}

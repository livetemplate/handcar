package review

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/plain"
)

const claimsDoc = `# Plan

The queue holds 500 mails.

## Costs

It costs 40 dollars. A server
costs 9 dollars a month.

## Risks

It costs 50 dollars at most.
`

// claimsAnswer is the answer to a question about a document, with the rows that are
// in it.
func claimsAnswer(task string) string {
	var rows []plain.Claim
	for _, r := range []plain.Claim{
		{Quote: "holds 500 mails", Problems: []string{plain.NoSource}, Why: "Who counted them?"},
		{Quote: "server costs 9 dollars", Source: "the price list", Compared: "40 dollars"},
		{Quote: "It costs 40 dollars", Problems: []string{plain.Disagrees}, Other: "costs 50 dollars"},
	} {
		if strings.Contains(strings.Join(strings.Fields(task), " "), r.Quote) {
			rows = append(rows, r)
		}
	}
	b, _ := json.Marshal(append([]plain.Claim{}, rows...))
	return fmt.Sprintf(`{"check":%q,"skipped":[],"rows":%s}`, taskCheck.FindStringSubmatch(task)[1], b)
}

type claimsReader struct{ scriptReader }

func (r *claimsReader) Read(ctx context.Context, task string) (string, error) {
	if answer, err := r.scriptReader.Read(ctx, task); err != nil || r.raw != "" {
		return answer, err
	}
	return claimsAnswer(task), nil
}

func claimsReview(t *testing.T) (*HandcarController, HandcarState, *claimsReader) {
	t.Helper()
	c, st := outlineReview(t, claimsDoc)
	c.AgentMode = true
	r := &claimsReader{}
	c.Reader = r
	c.UIPrefsPath = filepath.Join(t.TempDir(), "ui-prefs.json")
	st, err := c.SetMarkdownView(remount(t, c, st), regionCtx("x", map[string]any{"view": "claims"}))
	if err != nil || !st.ShowClaims() || st.ShowOutline() || st.ClaimsPanel() == nil {
		t.Fatalf("the view does not open: %v", err)
	}
	return c, st, r
}

// list presses the button and does what the worker does then.
func list(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
	t.Helper()
	st, err := c.ListClaims(st, regionCtx("x", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.readClaims(context.Background(), "plan.md", c.readers.asked(claimsKey("plan.md"))); err != nil {
		t.Fatal(err)
	}
	return remount(t, c, st)
}

// edited is a batch that changes the text, and what the worker does at its end.
func edited(t *testing.T, c *HandcarController, st HandcarState, doc string) HandcarState {
	t.Helper()
	writePlan(t, c, doc)
	c.readers.quiet.Store(true)
	if err := c.readClaims(context.Background(), "plan.md", false); err != nil {
		t.Fatal(err)
	}
	return remount(t, c, st)
}

func claimRows(st HandcarState) string {
	var b strings.Builder
	v := st.ClaimsPanel()
	for _, r := range append(append([]ClaimRow{}, v.Bad...), v.Fine...) {
		fmt.Fprintf(&b, "%d:%d-%d:%d %s %v in %s", r.At.Line, r.At.FromCol, r.At.EndLine, r.At.ToCol, r.Quote, r.Problems, r.Section)
		if r.Else.Line > 0 {
			fmt.Fprintf(&b, " / %d in %s", r.Else.Line, r.ElseIn)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func claimsRes(t *testing.T, st HandcarState) checks.Result {
	t.Helper()
	r, ok := st.checkResult(ClaimsCheckID)
	if !ok {
		t.Fatal("the check is not there")
	}
	return r
}

func TestClaims_StartsOnlyWhenAsked(t *testing.T) {
	c, st, r := claimsReview(t)
	st = edited(t, c, st, claimsDoc+"\nMore.\n")
	if _, ok := st.checkResult(ClaimsCheckID); ok || len(r.asked()) != 0 {
		t.Fatalf("%d readers before anyone asked", len(r.asked()))
	}
	if v := st.ClaimsPanel(); !v.CanList() || v.ListLabel() != "List the claims" || !strings.Contains(v.Text(), "your Claude Code account") {
		t.Errorf("before: %q, %q", v.ListLabel(), v.Text())
	}
	st = list(t, c, st)
	want := "7:0-7:19 It costs 40 dollars [disagrees] in Costs / 12 in Risks\n3:10-3:25 holds 500 mails [no source] in Plan\n7:23-8:15 server costs 9 dollars [] in Costs\n"
	if got := claimRows(st); got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
	if res := claimsRes(t, st); res.Status != checks.StatusFail || len(res.Findings) != 2 {
		t.Errorf("the check: %+v", res)
	}
	if v := st.ClaimsPanel(); v.CanList() || v.Text() != "3 claims found, 2 with a problem. The reader can miss some." {
		t.Errorf("after: %q", v.Text())
	}
}

func TestClaims_OnlyWhenTheTextChanged(t *testing.T) {
	c, st, r := claimsReview(t)
	st = list(t, c, st)
	if st = edited(t, c, st, claimsDoc); len(r.asked()) != 1 {
		t.Fatalf("%d readings of one text", len(r.asked()))
	}
	st = edited(t, c, st, strings.Replace(claimsDoc, "500 mails", "600 mails", 1))
	if got := claimRows(st); len(r.asked()) != 2 || strings.Contains(got, "mails") {
		t.Errorf("%d readings:\n%s", len(r.asked()), got)
	}
	// A guest starts nothing, and so does a check that is off.
	if _, err := c.ToggleCheckEnabled(st, regionCtx("x", map[string]any{"id": ClaimsCheckID})); err != nil {
		t.Fatal(err)
	}
	if edited(t, c, st, claimsDoc+"\nMore.\n"); len(r.asked()) != 2 {
		t.Error("a check that is off starts a reader")
	}
}

func TestClaims_Stop(t *testing.T) {
	c, st, r := claimsReview(t)
	st = list(t, c, st)
	st, err := c.StopClaims(st, regionCtx("x", nil))
	if err != nil {
		t.Fatal(err)
	}
	st = edited(t, c, st, claimsDoc+"\nMore.\n")
	v := st.ClaimsPanel()
	if len(r.asked()) != 1 || v.Count() != 3 || v.On || !v.Behind || v.ListLabel() != "Read it again" {
		t.Errorf("%d readings, %+v", len(r.asked()), v)
	}
	if st = list(t, c, st); len(r.asked()) != 2 || !st.ClaimsPanel().On {
		t.Error("the button does not start it again")
	}
}

func TestClaims_SaysItIsBehind(t *testing.T) {
	c, st, r := claimsReview(t)
	st = list(t, c, st)
	writePlan(t, c, strings.Replace(claimsDoc, "500 mails", "600 mails", 1)) // the reader did not look yet
	st = remount(t, c, st)
	v := st.ClaimsPanel()
	if !v.Behind || !strings.Contains(v.Text(), "The text changed after this list.") || len(v.Bad) != 1 || len(v.Fine) != 2 || !v.Fine[0].Gone() {
		t.Errorf("%q\n%s", v.Text(), claimRows(st))
	}
	if len(claimsRes(t, st).Findings) != 1 {
		t.Error("a sentence that is not there any more has a finding")
	}
	// What failed is said, and is not asked again by itself.
	r.err = fmt.Errorf("no credits left")
	c.readers.quiet.Store(true)
	for range 2 {
		_ = c.readClaims(context.Background(), "plan.md", false)
	}
	st = remount(t, c, st)
	if v := st.ClaimsPanel(); len(r.asked()) != 2 || !strings.Contains(v.Text(), "no credits left") || !v.CanList() || v.Count() != 3 {
		t.Errorf("%d readings, %q", len(r.asked()), v.Text())
	}
}

func TestClaims_SendsNothing(t *testing.T) {
	c, st, _ := claimsReview(t)
	st = list(t, c, st)
	c.Reader = nil
	c.readerTick(false, true)
	c.readerTick(true, true)
	edited(t, c, st, claimsDoc+"\nMore.\n")
	if n := len(c.loadCommentsFromDisk()); n != 0 {
		t.Errorf("%d comments", n)
	}
}

func TestClaims_AskedTwiceForAnAnswer(t *testing.T) {
	c, st, r := claimsReview(t)
	r.raw = "They are all fine."
	st, err := c.ListClaims(st, regionCtx("x", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.readClaims(context.Background(), "plan.md", true); err == nil || len(r.asked()) != 2 {
		t.Fatalf("asked %d times, %v", len(r.asked()), err)
	}
	if v := remount(t, c, st).ClaimsPanel(); v.Read || !strings.HasPrefix(v.Text(), "The claims are not listed:") {
		t.Errorf("%q", v.Text())
	}
}

func TestClaims_IgnoreEndsWithAChange(t *testing.T) {
	c, st, _ := claimsReview(t)
	st = list(t, c, st)
	st, err := c.DismissFinding(st, regionCtx("x", map[string]any{"id": ClaimsCheckID, "index": st.ClaimsPanel().Bad[0].Index}))
	if err != nil {
		t.Fatal(err)
	}
	v := st.ClaimsPanel()
	if len(v.Bad) != 1 || v.Bad[0].Quote != "holds 500 mails" || len(claimsRes(t, st).Findings) != 1 {
		t.Fatalf("ignored:\n%s", claimRows(st))
	}
	// What is left is still the one that its buttons are for.
	if _, f, ok := st.findingIn("plan.md", ClaimsCheckID, v.Bad[0].Index); !ok || f.Key != v.Bad[0].Key {
		t.Errorf("the buttons are for %q", f.Match)
	}
	st = edited(t, c, st, strings.Replace(claimsDoc, "500 mails", "600 mails", 1))
	if len(st.ClaimsPanel().Bad) != 0 {
		t.Error("another sentence changed, and it is back")
	}
	st = edited(t, c, st, strings.Replace(claimsDoc, "40 dollars. A", "40 dollars now. A", 1))
	if len(st.ClaimsPanel().Bad) != 2 {
		t.Errorf("the sentence changed, and it is still ignored:\n%s", claimRows(st))
	}
}

func TestClaims_CommentAndQueue(t *testing.T) {
	c, st, _ := claimsReview(t)
	st = list(t, c, st)
	row := st.ClaimsPanel().Fine[0] // its words are on two lines
	st, err := c.CommentOnClaim(st, regionCtx("x", map[string]any{"claim": row.Key}))
	if err != nil || !st.ClaimComposing() || !st.ClaimsPanel().Fine[0].Composing {
		t.Fatalf("no box: %v", err)
	}
	if st, err = c.AddComment(st, regionCtx("x", map[string]any{"body": "Which list?"})); err != nil {
		t.Fatal(err)
	}
	cm := st.Comments[0]
	if cm.Kind != commentKindText || cm.FromLine != 7 || cm.ToLine != 8 || cm.FromCol != 23 || cm.ToCol != 15 || cm.Snippet() != "server\ncosts 9 dollars" {
		t.Errorf("the comment: %+v, %q", cm, cm.Snippet())
	}
	if !st.ShowClaims() || st.ClaimsPanel().Fine[0].Comments != 1 {
		t.Error("the row does not count its comment")
	}
	if st, err = c.QueueFinding(st, regionCtx("x", map[string]any{"id": ClaimsCheckID, "index": st.ClaimsPanel().Bad[0].Index})); err != nil || !st.ClaimsPanel().Bad[0].Queued {
		t.Fatalf("not queued: %v", err)
	}
	if cm := st.Comments[1]; cm.Check != ClaimsCheckID || !strings.Contains(cm.Body, "“It costs 40 dollars”: disagrees. The other place: “costs 50 dollars”") {
		t.Errorf("%q", cm.Body)
	}
	if st, err = c.ReadClaim(st, regionCtx("x", map[string]any{"claim": st.ClaimsPanel().Bad[0].Key, "place": "other"})); err != nil || st.ShowClaims() || st.ScrollToReadKey != markdownBlockKey(12, 12) {
		t.Errorf("the other place: %q, %v", st.ScrollToReadKey, err)
	}
}

func TestClaims_AgentStartsTheReader(t *testing.T) {
	c, st, _ := claimsReview(t)
	c.Reader = nil
	press := func() {
		t.Helper()
		var err error
		if st, err = c.ListClaims(st, regionCtx("x", nil)); err != nil {
			t.Fatal(err)
		}
	}
	press()
	press()
	if len(st.Comments) != 1 || st.Comments[0].Request != csv.RequestClaims || st.ClaimsPanel().Text() != "Your agent has the request to start a reader." {
		t.Fatalf("%d requests, %q", len(st.Comments), st.ClaimsPanel().Text())
	}
	ask := readerQuestionPath(c.CSVPath, loadClaims(c.CSVPath)["plan.md"].Ask)
	task, err := os.ReadFile(ask)
	if err != nil || !strings.Contains(st.Comments[0].Body, ask) || !strings.Contains(st.Comments[0].Body, "handcar claims --out") {
		t.Fatalf("%v\n%s", err, st.Comments[0].Body)
	}
	if _, err := AnswerClaims(c.CSVPath, "plan.md", claimsDoc, "yes"); err == nil {
		t.Error("an answer of another shape is taken")
	}
	if _, err := AnswerClaims(c.CSVPath, "other.md", claimsDoc, claimsAnswer(string(task))); err == nil {
		t.Error("an answer for another document is taken")
	}
	if n, err := AnswerClaims(c.CSVPath, "plan.md", claimsDoc, claimsAnswer(string(task))); err != nil || n != 3 {
		t.Fatalf("%d claims, %v", n, err)
	}
	st = agentDone(t, c, st)
	if v := st.ClaimsPanel(); v.Count() != 3 || v.CanList() || !strings.Contains(v.Text(), "Your agent started the reader.") {
		t.Errorf("%q", v.Text())
	}
	if _, err := os.Stat(ask); err == nil {
		t.Error("the question is left")
	}
	// Nothing runs by itself: each new text needs a press.
	st = edited(t, c, st, claimsDoc+"\nMore.\n")
	if v := st.ClaimsPanel(); len(st.Comments) != 1 || v.ListLabel() != "Read it again" || !v.CanList() {
		t.Errorf("after a change: %d comments, %q", len(st.Comments), v.ListLabel())
	}
	if press(); len(st.Comments) != 2 {
		t.Error("a press does not ask again")
	}
}

func TestClaims_InAFolder(t *testing.T) {
	c, st, _ := claimsReview(t)
	st = list(t, c, st)
	if err := os.WriteFile(filepath.Join(c.RepoPath, "other.md"), []byte("# Other\n\n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.SingleFile = ""
	st, err := c.selectFile(remount(t, c, st), "other.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.checkResult(ClaimsCheckID); ok || st.ClaimsKnown != nil {
		t.Error("a document that nobody asked about has the check")
	}
	st.ShowLibrary, st.LibraryTab = true, libTabChecks
	c.reapplyChecks(&st)
	if _, _, ok := st.findingIn("plan.md", ClaimsCheckID, 0); !ok {
		t.Errorf("the Checks page does not have it: %+v", st.ReviewChecks)
	}
}

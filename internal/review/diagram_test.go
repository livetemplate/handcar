package review

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/livetemplate/handcar/csv"
)

const diagramDoc = "# System\n\n```mermaid\ngraph TD\n  Web --> DB[(Database)]\n  Web --> Queue\n```\n\nText.\n"

func diagramReview(t *testing.T) (*HandcarController, HandcarState) {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".handcar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "system.md"), []byte(diagramDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &HandcarController{RepoPath: repo, NoGit: true, SingleFile: "system.md", CSVPath: filepath.Join(repo, ".handcar", CommentsFileName)}
	c.CSVWriter = csv.NewWriter(c.CSVPath)
	st, err := c.Mount(HandcarState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, st
}

func tapPart(t *testing.T, c *HandcarController, st HandcarState, from, to int, text string) HandcarState {
	t.Helper()
	st, err := c.SelectDiagramPart(st, regionCtx("selectDiagramPart", map[string]any{"from": from, "to": to, "text": text}))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func save(t *testing.T, c *HandcarController, st HandcarState, body string) HandcarState {
	t.Helper()
	st, err := c.AddComment(st, regionCtx("addComment", map[string]any{"body": body}))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Each part holds its own conversation, and the diagram as a whole one more.
func TestDiagram_OneThreadPerPart(t *testing.T) {
	c, st := diagramReview(t)
	key := markdownBlockKey(4, 6)
	if got := st.DiagramMarks(); len(got) != 1 || got[key] != "[]" {
		t.Fatalf("marks before a comment: %v", got)
	}
	st = tapPart(t, c, st, 5, 5, "Database")
	if st.DiagramPicked() != "Database" || st.SelectionLabel() != "L5" {
		t.Errorf("picked %q at %s", st.DiagramPicked(), st.SelectionLabel())
	}
	st = save(t, c, st, "which one?")
	if got := st.DiagramMarks()[key]; got != `["Database"]` || st.DiagramPicked() != "" {
		t.Errorf("marks %s, picked %q after saving", got, st.DiagramPicked())
	}
	agent, err := LoadComments(c.CSVPath, false)
	if err != nil || len(agent) != 1 || agent[0].Text != "Database" || agent[0].Kind != "text" || agent[0].FromLine != 5 || agent[0].ToLine != 5 {
		t.Fatalf("the agent reads %+v (%v)", agent, err)
	}

	// The next part of the diagram, on the same line, gets its own.
	st = tapPart(t, c, st, 5, 5, "Web → Database")
	if st.ReplyingID != "" || st.SelectionText != "Web → Database" {
		t.Fatalf("a tap on another part: replying to %q, selected %q", st.ReplyingID, st.SelectionText)
	}
	st = save(t, c, st, "sync or async?")
	// The first one again opens its thread.
	st = tapPart(t, c, st, 5, 5, "Database")
	if st.ReplyingID != st.Comments[0].ID || st.SelectionAnchor != 0 {
		t.Errorf("a second tap on a part: replying to %q, selection %d", st.ReplyingID, st.SelectionAnchor)
	}
	// The background is the whole diagram, not one of its parts.
	if st, err = c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 4, "to": 6})); err != nil {
		t.Fatal(err)
	}
	if st.SelectionAnchor != 4 || st.SelectionEnd != 6 {
		t.Errorf("a tap beside the parts selects %d-%d", st.SelectionAnchor, st.SelectionEnd)
	}

	// A resolved comment leaves no mark, and its part takes a new comment.
	st.Comments[0].Resolved = true
	if got := st.DiagramMarks()[key]; got != `["Web → Database"]` {
		t.Errorf("marks %s after resolving the first", got)
	}
	if st = tapPart(t, c, st, 5, 5, "Database"); st.SelectionText != "Database" {
		t.Error("a part with a resolved comment takes no new one")
	}
}

// The comment stays on the line that draws its part when lines move.
func TestDiagram_CommentFollowsItsLine(t *testing.T) {
	c, st := diagramReview(t)
	st = save(t, c, tapPart(t, c, st, 5, 5, "Database"), "which one?")
	moved := "# System\n\nNew text.\n\n```mermaid\ngraph TD\n  Web --> Queue\n  Web --> DB[(Database)]\n```\n\nText.\n"
	if err := os.WriteFile(filepath.Join(c.RepoPath, "system.md"), []byte(moved), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := c.Mount(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cm := st.Comments[0]; cm.FromLine != 8 || cm.AnchorOutdated() {
		t.Errorf("the comment is at %d (%s), want 8", cm.FromLine, cm.AnchorStatus)
	}
	if got := st.DiagramMarks()[markdownBlockKey(6, 8)]; got != `["Database"]` {
		t.Errorf("marks after the move: %v", st.DiagramMarks())
	}
}

func TestDiagram_RefusesABadPart(t *testing.T) {
	c, st := diagramReview(t)
	for _, d := range []map[string]any{{"from": 0, "to": 5, "text": "x"}, {"from": 5, "to": 4, "text": "x"}, {"from": 5, "to": 5}} {
		if _, err := c.SelectDiagramPart(st, regionCtx("selectDiagramPart", d)); err == nil {
			t.Errorf("%v was taken", d)
		}
	}
}

func editBody(t *testing.T, c *HandcarController, st HandcarState, id, body string) HandcarState {
	t.Helper()
	st, err := c.EditComment(st, regionCtx("editComment", map[string]any{"id": id}))
	if err != nil {
		t.Fatal(err)
	}
	return save(t, c, st, body)
}

// A comment for the whole diagram, or for other text, does not take the name of
// a part that was picked before it.
func TestDiagram_APickIsForgotten(t *testing.T) {
	for _, lines := range [][2]int{{4, 6}, {9, 9}} {
		c, st := diagramReview(t)
		st = tapPart(t, c, st, 5, 5, "Database")
		st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": lines[0], "to": lines[1]}))
		if err != nil {
			t.Fatal(err)
		}
		if st.DiagramPicked() != "" {
			t.Errorf("%v: %q is still picked", lines, st.DiagramPicked())
		}
		st = save(t, c, st, "other")
		if cm := st.Comments[0]; cm.IsTextLevel() || cm.Snippet() != "" || cm.FromLine != lines[0] || cm.ToLine != lines[1] {
			t.Errorf("%v: saved %+v", lines, cm)
		}
	}
}

func TestDiagram_EditKeepsThePart(t *testing.T) {
	c, st := diagramReview(t)
	st = save(t, c, tapPart(t, c, st, 5, 5, "Database"), "wich one?")
	id := st.Comments[0].ID
	st = editBody(t, c, st, id, "which one?")
	if cm := st.Comments[0]; len(st.Comments) != 1 || cm.Body != "which one?" || cm.Snippet() != "Database" || cm.FromLine != 5 {
		t.Fatalf("after an edit: %+v", st.Comments)
	}
	if got := st.DiagramMarks()[markdownBlockKey(4, 6)]; got != `["Database"]` {
		t.Errorf("marks after an edit: %s", got)
	}

	// Leaving the edit for another part starts there with an empty box.
	st, err := c.EditComment(st, regionCtx("editComment", map[string]any{"id": id}))
	if err != nil {
		t.Fatal(err)
	}
	if st = tapPart(t, c, st, 6, 6, "Queue"); st.DraftBody != "" || st.EditingCommentID != "" {
		t.Errorf("the box on the next part holds %q, editing %q", st.DraftBody, st.EditingCommentID)
	}
}

func TestDiagram_ReanchorToAPart(t *testing.T) {
	c, st := diagramReview(t)
	st = save(t, c, tapPart(t, c, st, 5, 5, "Database"), "which one?")
	st.Comments[0].AnchorStatus = anchorOutdated
	st, err := c.ReanchorComment(st, regionCtx("reanchorComment", map[string]any{"id": st.Comments[0].ID}))
	if err != nil {
		t.Fatal(err)
	}
	st = save(t, c, tapPart(t, c, st, 6, 6, "Queue"), "which one?")
	if cm := st.Comments[0]; len(st.Comments) != 1 || cm.Snippet() != "Queue" || cm.FromLine != 6 || cm.AnchorOutdated() {
		t.Errorf("after a move: %+v", st.Comments)
	}
	if st.SelectionText != "" {
		t.Errorf("the name %q stays behind", st.SelectionText)
	}
}

// A label selected with the mouse is a comment on the whole diagram's lines. Its
// part, which is marked, opens it. A tap beside the parts is for the whole
// diagram, and so is not about that label.
func TestDiagram_ASelectedLabelIsItsPart(t *testing.T) {
	c, st := diagramReview(t)
	st, err := c.SelectText(st, regionCtx("selectText", map[string]any{"fromLine": 4, "toLine": 6, "text": "Database"}))
	if err != nil {
		t.Fatal(err)
	}
	st = save(t, c, st, "which one?")
	if got := tapPart(t, c, st, 5, 5, "Database"); got.ReplyingID != st.Comments[0].ID {
		t.Errorf("a tap on the part replies to %q", got.ReplyingID)
	}
	got, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 4, "to": 6}))
	if err != nil || got.ReplyingID != "" || !got.DiagramWhole() {
		t.Errorf("a tap beside the parts replies to %q (%v)", got.ReplyingID, err)
	}
}

// The same for a phrase in a line of code: a click on another line is a comment
// on that line, and an edit keeps the phrase.
func TestPhrase_LinesAndEdits(t *testing.T) {
	c, st := diagramReview(t)
	phrase := func(st HandcarState) HandcarState {
		st, err := c.SelectText(st, regionCtx("selectText", map[string]any{"fromLine": 9, "toLine": 9, "fromCol": 0, "toCol": 4, "text": "Text"}))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st, err := c.SelectLine(phrase(st), regionCtx("selectLine", map[string]any{"line": 1, "side": "new"}))
	if err != nil {
		t.Fatal(err)
	}
	if st.SelectionAnchor != 1 || st.SelectionEnd != 1 || st.CommentMode != "" || st.SelectionText != "" {
		t.Errorf("a line after a phrase: %d-%d %q %q", st.SelectionAnchor, st.SelectionEnd, st.CommentMode, st.SelectionText)
	}
	st = save(t, c, phrase(st), "a")
	st = editBody(t, c, st, st.Comments[0].ID, "b")
	if cm := st.Comments[0]; cm.Snippet() != "Text" || cm.FromCol != 0 || cm.ToCol != 4 || cm.Body != "b" {
		t.Errorf("after an edit: %+v", cm)
	}
}

// The box of a part offers the whole diagram, and what was typed goes along,
// also into the thread that the diagram already has.
func TestDiagram_WholeOffer(t *testing.T) {
	c, st := diagramReview(t)
	whole := func(st HandcarState) HandcarState {
		t.Helper()
		o := st.DiagramOffer()
		if o == nil || o.From != 4 || o.To != 6 || st.DiagramWhole() {
			t.Fatalf("the box of a part offers %+v", o)
		}
		st.DraftBody = "too much"
		st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": o.From, "to": o.To}))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st.DiagramOffer() != nil || st.DiagramWhole() {
		t.Error("no box is open")
	}
	st = whole(tapPart(t, c, st, 5, 5, "Database"))
	if !st.DiagramWhole() || st.DiagramOffer() != nil || st.DraftBody != "too much" {
		t.Errorf("whole %v, offer %v, typed %q", st.DiagramWhole(), st.DiagramOffer(), st.DraftBody)
	}
	st = save(t, c, st, "too much")
	if cm := st.Comments[0]; cm.FromLine != 4 || cm.ToLine != 6 || cm.IsTextLevel() {
		t.Errorf("saved as %+v", cm)
	}
	st = whole(tapPart(t, c, st, 5, 5, "Database"))
	if st.ReplyingID != st.Comments[0].ID || st.ReplyDraft != "too much" || st.DraftBody != "" {
		t.Errorf("replying to %q with %q, draft %q", st.ReplyingID, st.ReplyDraft, st.DraftBody)
	}
	// Text beside the diagram offers nothing.
	if st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 9, "to": 9})); err != nil || st.DiagramWhole() || st.DiagramOffer() != nil {
		t.Errorf("a paragraph: whole %v, offer %v (%v)", st.DiagramWhole(), st.DiagramOffer(), err)
	}
}

// What was typed about a part goes to the whole diagram only, not into the
// thread of a paragraph that is tapped next.
func TestDiagram_TypedTextStaysOutOfOtherThreads(t *testing.T) {
	c, st := diagramReview(t)
	pick := func(st HandcarState, from, to int) HandcarState {
		t.Helper()
		st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": from, "to": to}))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st = save(t, c, pick(st, 9, 9), "on the text")
	st = tapPart(t, c, st, 5, 5, "Database")
	st.DraftBody = "about the database"
	if st = pick(st, 9, 9); st.ReplyingID != st.Comments[0].ID || st.ReplyDraft != "" {
		t.Errorf("replying to %q with %q", st.ReplyingID, st.ReplyDraft)
	}
}

// A comment that lost its place goes where the reviewer taps: also on a line or
// a block that has a comment, and with the name of a part only when it is on it.
func TestDiagram_ReanchorTakesTheLastPick(t *testing.T) {
	block := func(c *HandcarController, st HandcarState, from, to int) (HandcarState, error) {
		return c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": from, "to": to}))
	}
	for name, tc := range map[string]struct {
		last     func(*HandcarController, HandcarState) (HandcarState, error)
		from, to int
		phrase   string
		whole    bool
	}{
		"a paragraph":       {func(c *HandcarController, st HandcarState) (HandcarState, error) { return block(c, st, 9, 9) }, 9, 9, "", false},
		"the whole diagram": {func(c *HandcarController, st HandcarState) (HandcarState, error) { return block(c, st, 4, 6) }, 4, 6, "", true},
		"a line": {func(c *HandcarController, st HandcarState) (HandcarState, error) {
			return c.SelectLine(st, regionCtx("selectLine", map[string]any{"line": 9, "side": "new"}))
		}, 9, 9, "", false},
		"an arrow on the same line": {func(c *HandcarController, st HandcarState) (HandcarState, error) {
			return c.SelectDiagramPart(st, regionCtx("selectDiagramPart", map[string]any{"from": 6, "to": 6, "text": "Web → Queue"}))
		}, 6, 6, "Web → Queue", false},
		"a part with no line": {func(c *HandcarController, st HandcarState) (HandcarState, error) {
			return c.SelectDiagramPart(st, regionCtx("selectDiagramPart", map[string]any{"from": 4, "to": 6, "text": "Web"}))
		}, 4, 6, "Web", false},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := diagramReview(t)
			for _, at := range [][2]int{{1, 1}, {9, 9}} {
				st, _ = block(c, st, at[0], at[1])
				st = save(t, c, st, "x")
			}
			st = save(t, c, tapPart(t, c, st, 6, 6, "Queue"), "on the queue")
			id := st.Comments[0].ID
			st.Comments[0].AnchorStatus = anchorOutdated
			st, err := c.ReanchorComment(st, regionCtx("reanchorComment", map[string]any{"id": id}))
			if err != nil {
				t.Fatal(err)
			}
			if st, err = tc.last(c, tapPart(t, c, st, 5, 5, "Database")); err != nil {
				t.Fatal(err)
			}
			if st.ReplyingID != "" || st.DiagramWhole() != tc.whole {
				t.Errorf("replying to %q, whole diagram %v", st.ReplyingID, st.DiagramWhole())
			}
			st = save(t, c, st, "x")
			if cm := st.Comments[0]; cm.ID != id || cm.FromLine != tc.from || cm.ToLine != tc.to || cm.Snippet() != tc.phrase || cm.AnchorOutdated() || len(st.Comments) != 3 {
				t.Errorf("moved to %d-%d %q (%s)", cm.FromLine, cm.ToLine, cm.Snippet(), cm.AnchorStatus)
			}
		})
	}
}

// Two diagrams can each have a part with the same name: one of them is picked.
func TestDiagram_PickedInOneDiagram(t *testing.T) {
	c, _ := diagramReview(t)
	two := diagramDoc + "\n```mermaid\ngraph TD\n  Web --> DB[(Database)]\n```\n"
	if err := os.WriteFile(filepath.Join(c.RepoPath, "system.md"), []byte(two), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := c.Mount(HandcarState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.DiagramPickedIn(); len(st.DiagramMarks()) != 2 || got != "" {
		t.Errorf("before a tap: %q, %v", got, st.DiagramMarks())
	}
	if st = tapPart(t, c, st, 13, 13, "Database"); st.DiagramPickedIn() != markdownBlockKey(12, 13) {
		t.Errorf("picked in %q", st.DiagramPickedIn())
	}
}

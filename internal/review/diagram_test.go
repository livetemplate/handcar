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

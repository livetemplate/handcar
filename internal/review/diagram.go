package review

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/livetemplate/livetemplate"
)

// A comment on one part of a mermaid diagram (a box, an arrow, a group, a
// message) is a phrase comment, kind=text, whose phrase is the part's name:
// "Database", "Web → Database: reads". Its lines are the one that draws the
// part, or all of the diagram's when the page cannot tell which one it is
// (handlers/src/diagram.ts). So the agent, the queue and re-anchoring treat it
// as any phrase commented on in the Preview. Nothing marks it as a diagram's:
// that follows from the block it stands in.

// SelectDiagramPart is a tap on a part. Like a block, a part is one
// conversation: with an open comment on it, the tap opens that thread.
func (c *HandcarController) SelectDiagramPart(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	from, to, text := ctx.GetInt("from"), ctx.GetInt("to"), ctx.GetString("text")
	if from <= 0 || to < from || text == "" {
		return state, fmt.Errorf("selectDiagramPart: invalid part %q at %d-%d", text, from, to)
	}
	if state.ReanchorCommentID != "" { // the comment moves to this part
		state, err := c.SelectBlock(state, ctx)
		state.SelectionText = text
		return state, err
	}
	for _, cm := range state.FileComments() {
		// On the part's own line, or on the whole diagram: a phrase selected in
		// the drawing has no line of its own.
		here := (cm.ToLine >= from && cm.ToLine <= to) || (cm.FromLine <= from && cm.ToLine >= to)
		if here && cm.Snippet() == text && cm.IsTextLevel() && !cm.Resolved && !cm.AnchorOutdated() {
			openThread(&state, cm.ID)
			for _, b := range state.RenderedMarkdown() {
				if from >= b.StartLine && to <= b.EndLine {
					delete(state.ToggledRows, markdownBlockKey(b.StartLine, b.EndLine))
				}
			}
			return state, nil
		}
	}
	startTextComment(&state, from, to, "new", 0, 0, text)
	return state, nil
}

// inDiagram reports whether lines from..to are of a diagram in the Preview.
func (s HandcarState) inDiagram(from, to int) bool {
	return s.diagramAt(from, to) != [2]int{}
}

func (s HandcarState) diagrams() [][2]int {
	var out [][2]int
	for _, b := range s.RenderedMarkdown() {
		if b.IsDiagram() {
			out = append(out, [2]int{b.StartLine, b.EndLine})
		}
	}
	return out
}

// DiagramMarks is, by block key, the names of the parts that have an open
// comment, as a JSON list: the page marks them on the drawing. A diagram with
// none has "[]", so that the last mark goes when its comment is resolved.
func (s HandcarState) DiagramMarks() map[string]string {
	diagrams := s.diagrams()
	if len(diagrams) == 0 {
		return nil
	}
	comments := s.FileComments()
	out := make(map[string]string, len(diagrams))
	for _, d := range diagrams {
		names := []string{}
		for _, cm := range comments {
			if cm.IsTextLevel() && cm.ToLine >= d[0] && cm.ToLine <= d[1] && !cm.Resolved && !cm.AnchorOutdated() && !slices.Contains(names, cm.Snippet()) {
				names = append(names, cm.Snippet())
			}
		}
		b, _ := json.Marshal(names)
		out[markdownBlockKey(d[0], d[1])] = string(b)
	}
	return out
}

// diagramAt is the diagram in the Preview that lines from..to are of, or zeros.
func (s HandcarState) diagramAt(from, to int) (d [2]int) {
	if i := slices.IndexFunc(s.diagrams(), func(d [2]int) bool { return from >= d[0] && to <= d[1] }); from > 0 && i >= 0 {
		d = s.diagrams()[i]
	}
	return d
}

// DiagramOffer is what the box of a new comment on a part offers: the whole
// diagram instead. It is a tap beside the parts, said in words.
type DiagramOffer struct{ From, To int }

// DiagramOffer is nil when the box is not for a new comment on a part.
func (s HandcarState) DiagramOffer() *DiagramOffer {
	if s.DiagramPicked() == "" || s.EditingCommentID != "" {
		return nil
	}
	d := s.diagramAt(s.SelectionAnchor, s.SelectionEnd)
	return &DiagramOffer{From: d[0], To: d[1]}
}

// DiagramWhole reports whether the open box is for all of a diagram.
func (s HandcarState) DiagramWhole() bool {
	return s.CommentMode == "" && s.SelectionText == "" && s.SelectionAnchor > 0 && s.ShowRenderedMarkdown() &&
		s.diagramAt(s.SelectionAnchor, s.SelectionEnd) == [2]int{s.SelectionAnchor, s.SelectionEnd}
}

// DiagramPickedIn is the block key of the diagram that DiagramPicked is in:
// another diagram on the page can have a part with the same name.
func (s HandcarState) DiagramPickedIn() string {
	if s.DiagramPicked() == "" {
		return ""
	}
	d := s.diagramAt(s.SelectionAnchor, s.SelectionEnd)
	return markdownBlockKey(d[0], d[1])
}

// DiagramPicked is the name of the part being commented on, for the same marks.
func (s HandcarState) DiagramPicked() string {
	if s.CommentMode != commentKindText || !s.inDiagram(s.SelectionAnchor, s.SelectionEnd) {
		return ""
	}
	return s.SelectionText
}

package review

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/gitdiff"
)

// A comment on a section of a Markdown document covers a heading and all that
// is under it, subsections too. It is anchored to the heading's line alone, so
// that it follows the section when it moves, whatever changes in its text: a
// comment on every line would be lost when both happen. What the section holds
// now is worked out again whenever the comment is placed (refreshSection).

// commentModeSection is the comment box for a section: SelectionText holds the
// heading. The saved comment is a line comment with Anchor.Section set.
const commentModeSection = "section"

// SectionRef is a section as it was when its comment was last placed.
type SectionRef struct {
	Heading string   `json:"heading"`
	Level   int      `json:"level"`
	Path    []string `json:"path,omitempty"` // the headings it is under, outermost first
	To      int      `json:"to"`             // its last line with text
}

// sectionAt is the section whose heading is on one of the lines from..to of the
// new side, or nil.
func sectionAt(diff *gitdiff.FileDiff, from, to int) *SectionRef {
	if diff == nil {
		return nil
	}
	i := slices.IndexFunc(diff.Headings, func(h gitdiff.Heading) bool { return h.Line >= from && h.Line <= to })
	if i < 0 {
		return nil
	}
	lines := sideContent(diff, "new")
	h := diff.Headings[i]
	end := len(lines)
	for _, next := range diff.Headings[i+1:] {
		if next.Level <= h.Level {
			end = next.Line - 1
			break
		}
	}
	for end > to && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	s := &SectionRef{Heading: h.Text, Level: h.Level, To: max(end, to)}
	level := h.Level
	for k := i - 1; k >= 0 && level > 1; k-- {
		if up := diff.Headings[k]; up.Level < level {
			level = up.Level
			s.Path = append(s.Path, up.Text)
		}
	}
	slices.Reverse(s.Path)
	return s
}

// refreshSection brings a placed section comment up to date with the file, and
// reports whether that changed it. When its heading is no heading anymore, the
// comment is on that line.
func refreshSection(diff *gitdiff.FileDiff, c *Comment) bool {
	if c.Anchor.Section == nil || c.Resolved || c.AnchorOutdated() || diff == nil {
		return false
	}
	now := sectionAt(diff, c.FromLine, c.ToLine)
	if now == nil {
		now = &SectionRef{Heading: c.Anchor.Section.Heading, Level: c.Anchor.Section.Level, To: c.ToLine}
	}
	if reflect.DeepEqual(now, c.Anchor.Section) {
		return false
	}
	c.Anchor.Section = now // a new one: other copies of the comment share the old
	return true
}

// IsSection reports whether the comment is on a whole section.
func (c Comment) IsSection() bool { return c.Anchor.Section != nil }

// headingBlock is the lines of the heading with id in the Preview.
func (s HandcarState) headingBlock(id string) (from, to int, ok bool) {
	if s.CurrentDiff == nil || id == "" {
		return 0, 0, false
	}
	i := slices.IndexFunc(s.CurrentDiff.Headings, func(h gitdiff.Heading) bool { return h.ID == id })
	if i < 0 {
		return 0, 0, false
	}
	line := s.CurrentDiff.Headings[i].Line
	for _, b := range s.RenderedMarkdown() {
		if line >= b.StartLine && line <= b.EndLine {
			return b.StartLine, b.EndLine, true
		}
	}
	return 0, 0, false
}

// SelectSection opens the comment box for a section: from its entry in the
// contents list, or from the box of a comment on its heading. A section is one
// conversation, so with an open comment on it this opens that thread.
func (c *HandcarController) SelectSection(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	id := ctx.GetString("id")
	from, to, ok := state.headingBlock(id)
	if !ok {
		return state, fmt.Errorf("selectSection: no heading %q", id)
	}
	section := sectionAt(state.CurrentDiff, from, to)
	if section == nil {
		return state, fmt.Errorf("selectSection: no section at %d", from)
	}
	state.TOCOpen = false
	closeFullViews(&state)
	clearScrollTargets(&state)
	state.ScrollToHeadingID = id
	delete(state.ToggledRows, markdownBlockKey(from, to))
	if state.ReanchorCommentID == "" {
		for _, cm := range state.FileComments() {
			if cm.IsSection() && cm.ToLine >= from && cm.ToLine <= to && !cm.Resolved && !cm.AnchorOutdated() {
				openThread(&state, cm.ID)
				return state, nil
			}
		}
		if state.EditingCommentID != "" {
			state.EditingCommentID, state.DraftBody = "", ""
		}
	}
	state.ShowMoreShortcuts = false
	state.ReplyingID, state.ReplyDraft = "", ""
	state.CommentMode, state.SelectionText = commentModeSection, section.Heading
	state.SelectionAnchor, state.SelectionEnd, state.SelectionSide = from, to, "new"
	state.SelectionFromCol, state.SelectionToCol = 0, 0
	state.SelectionArea = Area{}
	return state, nil
}

// SelectedSection is the section that the open comment box is for, as the lines
// it covers, or zeros.
func (s HandcarState) selectedSection() (from, to int) {
	if s.CommentMode != commentModeSection || s.SelectionAnchor == 0 {
		return 0, 0
	}
	if sec := sectionAt(s.CurrentDiff, s.SelectionAnchor, s.SelectionEnd); sec != nil {
		return s.SelectionAnchor, sec.To
	}
	return 0, 0
}

// SectionFrom and SectionTo are selectedSection for the template, which marks
// the blocks between them.
func (s HandcarState) SectionFrom() int { from, _ := s.selectedSection(); return from }
func (s HandcarState) SectionTo() int   { _, to := s.selectedSection(); return to }

// SectionOffer is what the box of a comment on a heading offers: the whole
// section instead.
type SectionOffer struct{ ID, Lines string }

// SectionOffer is nil when the box is not for a new comment on a heading.
func (s HandcarState) SectionOffer() *SectionOffer {
	if s.CommentMode != "" || s.SelectionAnchor == 0 || s.EditingCommentID != "" || !s.ShowRenderedMarkdown() {
		return nil
	}
	for _, h := range s.CurrentDiff.Headings {
		if from, to, ok := s.headingBlock(h.ID); ok && from == s.SelectionAnchor && to == s.SelectionEnd {
			return &SectionOffer{ID: h.ID, Lines: lineSpan(from, sectionAt(s.CurrentDiff, from, to).To)}
		}
	}
	return nil
}

// SectionComments counts, by heading id, the open comments on whole sections.
func (s HandcarState) SectionComments() map[string]int {
	var out map[string]int
	for _, cm := range s.FileComments() {
		if !cm.IsSection() || cm.Resolved || cm.AnchorOutdated() {
			continue
		}
		for _, h := range s.CurrentDiff.Headings {
			if h.Line >= cm.FromLine && h.Line <= cm.ToLine {
				if out == nil {
					out = map[string]int{}
				}
				out[h.ID]++
				break
			}
		}
	}
	return out
}

func lineSpan(from, to int) string {
	if from == to {
		return fmt.Sprintf("L%d", from)
	}
	return fmt.Sprintf("L%d-L%d", from, to)
}

package review

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/gitdiff"
)

// A comment on a section of a Markdown document covers a heading and all that
// is under it, subsections too. Its lines are the heading's. It is not placed as
// a line comment is, by the text of its line and of the lines around it: a
// heading such as "Tests" stands in many places, and the lines around one are
// blank. It is placed by what the section is (SectionRef, findSection). In doubt
// it is outdated: the reviewer places it again with one tap, while on a wrong
// section "remove this" would remove the wrong text.

// commentModeSection is the comment box for a section: SelectionText holds the
// heading, SelectionSection the section. The saved comment is a line comment
// with Anchor.Section set.
const commentModeSection = "section"

// SectionRef is a section as it was when its comment was last placed.
type SectionRef struct {
	Heading string   `json:"heading"`
	Level   int      `json:"level"`
	Path    []string `json:"path,omitempty"` // the headings it is under, outermost first
	To      int      `json:"to"`             // its last line with text
	// What finds it again: the headings before and after it, whether another
	// section has the same heading, and a hash of each line of its text.
	Prev  string   `json:"prev,omitempty"`
	Next  string   `json:"next,omitempty"`
	Twins bool     `json:"twins,omitempty"`
	Lines []uint32 `json:"lines,omitempty"`
	// Known is a hash of each heading of the document. When this one is gone, only
	// a heading that is not among them can be its new name: a section that was
	// there before is another one, also when it takes in this one's text.
	Known []uint32 `json:"known,omitempty"`

	from int // its heading's line, in the document it was read from
}

// maxSectionLines bounds what a comment stores of a long section's text.
const maxSectionLines = 80

// sectionsOf is every section of the new side of a document, in order. A
// heading in a quote or a list has none, and neither has one that shares a raw
// HTML block with a heading before it: its text cannot be told apart by lines.
func sectionsOf(diff *gitdiff.FileDiff) []*SectionRef {
	if diff == nil {
		return nil
	}
	var heads []gitdiff.Heading
	for _, h := range diff.Headings {
		if !h.Nested && (len(heads) == 0 || h.Line > heads[len(heads)-1].Line) {
			heads = append(heads, h)
		}
	}
	lines := sideContent(diff, "new")
	count := map[string]int{}
	out := make([]*SectionRef, 0, len(heads))
	for i, h := range heads {
		if h.Line < 1 || h.Line > len(lines) {
			continue
		}
		s := &SectionRef{Heading: h.Text, Level: h.Level, To: len(lines), from: h.Line}
		count[h.Text]++
		for _, next := range heads[i+1:] {
			if next.Level <= h.Level {
				s.To = next.Line - 1
				break
			}
		}
		s.To = min(max(s.To, h.Line), len(lines))
		for s.To > h.Line && strings.TrimSpace(lines[s.To-1]) == "" {
			s.To--
		}
		if i > 0 {
			s.Prev = heads[i-1].Text
		}
		if i+1 < len(heads) {
			s.Next = heads[i+1].Text
		}
		level := h.Level
		for k := i - 1; k >= 0 && level > 1; k-- {
			if heads[k].Level < level {
				level = heads[k].Level
				s.Path = append(s.Path, heads[k].Text)
			}
		}
		slices.Reverse(s.Path)
		for _, l := range lines[h.Line:s.To] {
			if l = normLine(l); l != "" && len(s.Lines) < maxSectionLines {
				s.Lines = append(s.Lines, hash32(l))
			}
		}
		out = append(out, s)
	}
	known := make([]uint32, 0, len(out))
	for _, s := range out {
		if h := hash32(s.Heading); !slices.Contains(known, h) {
			known = append(known, h)
		}
	}
	for _, s := range out {
		s.Twins, s.Known = count[s.Heading] > 1, known
	}
	return out
}

func hash32(s string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return h.Sum32()
}

// sectionAt is the section whose heading is on one of the lines from..to, or nil.
func sectionAt(diff *gitdiff.FileDiff, from, to int) *SectionRef {
	for _, s := range sectionsOf(diff) {
		if s.from >= from && s.from <= to {
			return s
		}
	}
	return nil
}

// alike is how much of the two sections' text is the same, 0 to 1. A section
// inside a larger one is not like it.
func (s *SectionRef) alike(o *SectionRef) float64 {
	most := max(len(s.Lines), len(o.Lines))
	if most == 0 {
		return 0
	}
	have := map[uint32]int{}
	for _, l := range s.Lines {
		have[l]++
	}
	same := 0
	for _, l := range o.Lines {
		if have[l] > 0 {
			have[l]--
			same++
		}
	}
	return float64(same) / float64(most)
}

// findSection finds was in a document that has changed since, or returns nil.
func findSection(all []*SectionRef, was *SectionRef) *SectionRef {
	var same []*SectionRef
	for _, s := range all {
		if s.Heading == was.Heading {
			same = append(same, s)
		}
	}
	at := func(s *SectionRef) bool { return slices.Equal(s.Path, was.Path) }
	if len(same) == 1 && (!was.Twins || at(same[0]) || same[0].alike(was) >= 0.5) {
		return same[0]
	}
	if len(same) > 0 {
		// Several with its name, or one that may be another's: the one in its
		// place, or with its text, when no other is as near.
		return nearest(same, func(s *SectionRef) float64 {
			score := s.alike(was)
			if !at(s) && score < 0.5 {
				return 0
			}
			if at(s) {
				score += 1
			}
			return score
		})
	}
	// No such heading: it has a new one, and its text or its neighbors.
	return nearest(all, func(s *SectionRef) float64 {
		if slices.Contains(was.Known, hash32(s.Heading)) {
			return 0
		}
		if s.Level == was.Level && s.Prev == was.Prev && s.Next == was.Next && s.Prev+s.Next != "" && slices.Equal(s.Path, was.Path) {
			return 2
		}
		if score := s.alike(was); score >= 0.5 {
			return score
		}
		return 0
	})
}

// nearest is the one section with the highest score, or nil when two share it.
func nearest(all []*SectionRef, score func(*SectionRef) float64) *SectionRef {
	var best *SectionRef
	top, tie := 0.0, false
	for _, s := range all {
		switch v := score(s); {
		case v > top:
			best, top, tie = s, v, false
		case v == top && v > 0:
			tie = true
		}
	}
	if tie {
		return nil
	}
	return best
}

// relocateSection is relocate for a comment on a section.
func relocateSection(diff *gitdiff.FileDiff, c *Comment) bool {
	was := c.Anchor.Section
	s := findSection(sectionsOf(diff), was)
	if s == nil {
		changed := c.AnchorStatus != anchorOutdated
		c.AnchorStatus = anchorOutdated
		return changed
	}
	status := c.AnchorStatus
	switch {
	case s.Heading != was.Heading:
		status = anchorEdited
	case s.from != c.FromLine:
		status = anchorMoved
	case status == anchorOutdated:
		status = anchorOK // it is back
	}
	before, beforeStatus, from, to := c.Anchor.JSON(), c.AnchorStatus, c.FromLine, c.ToLine
	c.placeOnSection(diff, s)
	c.AnchorStatus = status
	return c.Anchor.JSON() != before || c.AnchorStatus != beforeStatus || c.FromLine != from || c.ToLine != to
}

// placeOnSection puts the comment on s. The anchor is a new one, and s is never
// written to: other copies of the comment share them.
func (c *Comment) placeOnSection(diff *gitdiff.FileDiff, s *SectionRef) {
	c.FromLine, c.ToLine = s.from, s.from
	c.Anchor = captureAnchor(diff, s.from, s.from, "new")
	c.Anchor.Section = s
}

// IsSection reports whether the comment is on a whole section.
func (c Comment) IsSection() bool { return c.Anchor.Section != nil }

// blockAt is the Preview's block that holds a line.
func (s HandcarState) blockAt(line int) (gitdiff.MarkdownBlock, bool) {
	for _, b := range s.RenderedMarkdown() {
		if line >= b.StartLine && line <= b.EndLine {
			return b, true
		}
	}
	return gitdiff.MarkdownBlock{}, false
}

// SelectSection opens the comment box for the section whose heading is on a
// line: from its entry in the contents list, or from the box of a comment on
// its heading. A section is one conversation, so with an open comment on it
// this opens that thread, with what the reviewer typed so far.
func (c *HandcarController) SelectSection(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.selectSection(state, ctx.GetInt("section")) // not "line": data-line is a row of code to the page
}

func (c *HandcarController) selectSection(state HandcarState, line int) (HandcarState, error) {
	section := sectionAt(state.CurrentDiff, line, line)
	block, ok := state.blockAt(line)
	if section == nil || !ok {
		return state, fmt.Errorf("selectSection: no section at line %d", line)
	}
	state.TOCOpen = false
	closeFullViews(&state)
	clearScrollTargets(&state)
	key := markdownBlockKey(block.StartLine, block.EndLine)
	state.ScrollToReadKey = key
	delete(state.ToggledRows, key)
	if state.ReanchorCommentID == "" {
		if state.EditingCommentID != "" { // that text is not for this section
			state.EditingCommentID, state.DraftBody = "", ""
		}
		for _, cm := range state.FileComments() {
			if cm.IsSection() && cm.FromLine == line && !cm.Resolved && !cm.AnchorOutdated() {
				typed := state.DraftBody
				openThread(&state, cm.ID)
				state.ReplyDraft, state.DraftBody = typed, ""
				return state, nil
			}
		}
	}
	state.ShowMoreShortcuts = false
	if strings.TrimSpace(state.ReplyDraft) == "" { // a reply that is being written stays
		state.ReplyingID, state.ReplyDraft = "", ""
	}
	state.pickSection(section)
	return state, nil
}

func (s *HandcarState) pickSection(section *SectionRef) {
	s.CommentMode, s.SelectionText, s.SelectionSection = commentModeSection, section.Heading, section
	s.SelectionAnchor, s.SelectionEnd, s.SelectionSide = section.from, section.from, "new"
	s.SelectionFromCol, s.SelectionToCol = 0, 0
	s.SelectionArea = Area{}
}

// followSection keeps an open section box on its section when the page loads a
// changed file. When the section is gone, the box is one for the whole file, so
// that what the reviewer typed stays on screen.
func (s *HandcarState) followSection() {
	if s.CommentMode != commentModeSection {
		return
	}
	if s.SelectionSection != nil && s.CurrentDiff != nil {
		if now := findSection(sectionsOf(s.CurrentDiff), s.SelectionSection); now != nil {
			s.pickSection(now)
			return
		}
	}
	dropPhrase(s)
	if s.DraftBody != "" && s.EditingCommentID == "" && s.ReanchorCommentID == "" {
		s.CommentMode = commentKindFile
	}
}

// selectedSection is the lines of the section that the open comment box is for,
// or zeros.
func (s HandcarState) selectedSection() (from, to int) {
	if s.CommentMode != commentModeSection || s.SelectionSection == nil {
		return 0, 0
	}
	return s.SelectionAnchor, s.SelectionSection.To
}

// SectionFrom and SectionTo are selectedSection for the template, which marks
// the blocks between them.
func (s HandcarState) SectionFrom() int { from, _ := s.selectedSection(); return from }
func (s HandcarState) SectionTo() int   { _, to := s.selectedSection(); return to }

// SectionOffer is what the box of a comment on a heading offers: the whole
// section instead.
type SectionOffer struct {
	Line  int
	Lines string
}

// SectionOffer is nil when the box is not for a new comment on a heading.
func (s HandcarState) SectionOffer() *SectionOffer {
	if s.CommentMode != "" || s.SelectionAnchor == 0 || s.EditingCommentID != "" || !s.ShowRenderedMarkdown() {
		return nil
	}
	b, ok := s.blockAt(s.SelectionAnchor)
	if !ok || b.StartLine != s.SelectionAnchor || b.EndLine != s.SelectionEnd {
		return nil
	}
	if sec := sectionAt(s.CurrentDiff, b.StartLine, b.EndLine); sec != nil {
		return &SectionOffer{Line: sec.from, Lines: lineSpan(sec.from, sec.To)}
	}
	return nil
}

// ContentsEntry is one heading in the contents list.
type ContentsEntry struct {
	ID, Text string
	// Key is its place in the list, so that a row changes its text and never moves:
	// livetemplate (#622) keeps the old order of a list that is reordered and gains
	// or loses a row in one update.
	Key     int
	Level   int
	Section int // its line when a comment can be on its section, else 0
	Open    int // open comments on the section
	// Since is what happened to it since the last look: new, moved, changed or "".
	Since string
}

// ContentsList is RenderedHeadings with what each entry's comment button needs.
func (s HandcarState) ContentsList() []ContentsEntry {
	heads := s.RenderedHeadings()
	if len(heads) == 0 || s.ShowOutline() || s.ShowClaims() { // the Outline has the same headings, with more
		return nil
	}
	free := map[int]bool{} // lines of sections that no entry has taken
	for _, sec := range sectionsOf(s.CurrentDiff) {
		free[sec.from] = true
	}
	open := map[int]int{}
	for _, cm := range s.FileComments() {
		if cm.IsSection() && !cm.Resolved && !cm.AnchorOutdated() {
			open[cm.FromLine]++
		}
	}
	out := make([]ContentsEntry, 0, len(heads))
	for i, h := range heads {
		e := ContentsEntry{ID: h.ID, Key: i + 1, Text: h.Text, Level: h.Level}
		if !h.Nested && free[h.Line] {
			free[h.Line] = false
			e.Section, e.Open = h.Line, open[h.Line]
			if s.SinceLookNotice() != nil {
				e.Since = s.SinceLookSections[h.Line].State
			}
		}
		out = append(out, e)
	}
	return out
}

func lineSpan(from, to int) string {
	if from == to {
		return fmt.Sprintf("L%d", from)
	}
	return fmt.Sprintf("L%d-L%d", from, to)
}

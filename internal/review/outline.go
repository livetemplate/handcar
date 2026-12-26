package review

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/gitdiff"
)

// The Outline shows the shape of a Markdown document on one screen: each heading,
// the first sentence under it and how long the section is. It is the Preview with
// every other block folded away, so comments, their threads and the notes on what
// moved work in it as they do there. A tap on a heading comments on the section, a
// tap on its sentence opens the Preview there.

// OutlineRow is what the Outline says under a heading.
type OutlineRow struct {
	Section int    // the heading's line
	Lead    string // the first sentence of the section's own text
	Without string // when it has no sentence: what the section starts with
	Size    string // "120 words · 14% · 2 comments"
	Since   string // what happened to it since the last look: new, moved, changed or ""
}

// CanOutline reports whether the open file has the headings for an Outline.
func (s HandcarState) CanOutline() bool {
	return s.IsMarkdown() && len(sectionsOf(s.CurrentDiff)) > 1
}

// ShowOutline reports whether the Preview shows as an Outline.
func (s HandcarState) ShowOutline() bool {
	return s.Outline && s.ShowRenderedMarkdown() && !s.ShowEdit() && s.CanOutline()
}

// OutlineRows is the Outline's rows by block key, nil when it is not on.
func (s HandcarState) OutlineRows() map[string]OutlineRow {
	if !s.ShowOutline() {
		return nil
	}
	sections := sectionsOf(s.CurrentDiff)
	blocks := s.RenderedMarkdown()
	comments := map[int]int{} // open ones, by their last line
	for _, cm := range s.FileComments() {
		if !cm.Resolved && !cm.AnchorOutdated() {
			comments[cm.ToLine]++
		}
	}
	news := s.SinceLookNotice() != nil

	type sum struct {
		key         string
		words, open int
		first       *gitdiff.MarkdownBlock // of its own text
	}
	sums := make([]sum, len(sections))
	total, at := 0, -1 // the section that the block is in
	for i, b := range blocks {
		head := false
		for at+1 < len(sections) && sections[at+1].from <= b.EndLine {
			at++
			head = true
			sums[at].key = markdownBlockKey(b.StartLine, b.EndLine)
		}
		words := 0
		if h := string(b.HTML); !head && !b.IsDiagram() && !strings.Contains(h, "<pre") && !strings.Contains(h, "md-frontmatter") {
			words = len(strings.Fields(blockText(b)))
		}
		total += words
		if at < 0 {
			continue
		}
		if !head && sums[at].first == nil && !strings.HasPrefix(string(b.HTML), "<hr") {
			sums[at].first = &blocks[i]
		}
		open := 0
		for l := b.StartLine; l <= b.EndLine && !head; l++ {
			open += comments[l]
		}
		// It counts for the section and for each one that this is a part of.
		for k, sec := range sections[:at+1] {
			if b.StartLine <= sec.To || k == at {
				sums[k].words += words
				sums[k].open += open
			}
		}
	}

	out := make(map[string]OutlineRow, len(sections))
	for i, sec := range sections {
		if sums[i].key == "" {
			continue
		}
		row := OutlineRow{Section: sec.from}
		row.Lead, row.Without = lead(sums[i].first)
		if row.Lead == "" && row.Without == "" {
			row.Without = "No text"
			if i+1 < len(sections) && sections[i+1].Level > sec.Level {
				row.Without = "No text before its first part"
			}
		}
		size := []string{count(sums[i].words, "word")}
		if share := 100 * sums[i].words / max(total, 1); share > 0 && share < 100 {
			size = append(size, fmt.Sprintf("%d%%", share))
		}
		if n := sums[i].open; n > 0 {
			size = append(size, count(n, "comment"))
		}
		row.Size = strings.Join(size, " · ")
		if news {
			row.Since = s.SinceLookSections[sec.from].State
		}
		out[sums[i].key] = row
	}
	return out
}

// OutlineFolds is the keys of the blocks that the Outline folds away: all but
// the headings, and the block that a comment box is open on.
func (s HandcarState) OutlineFolds() map[string]bool {
	rows := s.OutlineRows()
	if rows == nil {
		return nil
	}
	box := s.SelectionEndMax()
	out := map[string]bool{}
	for _, b := range s.RenderedMarkdown() {
		key := markdownBlockKey(b.StartLine, b.EndLine)
		if _, head := rows[key]; !head && (box < b.StartLine || box > b.EndLine) {
			out[key] = true
		}
	}
	return out
}

func count(n int, word string) string { return fmt.Sprintf("%d %s%s", n, word, plural(n)) }

// inlineTag is a tag inside a word or beside its full stop; any other ends a word.
var (
	inlineTag = regexp.MustCompile(`</?(?:a|b|code|del|em|i|kbd|mark|small|span|strong|sub|sup)(?:\s[^>]*)?>`)
	htmlTag   = regexp.MustCompile(`<[^>]*>`)
)

func blockText(b gitdiff.MarkdownBlock) string {
	text := htmlTag.ReplaceAllString(inlineTag.ReplaceAllString(string(b.HTML), ""), " ")
	return strings.Join(strings.Fields(html.UnescapeString(text)), " ")
}

// lead is the first sentence of a block of text, or what the block is instead.
func lead(b *gitdiff.MarkdownBlock) (sentence, without string) {
	if b == nil {
		return "", ""
	}
	h := string(b.HTML)
	switch {
	case b.IsDiagram():
		return "", "Starts with a diagram"
	case strings.Contains(h, "<table"):
		return "", "Starts with a table"
	case strings.HasPrefix(h, "<ul") || strings.HasPrefix(h, "<ol"):
		return "", "Starts with a list"
	case strings.Contains(h, "<pre"):
		return "", "Starts with code"
	}
	text := blockText(*b)
	if text == "" {
		if strings.Contains(h, "<img") {
			return "", "Starts with an image"
		}
		return "", ""
	}
	return firstSentence(text), ""
}

// maxLead bounds a first sentence, in characters.
const maxLead = 280

// shortForms end in a period that ends no sentence.
var shortForms = map[string]bool{"e.g.": true, "i.e.": true, "vs.": true, "cf.": true, "no.": true, "approx.": true, "dr.": true, "mr.": true, "ms.": true, "mrs.": true, "st.": true, "fig.": true}

func firstSentence(text string) string {
	words := strings.Split(text, " ")
	for i, w := range words {
		end := strings.TrimRight(w, "\"')]”’*")
		if end == "" || !strings.ContainsRune(".!?", rune(end[len(end)-1])) || i+1 == len(words) {
			continue
		}
		if shortForms[strings.ToLower(strings.TrimLeft(end, "\"'([“‘"))] || unicode.IsLower([]rune(words[i+1])[0]) {
			continue
		}
		text = strings.Join(words[:i+1], " ")
		break
	}
	if r := []rune(text); len(r) > maxLead {
		text = strings.TrimSpace(string(r[:maxLead-1])) + "…"
	}
	return text
}

// ToggleOutline switches the open document between the Outline and the Preview
// (the o key).
func (c *HandcarController) ToggleOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if !state.CanOutline() {
		return state, nil
	}
	view := "outline"
	if state.ShowOutline() {
		view = "rendered"
	}
	return c.setMarkdownView(state, view), nil
}

// ReadSection opens the Preview at a section, from its sentence in the Outline.
func (c *HandcarController) ReadSection(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	line := ctx.GetInt("section")
	if sectionAt(state.CurrentDiff, line, line) == nil {
		return state, fmt.Errorf("readSection: no section at line %d", line)
	}
	state = c.setMarkdownView(state, "rendered")
	clearScrollTargets(&state)
	state.ScrollToReadKey = state.viewKeyOfLine(line)
	return state, nil
}

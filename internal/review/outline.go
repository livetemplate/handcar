package review

import (
	"fmt"
	"html"
	"regexp"
	"slices"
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
	Line    int         // the heading's
	Lead    string      // what the agent says it says, else the first sentence of its own text
	Stale   bool        // the text is another one than the agent read
	Without string      // when it has no sentence: what the section starts with
	Size    string      // "120 words · 14% · 2 comments"
	Since   string      // what happened to it since the last look: new, moved, changed or ""
	Mark    OutlineMark // whether it says the reviewer's line
}

// CanOutline reports whether the open file has the headings for an Outline.
func (s HandcarState) CanOutline() bool {
	if !s.IsMarkdown() {
		return false
	}
	last, n := 0, 0
	for _, h := range s.CurrentDiff.Headings { // as sectionsOf counts them
		if !h.Nested && h.Line > last {
			last = h.Line
			n++
		}
	}
	return n > 1
}

// ShowOutline reports whether the Preview shows as an Outline.
func (s HandcarState) ShowOutline() bool {
	return s.Outline && s.ShowRenderedMarkdown() && !s.ShowEdit() && s.CanOutline()
}

// OutlineRows is the Outline's rows by block key, nil when it is not on.
func (s HandcarState) OutlineRows() map[string]OutlineRow {
	if !s.ShowOutline() || s.ShowOutlineEdit() {
		return nil
	}
	return s.outlineRows(true)
}

// outlineRows is the rows, with what the agent says of each section or without.
func (s HandcarState) outlineRows(said bool) map[string]OutlineRow {
	sections := sectionsOf(s.CurrentDiff)
	comments := s.BlockComments()
	news := s.SinceLookNotice() != nil

	type sum struct {
		key           string
		words, open   int
		lead, without string
		beside        bool // its text is in the block of its heading, which shows
	}
	sums := make([]sum, len(sections))
	var intro sum // the text before the first heading
	introLine := 0
	total, at := 0, -1 // the section that the block is in
	for _, b := range s.RenderedMarkdown() {
		h := string(b.HTML)
		if strings.Contains(h, "md-frontmatter") || strings.HasPrefix(h, `<div class="footnotes"`) {
			continue // not text of a section; all footnotes are one block at the end
		}
		key := markdownBlockKey(b.StartLine, b.EndLine)
		head := false
		for at+1 < len(sections) && sections[at+1].from <= b.EndLine {
			at++
			head = true
			sums[at].key = key
		}
		if head { // a raw HTML block can hold a heading and text
			h = htmlHeading.ReplaceAllString(h, " ")
		}
		words, open := 0, 0
		if !b.IsDiagram() {
			words = wordCount(blockText(h))
		}
		total += words
		for _, cm := range comments[key] {
			if !head && !cm.Resolved && !cm.AnchorOutdated() {
				open++
			}
		}
		own := &intro
		if at >= 0 {
			own = &sums[at]
		} else if introLine == 0 {
			introLine, intro.key = b.StartLine, key
		}
		if head {
			own.beside = words > 0
		} else if own.lead == "" && own.without == "" {
			own.lead, own.without = lead(b)
		}
		if at < 0 {
			intro.words, intro.open = intro.words+words, intro.open+open
		}
		// It counts for the section and for each one that this is a part of.
		for k := range at + 1 {
			if k == at || b.StartLine <= sections[k].To {
				sums[k].words += words
				sums[k].open += open
			}
		}
	}

	out := make(map[string]OutlineRow, len(sections)+1)
	add := func(line int, u sum) {
		size := []string{count(u.words, "word")}
		if share := 100 * u.words / max(total, 1); share > 0 && share < 100 {
			size = append(size, fmt.Sprintf("%d%%", share))
		}
		if u.open > 0 {
			size = append(size, count(u.open, "comment"))
		}
		row := OutlineRow{Line: line, Lead: u.lead, Without: u.without, Size: strings.Join(size, " · ")}
		if l, ok := s.OutlineSaid[line]; ok && said {
			row.Lead, row.Without, row.Stale = l.Says, "", l.Stale
		}
		if k := s.OutlineCheck; k != nil && said {
			if m, ok := k.Marks[line]; ok {
				row.Lead, row.Without, row.Stale = m.Wants, "", false
				if s.outlineLines() != nil {
					row.Mark = m
				}
			}
		}
		if news {
			row.Since = s.SinceLookSections[line].State
		}
		out[u.key] = row
	}
	if intro.words > 0 || intro.open > 0 {
		intro.lead, intro.without = "", "Text before the first heading"
		add(introLine, intro)
	}
	for i, sec := range sections {
		u := sums[i]
		switch {
		case u.key == "":
			continue
		case u.beside:
			u.lead, u.without = "", ""
		case u.lead == "" && u.without == "":
			u.without = "No text"
			if i+1 < len(sections) && sections[i+1].Level > sec.Level {
				u.without = "No text before its first part"
			}
		}
		add(sec.from, u)
	}
	return out
}

// OutlineFolds is the keys of the blocks that the Outline folds away: all but
// those with a row, a heading in a quote or a list, which the contents list goes
// to, and a block that a comment or a reply is being written on.
func (s HandcarState) OutlineFolds() map[string]bool {
	rows := s.OutlineRows()
	if rows == nil {
		return nil
	}
	shows := map[string]bool{}
	for key := range rows {
		shows[key] = true
	}
	if id := s.ReplyingID; id != "" {
		for key, list := range s.BlockComments() {
			shows[key] = shows[key] || slices.ContainsFunc(list, func(c Comment) bool { return c.ID == id })
		}
		for key, list := range s.BlockSuggestions() {
			shows[key] = shows[key] || slices.ContainsFunc(list, func(g Suggestion) bool { return g.ID == id })
		}
		for key, list := range s.BlockQuestions() {
			shows[key] = shows[key] || slices.ContainsFunc(list, func(q QuestionCard) bool { return q.ID == id })
		}
	}
	lines := []int{s.SelectionEndMax()}
	for _, h := range s.CurrentDiff.Headings {
		if h.Nested {
			lines = append(lines, h.Line)
		}
	}
	out := map[string]bool{}
	for _, b := range s.RenderedMarkdown() {
		key := markdownBlockKey(b.StartLine, b.EndLine)
		if !shows[key] && !slices.ContainsFunc(lines, func(l int) bool { return l >= b.StartLine && l <= b.EndLine }) {
			out[key] = true
		}
	}
	return out
}

func count(n int, word string) string { return fmt.Sprintf("%d %s%s", n, word, plural(n)) }

var (
	htmlHeading = regexp.MustCompile(`(?is)<h[1-6][\s>].*?</h[1-6]>`)
	// What is not prose of the author: code, and the title that a note or a
	// warning gets.
	notProse    = regexp.MustCompile(`(?s)<pre[\s>].*?</pre>|<p class="md-alert-title">.*?</p>`)
	footnoteRef = regexp.MustCompile(`(?s)<sup id="fnref[^>]*>.*?</sup>`)
	// inlineTag is a tag inside a word or beside its full stop; any other ends a word.
	inlineTag = regexp.MustCompile(`</?(?:a|b|code|del|em|i|kbd|mark|small|span|strong|sub|sup)(?:\s[^>]*)?>`)
	htmlTag   = regexp.MustCompile(`<[^>]*>`)
)

func blockText(h string) string {
	h = notProse.ReplaceAllString(footnoteRef.ReplaceAllString(h, ""), " ")
	h = htmlTag.ReplaceAllString(inlineTag.ReplaceAllString(h, ""), " ")
	return strings.Join(strings.Fields(html.UnescapeString(h)), " ")
}

// wordCount counts words. Chinese and Japanese have no spaces between theirs, so
// there each character counts, as a word processor counts them.
func wordCount(text string) int {
	n := 0
	for _, w := range strings.Fields(text) {
		wide := 0
		rest := strings.TrimFunc(strings.Map(func(r rune) rune {
			if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
				wide++
				return ' '
			}
			return r
		}, w), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
		n += wide
		if rest != "" { // a dash or a lone full stop is no word
			n++
		}
	}
	return n
}

// lead is the first sentence of a block, or what the block starts with instead.
// Both are empty when there is nothing to see in it.
func lead(b gitdiff.MarkdownBlock) (sentence, without string) {
	h := string(b.HTML)
	if b.IsDiagram() {
		return "", "Starts with a diagram"
	}
	for _, k := range []struct{ tag, says string }{{"<table", "Starts with a table"}, {"<ul", "Starts with a list"}, {"<ol", "Starts with a list"}, {"<pre", "Starts with code"}, {"<img", "Starts with an image"}} {
		if i := strings.Index(h, k.tag); i >= 0 && blockText(h[:i]) == "" && (k.tag != "<img" || blockText(h) == "") {
			return "", k.says
		}
	}
	return firstSentence(blockText(h)), ""
}

// maxLead bounds a first sentence, in characters.
const maxLead = 280

// shortForms end in a period that ends no sentence.
var shortForms = map[string]bool{"e.g.": true, "i.e.": true, "vs.": true, "cf.": true, "no.": true, "approx.": true, "dr.": true, "mr.": true, "ms.": true, "mrs.": true, "st.": true, "fig.": true}

// initials are "J." and "U.S.".
var initials = regexp.MustCompile(`^(\p{L}\.)+$`)

func firstSentence(text string) string {
	if i := strings.IndexAny(text, "。！？"); i >= 0 {
		text = text[:i+len("。")]
	}
	words := strings.Split(text, " ")
	for i, w := range words {
		end := strings.TrimRight(w, "\"')]”’*")
		if end == "" || !strings.ContainsRune(".!?", rune(end[len(end)-1])) || i+1 == len(words) {
			continue
		}
		start := strings.TrimLeft(end, "\"'([“‘")
		if shortForms[strings.ToLower(start)] || initials.MatchString(start) || unicode.IsLower([]rune(words[i+1])[0]) {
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
	block, ok := state.blockAt(line)
	if !ok {
		return state, fmt.Errorf("readSection: nothing at line %d", line)
	}
	return c.readBlock(state, block), nil
}

// readBlock opens the Preview at a block.
func (c *HandcarController) readBlock(state HandcarState, block gitdiff.MarkdownBlock) HandcarState {
	state = c.setMarkdownView(state, "rendered")
	clearScrollTargets(&state)
	state.ScrollToReadKey = markdownBlockKey(block.StartLine, block.EndLine)
	return state
}

package review

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/gitdiff"
)

// What changed in a Markdown document since the reviewer's last look, by
// section (#115 B4 is the same by line). A line diff shows a moved section as
// text that is gone in one place and new in another. Here sections are paired by
// what they are (findSection), and each is compared with itself: a moved one is
// marked as moved, and only the lines that differ are changed.

// SinceSection is what happened to one section since the last look.
type SinceSection struct {
	State string `json:"state"` // sinceNew, sinceMoved or sinceChanged
	// Note is said above its heading: where it was, or the name it had.
	Note string `json:"note,omitempty"`
}

const (
	sinceNew     = "new"
	sinceMoved   = "moved"
	sinceChanged = "changed"
)

// sinceSections is the comparison of two looks at a document.
type sinceSections struct {
	added    []int                // lines that are new or changed
	removed  int                  // lines that are gone
	cut      bool                 // some text lost lines and gained none
	sections map[int]SinceSection // by the heading's line
	moved    []string             // headings
	gone     []string
}

// textDiff is a document as a FileDiff with only what sectionsOf reads.
func textDiff(text string) *gitdiff.FileDiff {
	d := &gitdiff.FileDiff{Headings: gitdiff.ExtractHeadings([]byte(text))}
	for i, l := range splitLines(text) {
		d.Lines = append(d.Lines, gitdiff.DiffLine{NewNum: i + 1, Content: l})
	}
	return d
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// parents is, for each section, the index of the one it is directly under, or -1.
func parents(all []*SectionRef) []int {
	out := make([]int, len(all))
	for i, s := range all {
		out[i] = -1
		for k := i - 1; k >= 0; k = out[k] {
			if all[k].Level < s.Level {
				out[i] = k
				break
			}
		}
	}
	return out
}

// pairSections finds each section of a document in a later text of it. to[i] is
// the place in now of was[i], from[k] the place in was of now[k], and -1 is none.
func pairSections(was, now []*SectionRef) (to, from []int) {
	at := make(map[*SectionRef]int, len(now))
	for i, s := range now {
		at[s] = i
	}
	to, from = make([]int, len(was)), make([]int, len(now))
	for i := range from {
		from[i] = -1
	}
	// The same section as before, whatever its place. Of equal ones the first is
	// the first, unless there are more or fewer now.
	same := func(all []*SectionRef) map[string][]int {
		out := map[string][]int{}
		for i, s := range all {
			key := fmt.Sprintf("%q %q %v", s.Heading, s.Path, s.Lines)
			out[key] = append(out[key], i)
		}
		return out
	}
	for i := range to {
		to[i] = -1
	}
	nowSame := same(now)
	for key, list := range same(was) {
		if others := nowSame[key]; len(others) == len(list) {
			for k, i := range list {
				to[i], from[others[k]] = others[k], i
			}
		}
	}
	oldUp, newUp := parents(was), parents(now)
	for i, s := range was {
		if to[i] >= 0 {
			continue
		}
		// Under the same heading as before, which may have a new name, the one that
		// is called the same. The headings above come first in the list.
		if up := oldUp[i]; up < 0 || to[up] >= 0 {
			under := -1
			if up >= 0 {
				under = to[up]
			}
			var olds, news []int
			for k := range was {
				if to[k] < 0 && oldUp[k] == up && was[k].Heading == s.Heading {
					olds = append(olds, k)
				}
			}
			for k := range now {
				if from[k] < 0 && newUp[k] == under && now[k].Heading == s.Heading {
					news = append(news, k)
				}
			}
			if len(news) > 0 && len(olds) == len(news) {
				for k := range olds {
					to[olds[k]], from[news[k]] = news[k], olds[k]
				}
				continue
			}
		}
		free := make([]*SectionRef, 0, len(now))
		for k, n := range now {
			if from[k] < 0 {
				free = append(free, n)
			}
		}
		if n := findSection(free, s); n != nil {
			to[i], from[at[n]] = at[n], i
		}
	}
	return to, from
}

// compareSections says what happened to a document, or returns nil when it has
// no sections to compare.
func compareSections(before, after string) *sinceSections {
	oldLines, newLines := splitLines(before), splitLines(after)
	was, now := sectionsOf(textDiff(before)), sectionsOf(textDiff(after))
	if len(was) == 0 || len(now) == 0 {
		return nil
	}
	to, from := pairSections(was, now)
	oldUp, newUp := parents(was), parents(now)

	out := &sinceSections{sections: map[int]SinceSection{}}
	// Between the headings: the text before the first one, then each section's own.
	text := func(lines []string, all []*SectionRef, i int) (int, []string) {
		start, end := 0, len(lines)
		if i >= 0 {
			start = all[i].from - 1
		}
		if i+1 < len(all) {
			end = all[i+1].from - 1
		}
		return start, lines[start:end]
	}
	// compare notes what changed in one text, and says whether anything did and
	// whether it only lost lines: then no line of it can be marked.
	compare := func(oldText, newText []string, start int) (changed, cut bool) {
		added, removed := changedLines(oldText, newText)
		for _, n := range added {
			out.added = append(out.added, start+n)
		}
		out.removed += removed
		return len(added)+removed > 0, len(added) == 0 && removed > 0
	}
	_, oldIntro := text(oldLines, was, -1)
	_, newIntro := text(newLines, now, -1)
	_, out.cut = compare(oldIntro, newIntro, 0)
	notes := make([][]string, len(now))
	for i, s := range now {
		start, own := text(newLines, now, i)
		if from[i] < 0 {
			compare(nil, own, start)
			out.sections[s.from] = SinceSection{State: sinceNew}
			continue
		}
		o := was[from[i]]
		_, oldOwn := text(oldLines, was, from[i])
		changed, cut := compare(oldOwn, own, start)
		if o.Heading != s.Heading {
			notes[i] = append(notes[i], fmt.Sprintf("Was called “%s”", o.Heading))
		}
		if cut {
			out.cut = true
			notes[i] = append(notes[i], "Lines were removed")
		}
		if changed {
			out.sections[s.from] = SinceSection{State: sinceChanged}
		}
	}
	for i, s := range was {
		if to[i] < 0 {
			_, own := text(oldLines, was, i)
			compare(own, nil, 0)
			if up := oldUp[i]; up < 0 || to[up] >= 0 { // else it went with the one above it
				out.gone = append(out.gone, s.Heading)
			}
		}
	}

	move := func(i int, note string) {
		out.sections[now[i].from] = SinceSection{State: sinceMoved}
		notes[i] = append([]string{note}, notes[i]...)
		out.moved = append(out.moved, now[i].Heading)
	}
	// What a section was under and what it is under now, past the headings that
	// are gone or new: to put a heading above some sections moves none of them.
	past := func(up []int, i int, pair []int) int {
		for i = up[i]; i >= 0 && pair[i] < 0; i = up[i] {
		}
		return i
	}
	group := map[int][]int{} // new parent → its sections that were under it before, in order
	for i := range now {
		if from[i] < 0 {
			continue
		}
		before, after := past(oldUp, from[i], to), past(newUp, i, from)
		switch {
		case before < 0 && after < 0, before >= 0 && to[before] == after:
			group[after] = append(group[after], i)
		case oldUp[from[i]] >= 0:
			move(i, fmt.Sprintf("Moved here from “%s”", was[oldUp[from[i]]].Heading))
		default:
			move(i, fmt.Sprintf("Moved into “%s”", now[after].Heading))
		}
	}
	for _, up := range slices.Sorted(maps.Keys(group)) {
		moved := outOfOrder(group[up], func(i int) int { return from[i] }, func(i int) int { return now[i].To - now[i].from })
		for _, i := range moved {
			// What it came after, past those that moved along with it.
			before := -1
			for k := from[i] - 1; k >= 0; k-- {
				if oldUp[k] == oldUp[from[i]] && (to[k] < 0 || !slices.Contains(moved, to[k])) {
					before = k
					break
				}
			}
			switch {
			case before >= 0:
				move(i, fmt.Sprintf("Moved here, was after “%s”", was[before].Heading))
			case up >= 0:
				move(i, fmt.Sprintf("Moved here, was first in “%s”", now[up].Heading))
			default:
				move(i, "Moved here, was at the start")
			}
		}
	}
	for i, s := range now {
		if sec, ok := out.sections[s.from]; ok {
			sec.Note = strings.Join(notes[i], " · ")
			out.sections[s.from] = sec
		}
	}
	slices.Sort(out.added)
	slices.SortFunc(out.moved, func(a, b string) int { return strings.Compare(a, b) })
	return out
}

// changedLines is the lines of the new text, counted from 1, that the old one
// does not have in that place, and how many of the old one are gone. A blank line
// is no change.
func changedLines(before, after []string) (added []int, removed int) {
	trim := func(l []string) string { return strings.TrimRight(strings.Join(l, "\n"), "\n \t\r") + "\n" }
	a, b := trim(before), trim(after)
	if a == b {
		return nil, 0
	}
	if strings.TrimSpace(a) == "" {
		for i, l := range after {
			if strings.TrimSpace(l) != "" {
				added = append(added, i+1)
			}
		}
		return added, 0
	}
	if strings.TrimSpace(b) == "" {
		for _, l := range before {
			if strings.TrimSpace(l) != "" {
				removed++
			}
		}
		return nil, removed
	}
	for _, l := range gitdiff.DiffContentsNoHighlight("text", []byte(a), []byte(b)).Lines {
		if strings.TrimSpace(l.Content) == "" {
			continue
		}
		switch l.Kind {
		case "add":
			added = append(added, l.NewNum)
		case "del":
			removed++
		}
	}
	return added, removed
}

// maxOrdered bounds the search for what moved among the sections of one heading.
const maxOrdered = 400

// outOfOrder is the items of list, in order, that moved: the fewest that explain
// the new order, and of those the shortest. was is an item's place before.
func outOfOrder(list []int, was, size func(int) int) []int {
	if len(list) > maxOrdered || slices.IsSortedFunc(list, func(a, b int) int { return was(a) - was(b) }) {
		return nil
	}
	best, prev := make([]int, len(list)), make([]int, len(list))
	last := 0
	const one = 1 << 32 // a section that stays counts for more than any length
	for i, x := range list {
		best[i], prev[i] = one+size(x), -1
		for k := range i {
			if was(list[k]) < was(x) && best[k]+one+size(x) > best[i] {
				best[i], prev[i] = best[k]+one+size(x), k
			}
		}
		if best[i] > best[last] {
			last = i
		}
	}
	stays := map[int]bool{}
	for i := last; i >= 0; i = prev[i] {
		stays[list[i]] = true
	}
	var out []int
	for _, x := range list {
		if !stays[x] {
			out = append(out, x)
		}
	}
	return out
}

// SinceBlocks is, by block key, the Preview's blocks that hold a line changed
// since the last look.
func (s HandcarState) SinceBlocks() map[string]bool {
	if s.SinceLookNotice() == nil || len(s.SinceLookAdded) == 0 {
		return nil
	}
	var out map[string]bool
	for _, b := range s.RenderedMarkdown() {
		i, _ := slices.BinarySearch(s.SinceLookAdded, b.StartLine)
		if i < len(s.SinceLookAdded) && s.SinceLookAdded[i] <= b.EndLine {
			if out == nil {
				out = map[string]bool{}
			}
			out[markdownBlockKey(b.StartLine, b.EndLine)] = true
		}
	}
	return out
}

// SinceNotes is, by the block key of a heading, what is said above it.
func (s HandcarState) SinceNotes() map[string]string {
	if s.SinceLookNotice() == nil {
		return nil
	}
	var out map[string]string
	for line, sec := range s.SinceLookSections {
		if b, ok := s.blockAt(line); ok && sec.Note != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[markdownBlockKey(b.StartLine, b.EndLine)] = sec.Note
		}
	}
	return out
}

// sectionNews names what moved and what is gone: "“Design” moved", or how many
// when there are more than two.
func sectionNews(headings []string, one, many string) string {
	switch len(headings) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("“%s” %s", headings[0], one)
	case 2:
		return fmt.Sprintf("“%s” and “%s” %s", headings[0], headings[1], one)
	}
	return fmt.Sprintf("%d sections %s", len(headings), many)
}

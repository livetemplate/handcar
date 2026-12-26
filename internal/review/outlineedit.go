package review

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/library"
)

// The reviewer edits the outline of a document to say what the document must say:
// moves a section, rewrites its heading or its line, joins it to the one above,
// cuts it, adds one. The document does not change. One request then asks the agent
// to make it match, and when the agent is done handcar compares the headings.
//
// What the reviewer changed is not recorded as such: it is the difference between
// the outline and the document. So an outline that the document matches has no
// changes left in it, and the next edit starts from there.

// OutlineEditsFileName is SERVER-owned: the reviewer's outline of each document.
const OutlineEditsFileName = "outline-edits.json"

// OutlineEdit is the reviewer's outline of one document.
type OutlineEdit struct {
	Items []OutlineItem `json:"items"`
	// Gone is the sections that had a line of the reviewer's and are not in the
	// document any more, though nobody asked for that in the outline. They are no
	// edit: the check of the lines says that they are gone (outlinecheck.go).
	Gone []OutlineItem `json:"gone,omitempty"`
	// Known is the items' SectionRef.Known, once.
	Known []uint32 `json:"known,omitempty"`
	// SentAt is when the agent was asked to make the document match, or "".
	SentAt string `json:"sent_at,omitempty"`
	// Request is the ID of the comment that asked, Body its text and Text a hash of
	// the document when it was first asked.
	Request string `json:"request,omitempty"`
	Body    string `json:"body,omitempty"`
	Text    uint32 `json:"text,omitempty"`
	// Matched is a hash of the document that matched the outline, 0 for none.
	Matched uint32 `json:"matched,omitempty"`
	// Gen names the text fields on the page: a new one empties what was typed.
	Gen int `json:"gen,omitempty"`
}

// OutlineItem is one section in the reviewer's order.
type OutlineItem struct {
	ID string `json:"id"`
	// Was is the section in the document, nil for one that is not there: At is its
	// place, Source its heading as it is written, Text a hash of its own text.
	Was    *SectionRef `json:"was,omitempty"`
	At     int         `json:"at"`
	Source string      `json:"source,omitempty"`
	Text   uint32      `json:"text,omitempty"`
	// Heading, Level and Says are what the reviewer wants.
	Heading string `json:"heading"` // as it is written, with its Markdown
	Level   int    `json:"level"`
	Says    string `json:"says,omitempty"` // "" for no line of the reviewer's
	// Wants is the line that the reviewer last sent. It stays when the document
	// matches, and each later text of the section is compared with it
	// (outlinecheck.go).
	Wants string `json:"wants,omitempty"`
	// Tried is a line that Check now compared and that was not sent: it is the one to
	// compare until it is sent or changed.
	Tried string `json:"tried,omitempty"`
	// Prior is Wants from before the outline was sent, for when that is taken back.
	Prior string `json:"prior,omitempty"`
	// Rewritten: the line is a change that the document does not hold yet.
	Rewritten bool   `json:"rewritten,omitempty"`
	Cut       bool   `json:"cut,omitempty"`
	Joined    string `json:"joined,omitempty"` // the ID of the section it goes into
	// Pushed: the reviewer moved this one. When two sections change places, either
	// can be the one that moved, and the page names this one.
	Pushed bool `json:"pushed,omitempty"`
	// Lost: the document had it and does not now, and the reviewer wants it. Was is
	// as it was last, so that it is found when it comes back. With is what was to be
	// joined to it and is gone too.
	Lost bool     `json:"lost,omitempty"`
	With []string `json:"with,omitempty"`
}

// inDoc reports whether the item is a section of the document as it was last read.
func (it OutlineItem) inDoc() bool { return it.Was != nil && !it.Lost }

// outlineDoc is a document as the outline reads it.
type outlineDoc struct {
	sections []*SectionRef
	lines    []string
	hashes   []uint32 // of each section's own text
	links    string   // the definitions that a heading such as "[1.2.0]" takes its link from
}

var linkDefinition = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s*\S`)

// hash is of all the text.
func (d outlineDoc) hash() uint32 { return hash32(strings.Join(d.lines, "\n")) }

func newOutlineDoc(diff *gitdiff.FileDiff) outlineDoc {
	d := outlineDoc{sections: sectionsOf(diff), lines: sideContent(diff, "new")}
	d.hashes = ownHashes(d.lines, d.sections)
	for _, l := range d.lines {
		if linkDefinition.MatchString(l) {
			d.links += l + "\n"
		}
	}
	return d
}

// plain is a written heading as the page shows it.
func (d outlineDoc) plain(written string) string { return plainHeading(written, d.links) }

// source is a section's heading as it is written, without its marks for a
// heading: "The `serve` command", where SectionRef has "The serve command".
func (d outlineDoc) source(k int) string {
	s := d.sections[k]
	line := normLine(d.lines[s.from-1])
	if strings.HasPrefix(line, "#") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		if cut := strings.TrimRight(line, "#"); strings.HasSuffix(cut, " ") {
			line = strings.TrimSpace(cut)
		}
	}
	if d.plain(line) != normLine(s.Heading) {
		return normLine(s.Heading) // raw HTML, say
	}
	return line
}

// plainHeading is a written heading without its Markdown.
func plainHeading(written, links string) string {
	if strings.ContainsAny(written, "`*_[]<>\\&:~!#") {
		if hs := gitdiff.ExtractHeadings([]byte("# " + written + "\n\n" + links)); len(hs) == 1 {
			written = hs[0].Text
		}
	}
	return normLine(written)
}

func outlineEditsPath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), OutlineEditsFileName)
}

func loadOutlineEdits(csvPath string) map[string]*OutlineEdit {
	all := library.ReadJSON[map[string]*OutlineEdit](outlineEditsPath(csvPath))
	for _, e := range all {
		e.spreadKnown()
	}
	return all
}

func (e *OutlineEdit) spreadKnown() {
	if e == nil {
		return
	}
	for _, list := range [][]OutlineItem{e.Items, e.Gone} {
		for _, it := range list {
			if it.Was != nil {
				it.Was.Known = e.Known
			}
		}
	}
}

// packKnown writes Known once, not with each item.
func (e *OutlineEdit) packKnown() {
	e.Known = nil
	for _, list := range [][]OutlineItem{e.Gone, e.Items} { // the newest last
		for i, it := range list {
			if it.Was != nil {
				ref := *it.Was
				e.Known, ref.Known = ref.Known, nil
				list[i].Was = &ref
			}
		}
	}
}

// applyOutlineEdit reads the reviewer's outline of the open document.
func (c *HandcarController) applyOutlineEdit(state *HandcarState) {
	defer c.applyOutlineCheck(state)
	state.OutlineEditSeen = statusFingerprint(outlineEditsPath(c.CSVPath))
	state.OutlineEdit, state.OutlineBehind = nil, false
	state.OutlineQueued, state.OutlineDone = false, false
	if !state.IsMarkdown() || c.CSVPath == "" {
		return
	}
	state.OutlineEdit = loadOutlineEdits(c.CSVPath)[state.CurrentDiff.Path]
	if state.OutlineEdit == nil || state.OutlineEdit.SentAt == "" || state.ViewingVersion {
		return
	}
	c.readOutlineRequest(state)
	// The agent can be done before the page shows its text. Nothing can be said
	// about the result until it does.
	if full, err := gitdiff.ResolveWithin(c.RepoPath, state.CurrentDiff.Path); err == nil {
		if text, err := os.ReadFile(full); err == nil {
			state.OutlineBehind = !slices.EqualFunc(splitLines(string(text)), sideContent(state.CurrentDiff, "new"),
				func(a, b string) bool { return strings.TrimRight(a, "\r") == strings.TrimRight(b, "\r") })
		}
	}
}

// saveOutline changes the outline of the open document, on disk first: another
// tab can have changed it since this one read it. fn returns false to change
// nothing.
func (c *HandcarController) saveOutline(state *HandcarState, fn func(e *OutlineEdit, doc outlineDoc) bool) error {
	if !state.mayOutline() {
		return errors.New("the open file has no outline to edit")
	}
	file, doc := state.CurrentDiff.Path, newOutlineDoc(state.CurrentDiff)
	err := library.EditJSON(filepath.Dir(c.CSVPath), outlineEditsPath(c.CSVPath), func(all *map[string]*OutlineEdit) (bool, error) {
		if *all == nil {
			*all = map[string]*OutlineEdit{}
		}
		e := (*all)[file]
		if e == nil {
			e = &OutlineEdit{}
			(*all)[file] = e
		}
		e.spreadKnown()
		if e.SentAt == "" {
			e.sync(doc, false)
		}
		if !fn(e, doc) {
			return false, nil
		}
		for _, e := range *all {
			if e != nil {
				e.packKnown()
			}
		}
		return true, nil
	})
	c.applyOutlineEdit(state)
	return err
}

// itemAt is the place of an item, or -1.
func itemAt(items []OutlineItem, id string) int {
	return slices.IndexFunc(items, func(it OutlineItem) bool { return it.ID == id })
}

// lastID is the highest number that an item's ID has.
func lastID(items []OutlineItem) int {
	n := 0
	for _, it := range items {
		if k, err := strconv.Atoi(strings.TrimPrefix(it.ID, "o")); err == nil {
			n = max(n, k)
		}
	}
	return n
}

func itemID(n int) string { return fmt.Sprintf("o%d", n) }

// placeItems finds each item's section in the document: its place, or -1.
//
// Before the outline is sent, a section is what it was: a heading that the
// reviewer types can be another section's. After it is sent the document can have
// what the reviewer asked for. When its headings are those of the outline, they are
// the sections. Else a section with the wanted heading is the one.
func placeItems(items []OutlineItem, doc outlineDoc, sent bool) []int {
	place, roots := make([]int, len(items)), outRoots(items)
	taken := make([]bool, len(doc.sections))
	var stay, out []int // the items that stay in the document, and the others
	var order []int     // those that have a section, in the order of the document
	for i, it := range items {
		place[i] = -1
		if roots[i] < 0 {
			stay = append(stay, i)
		} else {
			out = append(out, i)
		}
		if it.Was != nil {
			order = append(order, i)
		}
	}
	if sent && headingsMatch(items, stay, doc) {
		for k, i := range stay {
			place[i] = k
		}
		return place
	}
	slices.SortStableFunc(order, func(a, b int) int { return items[a].At - items[b].At })
	left := func(i int) bool { return place[i] < 0 }
	take := func(list []int, at []int) {
		if len(list) == len(at) {
			for n, i := range list {
				place[i], taken[at[n]] = at[n], true
			}
		}
	}

	want, names := make([]string, len(items)), make([]string, len(doc.sections))
	// Another item can want the heading that this one has: when headings are
	// numbered again, "Phase 1" is another section after the agent is done. Then a
	// section with no text of its own cannot be told by its heading.
	wanted := map[string]bool{}
	for i, it := range items {
		if want[i] = doc.plain(it.Heading); sent && roots[i] < 0 && it.Heading != it.Source {
			wanted[want[i]] = true
		}
	}
	for k, s := range doc.sections {
		names[k] = normLine(s.Heading)
	}
	bare := hash32("")
	text := func(name string, text uint32) string {
		if text == bare && wanted[name] {
			return ""
		}
		return fmt.Sprint(text, " ", name)
	}
	// What tells an item and a section: the text and the heading, or the heading.
	wasText, nowText := make([]string, len(items)), make([]string, len(doc.sections))
	wasName := make([]string, len(items))
	for i, it := range items {
		if it.Was != nil {
			wasName[i] = normLine(it.Was.Heading)
			wasText[i] = text(wasName[i], it.Text)
		}
		if sent && roots[i] < 0 {
			wasName[i] = want[i]
		}
	}
	for k := range doc.sections {
		nowText[k] = text(names[k], doc.hashes[k])
	}
	// groups takes the items of each key that the document has as often, in order.
	groups := func(most int) {
		same, now := map[string][]int{}, map[string][]int{}
		for _, i := range order {
			if left(i) && wasText[i] != "" {
				same[wasText[i]] = append(same[wasText[i]], i)
			}
		}
		for k, key := range nowText {
			if !taken[k] {
				now[key] = append(now[key], k)
			}
		}
		for key, list := range same {
			if len(list) <= most {
				take(list, now[key])
			}
		}
	}
	// under takes the items that are under a heading that has its place already,
	// where that heading has as many sections with the same key.
	up := parents(doc.sections)
	was := itemsUnder(items, order, func(it OutlineItem) int { return it.Was.Level })
	is := itemsUnder(items, stay, func(it OutlineItem) int { return it.Level })
	under := func(list []int, above map[int]int, was, now []string) {
		type spot struct {
			up  int
			key string
		}
		same, there := map[spot][]int{}, map[spot][]int{}
		for k, key := range now {
			if !taken[k] {
				there[spot{up[k], key}] = append(there[spot{up[k], key}], k)
			}
		}
		// The headings above come first, so their parts find them in this pass.
		var spots []spot
		for _, i := range list {
			p, ok := above[i]
			if !ok || !left(i) || was[i] == "" || (p >= 0 && left(p)) {
				continue
			}
			s := spot{-1, was[i]}
			if p >= 0 {
				s.up = place[p]
			}
			if same[s] == nil {
				spots = append(spots, s)
			}
			same[s] = append(same[s], i)
		}
		for _, s := range spots {
			take(same[s], there[s])
		}
	}
	near := func() {
		for range 6 { // a heading has at most six levels
			before := slices.Clone(place)
			if sent {
				under(stay, is, wasText, nowText)
				under(stay, is, wasName, names)
				under(out, was, wasText, nowText)
				under(out, was, wasName, names)
			} else {
				under(order, was, wasText, nowText)
				under(order, was, wasName, names)
			}
			if slices.Equal(before, place) {
				return
			}
		}
	}
	// The others by what they were, as compareSections finds them.
	pair := func(list []int) map[int]int {
		list = slices.DeleteFunc(slices.Clone(list), func(i int) bool { return !left(i) || items[i].Was == nil })
		was := make([]*SectionRef, len(list))
		for n, i := range list {
			was[n] = items[i].Was
		}
		var free []*SectionRef
		var at []int
		for k, s := range doc.sections {
			if !taken[k] {
				free, at = append(free, s), append(at, k)
			}
		}
		found := map[int]int{}
		to, _ := pairSections(was, free)
		for n, i := range list {
			if to[n] >= 0 {
				found[i] = at[to[n]]
			}
		}
		return found
	}

	groups(1)
	near()
	groups(len(items))
	if sent {
		// A section that keeps its name is not the one that gets it.
		keeps := map[int]bool{}
		for i, k := range pair(order) {
			if it := items[i]; roots[i] < 0 && it.Heading == it.Source && names[k] == normLine(it.Was.Heading) {
				keeps[k] = true
			}
		}
		for _, i := range stay {
			if it := items[i]; !left(i) || (it.Was != nil && it.Heading == it.Source) {
				continue
			}
			for k := range doc.sections {
				if !taken[k] && !keeps[k] && names[k] == want[i] {
					take([]int{i}, []int{k})
					break
				}
			}
		}
		near()
	}
	for _, list := range [][]int{stay, out} { // what stays has the first pick
		slices.SortStableFunc(list, func(a, b int) int { return items[a].At - items[b].At })
		for i, k := range pair(list) {
			take([]int{i}, []int{k})
		}
	}
	return place
}

// headingsMatch reports whether the document has the headings of the items that
// stay, at their levels and in their order, and no others.
func headingsMatch(items []OutlineItem, stay []int, doc outlineDoc) bool {
	return slices.EqualFunc(stay, doc.sections, func(i int, s *SectionRef) bool {
		return items[i].Level == s.Level && doc.plain(items[i].Heading) == normLine(s.Heading)
	})
}

// syncItems brings an outline up to the document as it is now.
//
// Before the outline is sent, the document is right about what the reviewer did
// not change: a section that is gone goes, and one that has a new name gets it.
// After it is sent the outline is right: what is not as it says stays a change,
// and a section that the agent left out is one to bring back.
func syncItems(items []OutlineItem, doc outlineDoc, sent bool) []OutlineItem {
	place, roots := placeItems(items, doc, sent), outRoots(items)
	out := make([]OutlineItem, 0, len(doc.sections))
	kept := map[string]bool{}
	with := map[string][]string{} // a section → what was joined to it and is gone
	has := make([]bool, len(doc.sections))
	for i, it := range items {
		k, r := place[i], roots[i]
		switch {
		case k >= 0:
			s, source := doc.sections[k], doc.source(k)
			if doc.plain(it.Heading) == normLine(s.Heading) || (!sent && it.Heading == it.Source) {
				it.Heading = source
			}
			if !sent && it.Was != nil && it.Level == it.Was.Level {
				it.Level = s.Level
			}
			if r >= 0 && r != i && place[r] < 0 { // what it was a part of is gone, and it is not
				it.Cut, it.Joined = items[r].Cut, items[r].Joined
			}
			it.Was, it.At, it.Source, it.Text, it.Lost, it.With = s, k, source, doc.hashes[k], false, nil
			has[k] = true
		case it.Was == nil: // one that the reviewer added
			if r >= 0 && (sent || (r != i && place[r] < 0)) {
				continue // it went with what it was joined to, or a part of
			}
		case r >= 0:
			if to := items[r].Joined; to != "" {
				with[to] = append(with[to], plainHeading(it.Source, doc.links))
			}
			continue
		case !sent && !it.Lost && !it.Rewritten && it.Heading == it.Source:
			continue
		default:
			it.Lost = true
		}
		kept[it.ID] = true
		out = append(out, it)
	}
	for i := range out {
		it := &out[i]
		if it.Joined != "" && !kept[it.Joined] {
			it.Joined = ""
		}
		if it.Lost {
			it.With = append(slices.Clone(it.With), with[it.ID]...)
		}
	}
	id := max(lastID(items), lastID(out))
	for k, s := range doc.sections {
		if has[k] {
			continue
		}
		// After the section that it follows, and after the parts of that one that it
		// is not one of.
		at := 0
		if k > 0 {
			at = slices.IndexFunc(out, func(it OutlineItem) bool { return it.inDoc() && it.At == k-1 }) + 1
			for at < len(out) && out[at].Level > s.Level {
				at++
			}
		}
		id++
		source := doc.source(k)
		out = slices.Insert(out, at, OutlineItem{ID: itemID(id), Was: s, At: k, Source: source, Text: doc.hashes[k], Heading: source, Level: s.Level})
	}
	return out
}

// sync brings the outline up to the document (syncItems), and keeps the reviewer's
// lines of the sections that left it.
func (e *OutlineEdit) sync(doc outlineDoc, sent bool) {
	before, roots := e.Items, outRoots(e.Items)
	e.Items = syncItems(before, doc, sent)
	for i, it := range before {
		// What a sent outline cuts is meant to go. A cut that is not sent is only a plan,
		// and can come to stand above a section that it was not made for.
		meant := it.Cut || it.Joined != "" || (sent && roots[i] >= 0)
		if it.Wants != "" && it.Was != nil && !meant && itemAt(e.Items, it.ID) < 0 {
			e.Gone = append(slices.Clone(e.Gone), it)
		}
	}
	if len(e.Gone) == 0 {
		return
	}
	// One that is back gets its line again, or has a new one from the reviewer who
	// added it.
	var fresh []int
	var now []*SectionRef
	for i, it := range e.Items {
		if was := itemAt(before, it.ID); it.inDoc() && (was < 0 || !before[was].inDoc()) {
			fresh, now = append(fresh, i), append(now, it.Was)
		}
	}
	was := make([]*SectionRef, len(e.Gone))
	for i, it := range e.Gone {
		was[i] = it.Was
	}
	to, _ := pairSections(was, now)
	var gone []OutlineItem
	for i, it := range e.Gone {
		if to[i] < 0 {
			gone = append(gone, it)
			continue
		}
		if back := &e.Items[fresh[to[i]]]; back.Wants == "" {
			back.Says, back.Wants = cmp.Or(back.Says, it.Wants), it.Wants
		}
	}
	e.Gone = gone
}

// itemEnd is the place after an item and all its parts.
func itemEnd(items []OutlineItem, i int) int {
	end := i + 1
	for end < len(items) && items[end].Level > items[i].Level {
		end++
	}
	return end
}

// itemBefore is the section before an item under the same heading, or -1.
func itemBefore(items []OutlineItem, i int) int {
	for k := i - 1; k >= 0; k-- {
		if items[k].Level < items[i].Level {
			return -1
		}
		if items[k].Level == items[i].Level {
			return k
		}
	}
	return -1
}

// itemAfter is the section after it under the same heading, or -1.
func itemAfter(items []OutlineItem, i int) int {
	if end := itemEnd(items, i); end < len(items) && items[end].Level == items[i].Level {
		return end
	}
	return -1
}

// moveItem moves a section with its parts one place up or down.
func moveItem(items []OutlineItem, i int, up bool) []OutlineItem {
	a, b := itemBefore(items, i), i
	if !up {
		a, b = i, itemAfter(items, i)
	}
	if a < 0 || b < 0 {
		return items
	}
	items = slices.Clone(items)
	items[i].Pushed = true
	end := itemEnd(items, b)
	return slices.Concat(items[:a], items[b:end], items[a:b], items[end:])
}

// outRoots is, for each item that leaves the document as a section of its own,
// the item that is cut or joined: itself or one that it is a part of. Else -1.
func outRoots(items []OutlineItem) []int {
	out := make([]int, len(items))
	for i := range out {
		out[i] = -1
	}
	for i := 0; i < len(items); i++ {
		if out[i] >= 0 || (!items[i].Cut && items[i].Joined == "") {
			continue
		}
		for k := i; k < itemEnd(items, i); k++ {
			out[k] = i
		}
	}
	return out
}

// weight is what outOfOrder keeps in place first.
func (it OutlineItem) weight() int {
	if it.Pushed {
		return 0
	}
	return 1
}

// itemsUnder is, for each item of list in that order, the item that it is a part
// of, or -1.
func itemsUnder(items []OutlineItem, list []int, level func(OutlineItem) int) map[int]int {
	out := make(map[int]int, len(list))
	var above []int
	for _, i := range list {
		for len(above) > 0 && level(items[above[len(above)-1]]) >= level(items[i]) {
			above = above[:len(above)-1]
		}
		out[i] = -1
		if len(above) > 0 {
			out[i] = above[len(above)-1]
		}
		above = append(above, i)
	}
	return out
}

// itemsMoved is, for each item that stays in the document, whether it stands in
// another place there: under another heading, or in another order under the same
// one. Of an order it names the fewest that explain it.
func itemsMoved(items []OutlineItem) []bool {
	out, roots := make([]bool, len(items)), outRoots(items)
	var all, there []int
	for i, it := range items {
		all = append(all, i)
		if it.inDoc() {
			there = append(there, i)
		}
	}
	slices.SortStableFunc(there, func(a, b int) int { return items[a].At - items[b].At })
	want := itemsUnder(items, all, func(it OutlineItem) int { return it.Level })
	is := itemsUnder(items, there, func(it OutlineItem) int { return it.Was.Level })
	groups := map[int][]int{} // an item → its parts that are under it in the document too
	for i, it := range items {
		if !it.inDoc() || roots[i] >= 0 {
			continue
		}
		if want[i] != is[i] {
			out[i] = true
			continue
		}
		groups[want[i]] = append(groups[want[i]], i)
	}
	for _, g := range groups {
		for _, i := range outOfOrder(g, func(i int) int { return items[i].At }, func(i int) int { return items[i].weight() }) {
			out[i] = true
		}
	}
	return out
}

// joinTarget is the section that one can be joined to: the one before it under
// the same heading that stays. Or -1.
func joinTarget(items []OutlineItem, roots []int, i int) int {
	for k := itemBefore(items, i); k >= 0; k = itemBefore(items, k) {
		if roots[k] < 0 {
			return k
		}
	}
	return -1
}

// rejoin gives the sections that are joined to item i, or to a part of it, to
// another one, or to none.
func rejoin(items []OutlineItem, i int, to string) {
	for k := i; k < itemEnd(items, i); k++ {
		for j := range items {
			if items[j].Joined == items[k].ID {
				items[j].Joined = to
			}
		}
	}
}

// itemChanges is what the reviewer changed in a section, in a few words each.
func itemChanges(items []OutlineItem, i int, moved bool) []string {
	it := items[i]
	if it.Cut {
		return []string{"cut"}
	}
	if k := itemAt(items, it.Joined); it.Joined != "" && k >= 0 {
		return []string{fmt.Sprintf("joined to “%s”", plainHeading(items[k].Heading, ""))}
	}
	switch {
	case it.Lost:
		return []string{"not in the document now"}
	case it.Was == nil:
		return []string{"new"}
	}
	var out []string
	if moved {
		out = append(out, "moved")
	}
	if it.Level != it.Was.Level {
		out = append(out, "at another level")
	}
	if it.Heading != it.Source {
		out = append(out, fmt.Sprintf("was “%s”", plainHeading(it.Source, "")))
	}
	if it.Rewritten {
		out = append(out, "new line")
	}
	return out
}

// ---- the page ----

// ShowOutlineEdit reports whether the outline is being edited.
func (s HandcarState) ShowOutlineEdit() bool {
	return s.OutlineEditing && s.CanEditOutline() && s.ShowOutline() && (s.OutlineEdit == nil || s.OutlineEdit.SentAt == "")
}

// CanEditOutline: there is an agent to change the document, which is the one on
// disk, and the reviewer is not a guest.
func (s HandcarState) CanEditOutline() bool { return s.mayOutline() && s.CanOutline() }

func (s HandcarState) mayOutline() bool {
	return s.AgentMode && !s.Guest() && !s.ViewingVersion && s.IsMarkdown()
}

// outlinePending: the agent has the outline and is not done.
func (s HandcarState) outlinePending() bool {
	e := s.OutlineEdit
	if e == nil || e.SentAt == "" {
		return false
	}
	if i := slices.IndexFunc(s.Comments, func(cm Comment) bool { return cm.ID == e.Request }); i >= 0 {
		return !s.Comments[i].Resolved && !s.Comments[i].Processed
	}
	return s.OutlineQueued
}

// readOutlineRequest reads what became of the request that has the outline.
func (c *HandcarController) readOutlineRequest(state *HandcarState) {
	state.OutlineDone, state.OutlineQueued = c.outlineRequest(state.OutlineEdit.Request)
}

// outlineRequest reports whether the agent marked a request done, and whether it
// still has it. The file is asked, not a tab: a tab does not get a comment that
// another one added until it loads again.
func (c *HandcarController) outlineRequest(id string) (done, queued bool) {
	all := c.loadCommentsFromDisk()
	i := slices.IndexFunc(all, func(cm Comment) bool { return cm.ID == id })
	if i < 0 {
		return false, false
	}
	one := all[i : i+1]
	applyProcessedMarks(one, c.CSVPath)
	return one[0].Processed, !one[0].Processed && !one[0].Resolved
}

// shownLine is the line of an item: the reviewer's when it is a change or was sent,
// else what the agent says now, else the reviewer's earlier one, else the first
// sentence.
func (s HandcarState) shownLine(it OutlineItem, leads map[int]string) (line string, stale bool) {
	if it.Rewritten || !it.inDoc() {
		return cmp.Or(it.Says, it.Wants), false
	}
	if it.Wants != "" {
		return it.Wants, false
	}
	said, ok := s.OutlineSaid[it.Was.from]
	if ok && !said.Stale {
		return said.Says, false
	}
	return cmp.Or(it.Says, said.Says, leads[it.Was.from]), ok
}

func (s HandcarState) outlineLeads() map[int]string {
	out := map[int]string{}
	for _, r := range s.outlineRows(false) {
		out[r.Line] = r.Lead
	}
	return out
}

// OutlineEditView is the outline as a list to edit.
type OutlineEditView struct {
	Tag     string // names the document in the text fields
	Rows    []OutlineRowEdit
	Changed int // how many have a change
}

// OutlineRowEdit is one section in that list.
type OutlineRowEdit struct {
	ID, Key       string // Key also names the text fields, for one document
	Heading, Says string
	Level         int
	Changes       string // "moved · new line", or ""
	Out           bool   // cut or joined, itself or with the one that it is a part of
	CanBack       bool   // its own cut or join can be taken back
	Up, Down      bool
	Join, Cut     bool
	Stale         bool
}

// OutlineEditView is nil when the outline is not being edited.
func (s HandcarState) OutlineEditView() *OutlineEditView {
	if !s.ShowOutlineEdit() {
		return nil
	}
	var now OutlineEdit
	if s.OutlineEdit != nil {
		now = *s.OutlineEdit
	}
	now.sync(newOutlineDoc(s.CurrentDiff), false)
	items, gen := now.Items, now.Gen
	leads, moved, roots := s.outlineLeads(), itemsMoved(items), outRoots(items)
	v := &OutlineEditView{Tag: fileTag(s.CurrentDiff.Path), Rows: make([]OutlineRowEdit, len(items))}
	for i, it := range items {
		r := OutlineRowEdit{ID: it.ID, Key: fmt.Sprintf("%s-%s-%d", it.ID, fileTag(s.CurrentDiff.Path), gen), Heading: it.Heading, Level: it.Level, Out: roots[i] >= 0, CanBack: it.Cut || it.Joined != ""}
		r.Says, r.Stale = s.shownLine(it, leads)
		r.Changes = strings.Join(itemChanges(items, i, moved[i]), " · ")
		if r.Changes != "" {
			v.Changed++
		}
		if !r.Out {
			r.Up, r.Down = itemBefore(items, i) >= 0, itemAfter(items, i) >= 0
			r.Join = joinTarget(items, roots, i) >= 0
			r.Cut = i > 0 || itemEnd(items, i) < len(items) // not the title of all of it
		}
		v.Rows[i] = r
	}
	return v
}

// OutlineBar is what stands above the Outline when there is an agent.
type OutlineBar struct {
	Text  string   // what is so
	Notes []string // what does not match
	Write bool     // offer to ask for the lines
	Edit  bool
	Again bool // offer to send the outline again
	Check bool // offer to have the lines compared now
}

// maxOutlineNotes bounds what the bar lists of a document that does not match.
const maxOutlineNotes = 5

// OutlineBar is nil when the Outline is not on or cannot be edited. The result of
// an outline that was sent shows in the Preview too when the document has no
// headings left for an Outline.
func (s HandcarState) OutlineBar() *OutlineBar {
	sent := s.OutlineEdit != nil && s.OutlineEdit.SentAt != ""
	if !s.mayOutline() || !s.ShowRenderedMarkdown() || s.ShowEdit() || s.ShowOutlineEdit() || (!s.ShowOutline() && (!sent || s.CanOutline())) {
		return nil
	}
	lines := s.outlineLines()
	b := &OutlineBar{Edit: s.CanOutline(), Check: lines != nil && lines.canRun()}
	if sent {
		if s.outlinePending() {
			return &OutlineBar{Text: "Your agent is changing the document to match your outline."}
		}
		if s.OutlineBehind {
			return &OutlineBar{Text: "The document changed. Refresh to compare it with your outline."}
		}
		m := matchOutline(s.OutlineEdit, newOutlineDoc(s.CurrentDiff))
		b.Text, b.Notes, b.Again = fmt.Sprintf("%d of %d sections are where you put them.", m.ok, m.all), m.notes, true
		if more := len(b.Notes) - maxOutlineNotes; more > 0 {
			b.Notes = append(b.Notes[:maxOutlineNotes:maxOutlineNotes], fmt.Sprintf("And %d more.", more))
		}
		return b
	}
	if !s.openRequest(csv.RequestOutline, s.SelectedFile).IsZero() {
		b.Text = "Your agent is writing one line for each section."
		return b
	}
	need := len(s.outlineMissing())
	b.Write = need > 0
	switch {
	case s.OutlineEdit != nil && s.OutlineEdit.Matched != 0 && s.OutlineEdit.Matched == newOutlineDoc(s.CurrentDiff).hash():
		b.Text = "The headings match your outline."
		if lines != nil && lines.text() != "" {
			b.Text += " " + lines.text()
		}
	case lines != nil && lines.text() != "":
		b.Text = lines.text()
	case need == 0:
		b.Text = "Edit the outline, and your agent changes the document to match."
	case len(s.OutlineSaid) == 0:
		b.Text = "Your agent can write one line for each section."
	default:
		b.Text = fmt.Sprintf("%d section%s changed since your agent wrote the line.", need, plural(need))
	}
	return b
}

// outlineMissing is the sections with no line, or with one that is out of date.
func (s HandcarState) outlineMissing() []*SectionRef {
	return slices.DeleteFunc(sectionsOf(s.CurrentDiff), func(sec *SectionRef) bool {
		said, ok := s.OutlineSaid[sec.from]
		return ok && !said.Stale
	})
}

// outlineMatch is a document beside the outline that was sent.
type outlineMatch struct {
	ok, all int      // how many sections are as the outline has them, of how many
	notes   []string // what is wrong
}

// matchOutline compares headings, their levels and their order. It cannot tell
// whether a section says what the reviewer asked.
func matchOutline(e *OutlineEdit, doc outlineDoc) outlineMatch {
	var m outlineMatch
	items, asSent := e.Items, e.unchanged(doc)
	place, roots := placeItems(items, doc, !asSent), outRoots(items)
	note := func(format string, args ...any) { m.notes = append(m.notes, fmt.Sprintf(format, args...)) }
	claimed := make([]bool, len(doc.sections))
	good := map[int]bool{}
	var here []int
	for i, it := range items {
		k := place[i]
		now := ""
		if k >= 0 {
			claimed[k], now = true, normLine(doc.sections[k].Heading)
		}
		want := doc.plain(it.Heading)
		if roots[i] >= 0 {
			switch {
			case k < 0:
			case now == normLine(it.Was.Heading):
				note("“%s” is still in the document.", now)
			default:
				note("“%s” is not in your outline.", now)
			}
			continue
		}
		m.all++
		switch {
		case k < 0:
			note("“%s” is not in the document.", want)
			continue
		case now != want:
			note("“%s” is not called “%s”.", now, want)
		case doc.sections[k].Level != it.Level:
			note("“%s” is at another level.", now)
		default:
			good[i] = true
		}
		here = append(here, i)
	}
	for _, i := range outOfOrder(here, func(i int) int { return place[i] }, func(i int) int { return items[i].weight() }) {
		delete(good, i)
		note("“%s” is in another place.", doc.plain(items[i].Heading))
	}
	for k, s := range doc.sections {
		if !claimed[k] {
			note("“%s” is not in your outline.", normLine(s.Heading))
		}
	}
	m.ok = len(good)
	switch {
	case asSent:
		m.notes = []string{"The document did not change."}
	case len(m.notes) == 0 && !headingsMatch(items, here, doc): // too many to say which
		note("Some sections are in another place.")
	}
	return m
}

// ---- actions ----

// RequestOutline asks the agent for one line for each section that has none.
func (c *HandcarController) RequestOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.CanEditOutline() || !state.openRequest(csv.RequestOutline, state.SelectedFile).IsZero() {
		return state, nil
	}
	missing := state.outlineMissing()
	if len(missing) == 0 {
		return state, nil
	}
	// The agent copies this command, so a name in it must not end the quotes or the
	// JSON: a repository can hold a file with any name.
	example, err := json.Marshal(OutlinePayload{File: state.SelectedFile, Sections: []SectionSays{{Line: missing[0].from, Says: "…"}}})
	if err != nil {
		return state, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Say in one line what each of these sections of %q says, for the reviewer's outline. Do not edit the document.\n\n", state.SelectedFile)
	for _, s := range missing {
		fmt.Fprintf(&b, "- line %d: %s\n", s.from, normLine(s.Heading))
	}
	fmt.Fprintf(&b, "\nRead the text of each section first. Write what it tells the reader, not what it is about: \"The queue can fill up when workers are slow\", not \"Risks of the queue\". Use at most %d characters for a line. Send them with:\n\n"+
		"    handcar outline --out %s <<'JSON'\n    %s\n    JSON\n\nThen mark this request done.", maxSays, checks.ShellQuote(filepath.Dir(c.CSVPath)), example)
	return c.queueRequest(state, csv.RequestOutline, b.String())
}

// settleOutline ends the outline that was sent when there is nothing left of it:
// the document matches, or the request was taken back before the agent did
// anything. Then a later change of the document is not one against the outline.
// Mount, opening a file and the agent's signals call it, once the comments have
// their marks.
func (c *HandcarController) settleOutline(state *HandcarState) {
	e := state.OutlineEdit
	if e == nil || e.SentAt == "" || !state.mayOutline() || state.outlinePending() || state.OutlineBehind {
		return
	}
	doc := newOutlineDoc(state.CurrentDiff)
	back := !state.OutlineDone && e.unchanged(doc)
	if back && state.LastDeletedComment != nil && state.LastDeletedComment.ID == e.Request {
		return // Undo can still bring the request back
	}
	if !back && len(matchOutline(e, doc).notes) > 0 {
		return
	}
	sent := e.SentAt
	err := c.saveOutline(state, func(e *OutlineEdit, doc outlineDoc) bool {
		if e.SentAt != sent {
			return false // another tab was first
		}
		if back {
			e.takeBack()
			e.unsend()
			return true
		}
		e.sync(doc, true)
		for i := range e.Items {
			e.Items[i].Rewritten, e.Items[i].Pushed = false, false
		}
		e.unsend()
		e.Matched = doc.hash()
		return true
	})
	if err != nil {
		slog.Warn("settle the outline", "file", state.SelectedFile, "err", err)
	}
}

// unchanged reports whether the document is still the one that the outline was
// sent for.
func (e *OutlineEdit) unchanged(doc outlineDoc) bool { return e.Text != 0 && e.Text == doc.hash() }

// unsend makes it an outline to edit again.
func (e *OutlineEdit) unsend() {
	e.SentAt, e.Request, e.Body, e.Text = "", "", "", 0
	e.Gen++
	for i := range e.Items {
		e.Items[i].Prior = ""
	}
}

// EditOutline opens the edit list. When the agent is done and something does not
// match, it starts from the document as it is now, with that as the changes.
func (c *HandcarController) EditOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.CanEditOutline() || state.outlinePending() || state.OutlineBehind {
		return state, nil
	}
	err := c.saveOutline(&state, func(e *OutlineEdit, doc outlineDoc) bool {
		if e.SentAt == "" {
			return false
		}
		if e.unchanged(doc) && !state.OutlineDone {
			e.takeBack()
		}
		e.sync(doc, !e.unchanged(doc))
		e.unsend()
		return true
	})
	state.OutlineEditing = true
	return state, err
}

// StopOutline closes the edit list and keeps what was changed in it.
func (c *HandcarController) StopOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state, err := c.SetOutlineItem(state, ctx) // the fields come with it
	state.OutlineEditing = false
	return state, err
}

// ResetOutline forgets every change of the outline. The lines that were sent stay.
func (c *HandcarController) ResetOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeOutline(state, ctx, func(e *OutlineEdit) bool {
		before := e.Items
		e.Items = syncItems(nil, newOutlineDoc(state.CurrentDiff), false)
		for _, it := range before {
			switch {
			case it.Wants == "" || it.Was == nil:
			case it.Lost:
				it.Rewritten, it.Tried = false, ""
				e.Gone = append(slices.Clone(e.Gone), it)
			case it.At < len(e.Items): // the outline is up to the document, so this is its section
				e.Items[it.At].Says, e.Items[it.At].Wants = it.Wants, it.Wants
			}
		}
		e.Gen++
		return true
	})
}

// changeOutline is one edit of the outline, by the owner, before it is sent. Each
// button on the page sends all text fields, so what was typed just before it is
// part of the edit.
func (c *HandcarController) changeOutline(state HandcarState, ctx *livetemplate.Context, fn func(e *OutlineEdit) bool) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	err := c.saveOutline(&state, func(e *OutlineEdit, doc outlineDoc) bool {
		if e.SentAt != "" { // a tab that has not seen it go
			return false
		}
		typed := state.takeFields(e, ctx)
		return fn(e) || typed
	})
	return state, err
}

// changeItem is changeOutline for the section that the button is on.
func (c *HandcarController) changeItem(state HandcarState, ctx *livetemplate.Context, fn func(e *OutlineEdit, i int) bool) (HandcarState, error) {
	return c.changeOutline(state, ctx, func(e *OutlineEdit) bool {
		i := itemAt(e.Items, ctx.GetString("item"))
		return i >= 0 && fn(e, i)
	})
}

// fileTag names a document in the names of its text fields. A field that the page
// still sends after the reviewer opened another document is not of that one.
func fileTag(file string) string { return strconv.FormatUint(uint64(hash32(file)), 36) }

// typedField is a text field as typed, on one line. The page sends text that
// reads as a number or as true as such.
func typedField(ctx *livetemplate.Context, name string, most int) (string, bool) {
	if ctx == nil || !ctx.Has(name) {
		return "", false
	}
	text := ""
	switch v := ctx.Get(name).(type) {
	case string:
		text = v
	case float64:
		text = strconv.FormatFloat(v, 'f', -1, 64)
	case nil:
	default:
		text = fmt.Sprint(v)
	}
	r := []rune(normLine(text))
	return string(r[:min(len(r), most)]), true
}

// takeFields takes the text fields that came with an action: h-<tag>-<id> is the
// heading of an item and s-<tag>-<id> its line. It reports whether one changed it.
func (s HandcarState) takeFields(e *OutlineEdit, ctx *livetemplate.Context) bool {
	leads, tag := s.outlineLeads(), fileTag(s.CurrentDiff.Path)+"-"
	changed := false
	for i := range e.Items {
		it := &e.Items[i]
		before := *it
		if h, ok := typedField(ctx, "h-"+tag+it.ID, maxSays); ok {
			it.Heading = cmp.Or(h, it.Source, it.Heading)
		}
		if line, ok := typedField(ctx, "s-"+tag+it.ID, 2*maxSays); ok {
			shown, _ := s.shownLine(*it, leads)
			plain := *it
			plain.Says, plain.Rewritten, plain.Wants = "", false, ""
			now, _ := s.shownLine(plain, leads)
			switch {
			case line == normLine(shown): // as the page has it
			case !it.inDoc():
				it.Says, it.Rewritten = line, it.Lost && line != ""
				if line == "" {
					it.Wants = ""
				}
			case line != "" && line == it.Wants:
				it.Says, it.Rewritten, it.Tried = line, false, ""
			case line == "" || line == normLine(now):
				it.Says, it.Rewritten, it.Wants, it.Tried = "", false, "", ""
			default:
				it.Says, it.Rewritten = line, true
			}
		}
		changed = changed || it.Heading != before.Heading || it.Says != before.Says || it.Rewritten != before.Rewritten || it.Wants != before.Wants
	}
	return changed
}

// SetOutlineItem saves what is typed in a field, while it is typed.
//
// It comes a moment after the last letter, and the reviewer can have opened another
// document by then: the field says which one it is of.
func (c *HandcarController) SetOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if file := ctx.GetString("file"); file != "" && (file != state.SelectedFile || state.ViewingVersion) {
		diff, err := c.loadDiffFor(&state, file)
		if err != nil {
			return state, err
		}
		there := state // only to save in: this tab stays where it is
		there.SelectedFile, there.ViewingVersion, there.Editing = file, false, false
		c.showDiff(&there, diff)
		_, err = c.changeOutline(there, ctx, func(*OutlineEdit) bool { return false })
		return state, err
	}
	return c.changeOutline(state, ctx, func(*OutlineEdit) bool { return false })
}

// MoveOutlineItem moves a section one place, dir "up" or "down".
func (c *HandcarController) MoveOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		e.Items = moveItem(e.Items, i, ctx.GetString("dir") == "up")
		return true
	})
}

// JoinOutlineItem joins a section to the one above it. What was joined to it goes
// along.
func (c *HandcarController) JoinOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		roots := outRoots(e.Items)
		k := joinTarget(e.Items, roots, i)
		if roots[i] >= 0 || k < 0 {
			return false
		}
		rejoin(e.Items, i, e.Items[k].ID)
		e.Items[i].Joined = e.Items[k].ID
		return true
	})
}

// cutItem cuts a section with its parts. One that is not in the document goes.
func cutItem(items []OutlineItem, i int) []OutlineItem {
	rejoin(items, i, "")
	if !items[i].inDoc() {
		return slices.Delete(slices.Clone(items), i, i+1)
	}
	items[i].Cut, items[i].Joined = true, ""
	return items
}

// CutOutlineItem cuts a section.
func (c *HandcarController) CutOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		e.Items = cutItem(e.Items, i)
		return true
	})
}

// RestoreOutlineItem takes back a cut or a join.
func (c *HandcarController) RestoreOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		e.Items[i].Cut, e.Items[i].Joined = false, ""
		return true
	})
}

// AddOutlineItem adds a section at the end, at the level that the document's
// sections have.
func (c *HandcarController) AddOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeOutline(state, ctx, func(e *OutlineEdit) bool {
		many := map[int]int{}
		for _, it := range e.Items {
			many[it.Level]++
		}
		level := 2
		for l := 1; l <= 6; l++ {
			if many[l] > 1 {
				level = l
				break
			}
		}
		e.Items = append(e.Items, OutlineItem{ID: itemID(lastID(e.Items) + 1), Heading: "New section", Level: level})
		return true
	})
}

// SendOutline asks the agent to make the document match. Asked again, it sends the
// same request with what does not match yet: a request made from a document that is
// half changed can say another thing than the reviewer did.
func (c *HandcarController) SendOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.mayOutline() || state.outlinePending() || state.OutlineBehind {
		return state, nil
	}
	// Two tabs can send at once: the second one finds the first one's request.
	c.outlineSend.Lock()
	defer c.outlineSend.Unlock()
	if c.applyOutlineEdit(&state); state.OutlineQueued {
		return state, nil
	}
	request := fileComment(state, csv.RequestRestructure, "")
	var text uint32 // of the document, when it is sent for the first time
	err := c.saveOutline(&state, func(e *OutlineEdit, doc outlineDoc) bool {
		typed := e.SentAt == "" && state.takeFields(e, ctx)
		if e.SentAt == "" {
			request.Body, text = restructureBody(state, e.Items), doc.hash()
		} else if notes := matchOutline(e, doc).notes; len(notes) > 0 {
			request.Body = c.againBody(e.Body, notes)
		}
		return typed
	})
	if err != nil {
		return state, err
	}
	if request.Body == "" {
		state.Flash = "The outline has no changes to send"
		return state, nil
	}
	// The request is written first. An outline that is sent and has no request is one
	// that was taken back, and another tab would undo it at once.
	if state, err = c.appendQueued(state, request); err != nil {
		return state, err
	}
	err = c.saveOutline(&state, func(e *OutlineEdit, _ outlineDoc) bool {
		if e.SentAt == "" {
			e.Body, e.Text = request.Body, text
			e.keepLines(true)
		}
		e.SentAt, e.Request, e.Matched = time.Now().UTC().Format(time.RFC3339), request.ID, 0
		return true
	})
	if err != nil {
		return state, err
	}
	state.OutlineEditing = false
	c.reapplyChecks(&state)
	return state, nil
}

// keepLines makes the lines that the reviewer wrote those to check. sent: the agent
// gets them now, also those of the sections that are to be added.
func (e *OutlineEdit) keepLines(sent bool) {
	roots := outRoots(e.Items)
	for i := range e.Items {
		it := &e.Items[i]
		if sent {
			it.Prior = it.Wants
		}
		if roots[i] < 0 && it.Says != "" && (it.Rewritten || (sent && it.Was == nil)) {
			if it.Tried = it.Says; sent {
				it.Wants, it.Tried = it.Says, ""
			}
		}
	}
}

// takeBack undoes what sending the outline made of the lines: the agent did nothing
// for them.
func (e *OutlineEdit) takeBack() {
	for i := range e.Items {
		e.Items[i].Wants = e.Items[i].Prior
	}
}

// againBody is a request that was not done in full.
func (c *HandcarController) againBody(body string, notes []string) string {
	return fmt.Sprintf("The document does not match the reviewer's outline yet. handcar compared them and found:\n\n- %s\n\n"+
		"Put that right, and leave what is done. Below is the request again. Its line numbers are those of the document before your first change. "+
		"If text was lost, take it from the document as it was then: git has it, or the copies in `%s`.\n\n---\n\n%s",
		strings.Join(notes, "\n- "), filepath.Join(filepath.Dir(c.CSVPath), "versions"), body)
}

// named is a section in the request: with its line, because two can have one name.
func (it OutlineItem) named() string {
	if !it.inDoc() {
		return fmt.Sprintf("“%s”", cmp.Or(it.Source, it.Heading))
	}
	return fmt.Sprintf("“%s” (line %d)", it.Source, it.Was.from)
}

// restructureBody is the request for an outline that is up to the document: each
// change, then the whole outline. It is "" when there is no change.
func restructureBody(state HandcarState, items []OutlineItem) string {
	leads, moved, roots := state.outlineLeads(), itemsMoved(items), outRoots(items)
	var changes, outline strings.Builder
	change := func(format string, args ...any) { fmt.Fprintf(&changes, "- "+format+"\n", args...) }
	last := "" // the section that stays before this one
	for i, it := range items {
		where := "at the start"
		if last != "" {
			where = "after " + last
		}
		parts := ""
		if itemEnd(items, i) > i+1 {
			parts = ", with its parts,"
		}
		switch {
		case it.Cut:
			change("Cut %s%s from the document.", it.named(), parts)
		case it.Joined != "":
			change("Join %s%s into %s: one section with no headings inside for what came in, and with nothing said twice.", it.named(), parts, items[itemAt(items, it.Joined)].named())
		case roots[i] >= 0:
		case it.Lost:
			text := "with the text that it had"
			if len(it.With) > 0 {
				text += ", and with the text of “" + strings.Join(it.With, "”, “") + "”"
			}
			if it.Heading != it.Source {
				text += fmt.Sprintf(", under the heading “%s”", it.Heading)
			}
			if it.Rewritten {
				text += ", changed so that its point is: " + it.Says
			}
			change("Bring back %s, %s: it is not in the document any more. Take it %s", it.named(), where, text)
		case it.Was == nil:
			change("Add a section %s, %s. What it says, in your words: %s", it.named(), where, cmp.Or(it.Says, "what its heading says"))
		default:
			if moved[i] {
				change("Move %s%s so that it comes %s.", it.named(), parts, where)
			}
			if it.Level != it.Was.Level {
				change("Give %s the heading level that the outline below shows.", it.named())
			}
			if it.Heading != it.Source {
				change("Change the heading of %s to “%s”.", it.named(), it.Heading)
			}
			if it.Rewritten {
				change("Rewrite %s so that its point is: %s", it.named(), it.Says)
			}
		}
		if roots[i] < 0 {
			last = it.named()
			fmt.Fprintf(&outline, "%s %s\n", strings.Repeat("#", it.Level), it.Heading)
			if line, _ := state.shownLine(it, leads); line != "" {
				fmt.Fprintf(&outline, "  %s\n", line)
			}
		}
	}
	if changes.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("Change %q so that it matches the reviewer's outline. Edit the document directly, in one pass. The line numbers are those of the document as it is now.\n\n"+
		"What to change:\n\n%s\nThe whole outline, in order, with what each section says:\n\n%s\n"+
		"Rules:\n\n"+
		"- Keep the headings as they are in the outline, at these levels and in this order. handcar compares them when you are done.\n"+
		"- Move the text of a section with it. Do not change a section that is not in the list, except where a change makes a sentence or a link in it wrong, or puts a term before the text that explains it.\n"+
		"- A line of the outline is the point of a section, not its text. A rewritten section opens with that point, and its other facts stay under it.\n"+
		"- If a line is not true, do not write it. Write what comes closest and is true, and say so in your reply.\n"+
		"- If a heading does not fit its section any more, because of a join say, keep the heading and say so in your reply.\n"+
		"- If the document holds a change already, leave it as it is.\n"+
		"- Lose no fact that the reviewer did not cut. If one has no place any more, say so in your reply.\n"+
		"- Then send a line with `handcar outline` for each section whose text changed. Where the reviewer wrote the line and it is true, send theirs. Then mark this request done and reply with what you did.\n",
		state.SelectedFile, changes.String(), outline.String())
}

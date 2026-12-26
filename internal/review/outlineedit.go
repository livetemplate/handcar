package review

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/csv"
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

func outlineEditsPath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), OutlineEditsFileName)
}

// OutlineEdit is the reviewer's outline of one document.
type OutlineEdit struct {
	Items []OutlineItem `json:"items"`
	// Known is the items' SectionRef.Known, once.
	Known []uint32 `json:"known,omitempty"`
	// SentAt is when the agent was asked to make the document match, or "".
	SentAt string `json:"sent_at,omitempty"`
	// Gen names the text fields on the page: a new one empties what was typed.
	Gen int `json:"gen,omitempty"`
}

// OutlineItem is one section in the reviewer's order.
type OutlineItem struct {
	ID string `json:"id"`
	// Was is the section of the document, nil for one that the reviewer added, and
	// At is its place there.
	Was     *SectionRef `json:"was,omitempty"`
	At      int         `json:"at"`
	Heading string      `json:"heading"`
	Level   int         `json:"level"`
	Says    string      `json:"says,omitempty"` // the reviewer's line, "" for none
	// Rewritten: the line is a change that the document does not hold yet.
	Rewritten bool   `json:"rewritten,omitempty"`
	Cut       bool   `json:"cut,omitempty"`
	Joined    string `json:"joined,omitempty"` // the ID of the section it goes into
	// Pushed: the reviewer moved this one. When two sections change places, either
	// can be the one that moved, and the page names this one.
	Pushed bool `json:"pushed,omitempty"`
}

func loadOutlineEdits(csvPath string) map[string]*OutlineEdit {
	all := library.ReadJSON[map[string]*OutlineEdit](outlineEditsPath(csvPath))
	for _, e := range all {
		if e != nil {
			e.spreadKnown()
		}
	}
	return all
}

func (e *OutlineEdit) spreadKnown() {
	for _, it := range e.Items {
		if it.Was != nil {
			it.Was.Known = e.Known
		}
	}
}

// saveOutline changes the outline of the open document, on disk first: another
// tab can have changed it since this one read it. fn returns false to change
// nothing.
func (c *HandcarController) saveOutline(state *HandcarState, fn func(e *OutlineEdit) (bool, error)) error {
	if !state.IsMarkdown() || state.ViewingVersion || !state.AgentMode {
		return errors.New("the open file has no outline to edit")
	}
	file := state.CurrentDiff.Path
	sections := sectionsOf(state.CurrentDiff)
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
			e.Items = syncItems(e.Items, sections)
		}
		ok, err := fn(e)
		if !ok || err != nil {
			return false, err
		}
		if len(e.Items) == 0 && e.SentAt == "" && e.Gen == 0 {
			delete(*all, file)
			return true, nil
		}
		e.Known = nil
		for i, it := range e.Items {
			if it.Was != nil {
				ref := *it.Was
				e.Known, ref.Known = ref.Known, nil
				e.Items[i].Was = &ref
			}
		}
		return true, nil
	})
	c.applyOutline(state)
	return err
}

// itemAt is the place of an item, or -1.
func itemAt(items []OutlineItem, id string) int {
	return slices.IndexFunc(items, func(it OutlineItem) bool { return it.ID == id })
}

func newItem(items []OutlineItem) string {
	n := 0
	for _, it := range items {
		var k int
		if _, err := fmt.Sscanf(it.ID, "o%d", &k); err == nil {
			n = max(n, k)
		}
	}
	return fmt.Sprintf("o%d", n+1)
}

// placeItems finds each item's section in the document: its place, or -1. A
// section that already has the heading the reviewer gave is the one, else it is
// found as compareSections finds it.
func placeItems(items []OutlineItem, sections []*SectionRef) []int {
	place := make([]int, len(items))
	taken := make([]bool, len(sections))
	for i := range place {
		place[i] = -1
	}
	for i, it := range items {
		if it.Was != nil && it.Heading == it.Was.Heading {
			continue
		}
		found := -1
		for k, s := range sections {
			if !taken[k] && s.Heading == it.Heading {
				if found >= 0 {
					found = -1
					break
				}
				found = k
			}
		}
		if found >= 0 && !it.Cut && it.Joined == "" {
			place[i], taken[found] = found, true
		}
	}
	// The others in the order of the document, as pairSections reads them.
	var order []int
	for i, it := range items {
		if it.Was != nil && place[i] < 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return items[a].At - items[b].At })
	was := make([]*SectionRef, len(order))
	for i, k := range order {
		was[i] = items[k].Was
	}
	var free []*SectionRef
	var at []int
	for k, s := range sections {
		if !taken[k] {
			free, at = append(free, s), append(at, k)
		}
	}
	to, _ := pairSections(was, free)
	for i, k := range order {
		if to[i] >= 0 {
			place[k] = at[to[i]]
		}
	}
	return place
}

// syncItems brings an outline up to a document that has changed since. A section
// that is gone goes, unless the reviewer wrote something for it: then it is one
// to add. A new one comes after the section that it follows.
func syncItems(items []OutlineItem, sections []*SectionRef) []OutlineItem {
	place := placeItems(items, sections)
	out := make([]OutlineItem, 0, len(sections))
	kept := map[string]bool{}
	has := make([]bool, len(sections))
	for i, it := range items {
		switch k := place[i]; {
		case k >= 0:
			if it.Was == nil || it.Heading == it.Was.Heading {
				it.Heading = sections[k].Heading
			}
			it.Was, it.At, it.Level = sections[k], k, sections[k].Level
			has[k] = true
		case it.Was == nil:
		case it.Cut || it.Joined != "" || (!it.Rewritten && it.Heading == it.Was.Heading):
			continue
		default:
			it.Was, it.At = nil, 0
		}
		kept[it.ID] = true
		out = append(out, it)
	}
	for i := range out {
		if out[i].Joined != "" && !kept[out[i].Joined] {
			out[i].Joined = ""
		}
	}
	for k, s := range sections {
		if has[k] {
			continue
		}
		at := 0
		if k > 0 {
			at = slices.IndexFunc(out, func(it OutlineItem) bool { return it.Was != nil && it.At == k-1 }) + 1
		}
		out = slices.Insert(out, at, OutlineItem{ID: newItem(append(slices.Clone(items), out...)), Was: s, At: k, Heading: s.Heading, Level: s.Level})
	}
	return out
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

// itemsOut is, for each item, whether it leaves the document as a section of its
// own: it or one that it is a part of is cut or joined to another.
func itemsOut(items []OutlineItem) []bool {
	out := make([]bool, len(items))
	for i := 0; i < len(items); i++ {
		if !items[i].Cut && items[i].Joined == "" {
			continue
		}
		for k := i; k < itemEnd(items, i); k++ {
			out[k] = true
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

// itemsMoved is, for each item that stays in the document, whether it stands in
// another place there: the fewest that explain the order.
func itemsMoved(items []OutlineItem) []bool {
	out, gone := make([]bool, len(items)), itemsOut(items)
	groups := map[int][]int{} // the item they are under → its sections
	var above []int
	for i, it := range items {
		for len(above) > 0 && items[above[len(above)-1]].Level >= it.Level {
			above = above[:len(above)-1]
		}
		up := -1
		if len(above) > 0 {
			up = above[len(above)-1]
		}
		if it.Was != nil && !gone[i] {
			groups[up] = append(groups[up], i)
		}
		above = append(above, i)
	}
	for _, g := range groups {
		for _, i := range outOfOrder(g, func(i int) int { return items[i].At }, func(i int) int { return items[i].weight() }) {
			out[i] = true
		}
	}
	return out
}

// OutlineRowEdit is one section as the edit list shows it.
type OutlineRowEdit struct {
	ID, Key       string // Key also names the text fields
	Heading, Says string
	Level         int
	Changes       string // "moved · new line", or ""
	Out           bool   // cut or joined, itself or with the one above it
	CanBack       bool   // its own cut or join can be taken back
	Up, Down      bool
	Join, Cut     bool
	Stale         bool
}

// ShowOutlineEdit reports whether the outline is being edited.
func (s HandcarState) ShowOutlineEdit() bool {
	return s.OutlineEditing && s.CanEditOutline() && s.ShowOutline() && (s.OutlineEdit == nil || s.OutlineEdit.SentAt == "")
}

// CanEditOutline: there is an agent to change the document, which is the one on
// disk, and the reviewer is not a guest.
func (s HandcarState) CanEditOutline() bool {
	return s.AgentMode && !s.Guest() && !s.ViewingVersion && s.CanOutline()
}

// outlineItems is the outline as it is now, before or after the first edit.
func (s HandcarState) outlineItems() []OutlineItem {
	var items []OutlineItem
	if s.OutlineEdit != nil {
		items = s.OutlineEdit.Items
	}
	return syncItems(items, sectionsOf(s.CurrentDiff))
}

// shownLine is the line of an item: the reviewer's when it is a change, else
// what the agent says now, else the reviewer's earlier one, else the first
// sentence.
func (s HandcarState) shownLine(it OutlineItem, leads map[int]string) (line string, stale bool) {
	if it.Rewritten || it.Was == nil {
		return it.Says, false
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

// OutlineEditRows is the edit list.
func (s HandcarState) OutlineEditRows() []OutlineRowEdit {
	if !s.ShowOutlineEdit() {
		return nil
	}
	items := s.outlineItems()
	leads, moved, gone := s.outlineLeads(), itemsMoved(items), itemsOut(items)
	gen := 0
	if s.OutlineEdit != nil {
		gen = s.OutlineEdit.Gen
	}
	out := make([]OutlineRowEdit, len(items))
	for i, it := range items {
		r := OutlineRowEdit{ID: it.ID, Key: fmt.Sprintf("%s-%d", it.ID, gen), Heading: it.Heading, Level: it.Level, Out: gone[i], CanBack: it.Cut || it.Joined != ""}
		r.Says, r.Stale = s.shownLine(it, leads)
		r.Changes = strings.Join(itemChanges(items, i, moved[i]), " · ")
		if !gone[i] {
			r.Up, r.Down = itemBefore(items, i) >= 0, itemAfter(items, i) >= 0
			r.Join = joinTarget(items, gone, i) >= 0
			r.Cut = i > 0 || itemEnd(items, i) < len(items) // not the title of all of it
		}
		out[i] = r
	}
	return out
}

func joinTarget(items []OutlineItem, gone []bool, i int) int {
	for k := itemBefore(items, i); k >= 0; k = itemBefore(items, k) {
		if !gone[k] {
			return k
		}
	}
	return -1
}

func itemChanges(items []OutlineItem, i int, moved bool) []string {
	it := items[i]
	if it.Cut {
		return []string{"cut"}
	}
	if k := itemAt(items, it.Joined); it.Joined != "" && k >= 0 {
		return []string{fmt.Sprintf("joined to “%s”", items[k].Heading)}
	}
	var out []string
	if it.Was == nil {
		return append(out, "new")
	}
	if moved {
		out = append(out, "moved")
	}
	if it.Heading != it.Was.Heading {
		out = append(out, fmt.Sprintf("was “%s”", it.Was.Heading))
	}
	if it.Rewritten {
		out = append(out, "new line")
	}
	return out
}

// OutlineChangeCount is how many sections of the outline have a change.
func (s HandcarState) OutlineChangeCount() int {
	n := 0
	for _, r := range s.OutlineEditRows() {
		if r.Changes != "" {
			n++
		}
	}
	return n
}

// OutlineBar is what stands above the Outline when there is an agent.
type OutlineBar struct {
	Text  string   // what is so
	Notes []string // what does not match
	Write bool     // offer to ask for the lines
	Edit  bool
	Again bool // offer to send the outline again
}

// maxOutlineNotes bounds what the bar lists of a document that does not match.
const maxOutlineNotes = 5

// OutlineBar is nil when the Outline is not on or cannot be edited.
func (s HandcarState) OutlineBar() *OutlineBar {
	if !s.ShowOutline() || !s.CanEditOutline() || s.ShowOutlineEdit() {
		return nil
	}
	if !s.openRequest(csv.RequestRestructure, s.SelectedFile).IsZero() {
		return &OutlineBar{Text: "Your agent is changing the document to match your outline."}
	}
	b := &OutlineBar{Edit: true}
	if s.OutlineEdit != nil && s.OutlineEdit.SentAt != "" {
		ok, all, notes := matchOutline(s.OutlineEdit.Items, sectionsOf(s.CurrentDiff))
		b.Text = fmt.Sprintf("%d of %d sections are where you put them.", ok, all)
		if len(notes) == 0 {
			b.Text = "The headings match your outline."
		}
		if more := len(notes) - maxOutlineNotes; more > 0 {
			notes = append(notes[:maxOutlineNotes], fmt.Sprintf("And %d more.", more))
		}
		b.Notes, b.Again = notes, len(notes) > 0
		return b
	}
	if !s.openRequest(csv.RequestOutline, s.SelectedFile).IsZero() {
		b.Text = "Your agent is writing one line for each section."
		return b
	}
	need := len(s.outlineMissing())
	b.Write = need > 0
	switch {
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

// matchOutline compares the headings of a document with the outline that was
// sent: how many of its sections are in their place, of how many, and what is
// wrong with the others.
func matchOutline(items []OutlineItem, sections []*SectionRef) (ok, all int, notes []string) {
	place, gone := placeItems(items, sections), itemsOut(items)
	var here []int
	for i, it := range items {
		k := place[i]
		if gone[i] {
			if k >= 0 && it.Was != nil && sections[k].Heading == it.Was.Heading {
				notes = append(notes, fmt.Sprintf("“%s” is still in the document.", it.Was.Heading))
			}
			continue
		}
		all++
		switch {
		case k < 0:
			notes = append(notes, fmt.Sprintf("“%s” is not in the document.", it.Heading))
			continue
		case sections[k].Heading != it.Heading:
			notes = append(notes, fmt.Sprintf("“%s” is not called “%s”.", sections[k].Heading, it.Heading))
		default:
			ok++
		}
		here = append(here, i)
	}
	for _, i := range outOfOrder(here, func(i int) int { return place[i] }, func(i int) int { return items[i].weight() }) {
		if sections[place[i]].Heading == items[i].Heading {
			ok--
		}
		notes = append(notes, fmt.Sprintf("“%s” is in another place.", items[i].Heading))
	}
	return ok, all, notes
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
	var b strings.Builder
	fmt.Fprintf(&b, "Say in one line what each of these sections of `%s` says, for the reviewer's outline. Do not edit the document.\n\n", state.SelectedFile)
	for _, s := range missing {
		fmt.Fprintf(&b, "- line %d: %s\n", s.from, s.Heading)
	}
	fmt.Fprintf(&b, "\nRead the text of each section first. Write what it tells the reader, not what it is about: \"The queue can fill up when workers are slow\", not \"Risks of the queue\". Use at most %d characters for a line. Send them with:\n\n"+
		"    handcar outline --out \"%s\" <<'JSON'\n    {\"file\": \"%s\", \"sections\": [{\"line\": %d, \"says\": \"…\"}]}\n    JSON\n\nThen mark this request done.", maxSays, filepath.Dir(c.CSVPath), state.SelectedFile, missing[0].from)
	return c.queueRequest(state, csv.RequestOutline, b.String())
}

// EditOutline opens the edit list. An outline that the document matches starts
// again from the document, and keeps the reviewer's lines.
func (c *HandcarController) EditOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.CanEditOutline() || !state.openRequest(csv.RequestRestructure, state.SelectedFile).IsZero() {
		return state, nil
	}
	sections := sectionsOf(state.CurrentDiff)
	err := c.saveOutline(&state, func(e *OutlineEdit) (bool, error) {
		if e.SentAt == "" {
			return false, nil
		}
		if _, _, notes := matchOutline(e.Items, sections); len(notes) == 0 {
			for i := range e.Items {
				e.Items[i].Rewritten = false
			}
		}
		e.Items, e.SentAt = syncItems(e.Items, sections), ""
		e.Gen++
		return true, nil
	})
	state.OutlineEditing = true
	return state, err
}

// StopOutline closes the edit list and keeps what was changed in it.
func (c *HandcarController) StopOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state.OutlineEditing = false
	return state, nil
}

// ResetOutline forgets every change of the outline.
func (c *HandcarController) ResetOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeOutline(state, ctx, func(e *OutlineEdit) bool {
		e.Items = nil
		e.Gen++
		return true
	})
}

// changeOutline is one edit of the outline, by the owner, before it is sent.
func (c *HandcarController) changeOutline(state HandcarState, ctx *livetemplate.Context, fn func(e *OutlineEdit) bool) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	err := c.saveOutline(&state, func(e *OutlineEdit) (bool, error) {
		if e.SentAt != "" { // a tab that has not seen it go
			return false, nil
		}
		return fn(e), nil
	})
	return state, err
}

// changeItem is changeOutline for the section that the page names.
func (c *HandcarController) changeItem(state HandcarState, ctx *livetemplate.Context, fn func(e *OutlineEdit, i int) bool) (HandcarState, error) {
	return c.changeOutline(state, ctx, func(e *OutlineEdit) bool {
		i := itemAt(e.Items, ctx.GetString("item"))
		return i >= 0 && fn(e, i)
	})
}

// typedLine is typed text as the outline keeps it.
func typedLine(s string, most int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	return string(r[:min(len(r), most)])
}

// setItem takes the text of an item's two fields as typed. It reports whether
// that changed the item.
func (s HandcarState) setItem(it *OutlineItem, leads map[int]string, heading, says string, hasHeading, hasSays bool) bool {
	before := *it
	if hasHeading {
		if h := typedLine(heading, maxSays); h != "" {
			it.Heading = h
		} else if it.Was != nil {
			it.Heading = it.Was.Heading
		}
	}
	if hasSays {
		line := typedLine(says, 2*maxSays)
		plain := *it
		plain.Says, plain.Rewritten = "", false
		now, _ := s.shownLine(plain, leads)
		switch {
		case it.Was == nil:
			it.Says = line
		case line == "" || line == now:
			it.Says, it.Rewritten = "", false
		case line != it.Says:
			it.Says, it.Rewritten = line, true
		}
	}
	return *it != before
}

// SetOutlineItem saves what is typed in a field, while it is typed. The field is
// called h-<id> for the heading and s-<id> for the line.
func (c *HandcarController) SetOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	leads := state.outlineLeads()
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		id := e.Items[i].ID
		return state.setItem(&e.Items[i], leads, ctx.GetString("h-"+id), ctx.GetString("s-"+id), ctx.Has("h-"+id), ctx.Has("s-"+id))
	})
}

// MoveOutlineItem moves a section one place, dir "up" or "down".
func (c *HandcarController) MoveOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		e.Items = moveItem(e.Items, i, ctx.GetString("dir") == "up")
		return true
	})
}

// JoinOutlineItem joins a section to the one above it.
func (c *HandcarController) JoinOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		gone := itemsOut(e.Items)
		k := joinTarget(e.Items, gone, i)
		if gone[i] || k < 0 {
			return false
		}
		freeJoined(e.Items, i)
		e.Items[i].Joined = e.Items[k].ID
		return true
	})
}

// freeJoined takes back each join to an item, or to a part of it, that goes.
func freeJoined(items []OutlineItem, i int) {
	for k := i; k < itemEnd(items, i); k++ {
		for j := range items {
			if items[j].Joined == items[k].ID {
				items[j].Joined = ""
			}
		}
	}
}

// CutOutlineItem cuts a section with its parts. One that the reviewer added goes.
func (c *HandcarController) CutOutlineItem(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	return c.changeItem(state, ctx, func(e *OutlineEdit, i int) bool {
		freeJoined(e.Items, i)
		if e.Items[i].Was == nil {
			e.Items = slices.Delete(slices.Clone(e.Items), i, i+1)
			return true
		}
		e.Items[i].Cut, e.Items[i].Joined = true, ""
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
		e.Items = append(e.Items, OutlineItem{ID: newItem(e.Items), Heading: "New section", Level: level})
		return true
	})
}

// SendOutline asks the agent to make the document match. The page sends the text
// fields with it, so that what was typed last goes too.
func (c *HandcarController) SendOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.CanEditOutline() || !state.openRequest(csv.RequestRestructure, state.SelectedFile).IsZero() {
		return state, nil
	}
	leads := state.outlineLeads()
	body := ""
	err := c.saveOutline(&state, func(e *OutlineEdit) (bool, error) {
		if e.SentAt == "" {
			for i := range e.Items {
				id := e.Items[i].ID
				state.setItem(&e.Items[i], leads, ctx.GetString("h-"+id), ctx.GetString("s-"+id), ctx.Has("h-"+id), ctx.Has("s-"+id))
			}
		}
		body = c.restructureBody(state, e.Items, leads)
		if body == "" {
			return true, nil // what was typed is kept
		}
		e.SentAt = time.Now().UTC().Format(time.RFC3339)
		return true, nil
	})
	if err != nil {
		return state, err
	}
	if body == "" {
		state.Flash = "The outline has no changes to send"
		return state, nil
	}
	if state, err = c.queueRequest(state, csv.RequestRestructure, body); err != nil {
		return state, errors.Join(err, c.saveOutline(&state, func(e *OutlineEdit) (bool, error) {
			e.SentAt = ""
			return true, nil
		}))
	}
	state.OutlineEditing = false
	return state, nil
}

// restructureBody is the request: each change, then the whole outline. It is ""
// when there is no change.
func (c *HandcarController) restructureBody(state HandcarState, items []OutlineItem, leads map[int]string) string {
	items = syncItems(items, sectionsOf(state.CurrentDiff))
	moved, gone := itemsMoved(items), itemsOut(items)
	var changes, outline strings.Builder
	last := "" // the section that stays before this one
	for i, it := range items {
		heading := it.Heading
		if it.Was != nil {
			heading = it.Was.Heading
		}
		where := "at the start"
		if last != "" {
			where = fmt.Sprintf("after “%s”", last)
		}
		line, _ := state.shownLine(it, leads)
		switch {
		case it.Cut:
			fmt.Fprintf(&changes, "- Cut “%s” and its parts.\n", heading)
		case it.Joined != "":
			fmt.Fprintf(&changes, "- Join “%s” into “%s”: one section, with no text said twice.\n", heading, items[itemAt(items, it.Joined)].Heading)
		case gone[i]:
		case it.Was == nil:
			fmt.Fprintf(&changes, "- Add a section “%s”, %s. It must say: %s\n", heading, where, cmp.Or(it.Says, "what its heading says"))
		default:
			if moved[i] {
				fmt.Fprintf(&changes, "- Move “%s”, with its parts, so that it comes %s.\n", heading, where)
			}
			if it.Heading != heading {
				fmt.Fprintf(&changes, "- Call “%s” “%s”.\n", heading, it.Heading)
			}
			if it.Rewritten {
				fmt.Fprintf(&changes, "- Rewrite “%s” so that it says: %s\n", it.Heading, it.Says)
			}
		}
		if !gone[i] {
			last = it.Heading
			fmt.Fprintf(&outline, "%s %s", strings.Repeat("#", it.Level), it.Heading)
			if line != "" {
				fmt.Fprintf(&outline, " — %s", line)
			}
			outline.WriteString("\n")
		}
	}
	if changes.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("Change `%s` so that it matches the reviewer's outline. Edit the document directly, in one pass.\n\n"+
		"What to change:\n\n%s\nThe whole outline, in order:\n\n%s\n"+
		"Rules:\n\n"+
		"- Keep the headings exactly as they are in the outline, in this order. handcar compares them when you are done.\n"+
		"- Move the text of a section with it. Do not change a section that is not in the list, except where a change makes a sentence or a link in it wrong.\n"+
		"- If the document holds a change already, leave it as it is.\n"+
		"- Lose no fact that the reviewer did not cut. When a shorter section leaves one out, say so in your reply.\n"+
		"- Then send the lines of the sections that changed with `handcar outline`, mark this request done and reply with what you did.\n",
		state.SelectedFile, changes.String(), outline.String())
}

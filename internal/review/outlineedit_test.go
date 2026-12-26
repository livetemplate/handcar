package review

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/csv"
)

const planDoc = `# Plan

We move email to a queue.

## Design

Workers take one job.

### Retries

Five tries.

## Costs

One server.

## Risks

The queue can be full.
`

func outlineEditReview(t *testing.T) (*HandcarController, HandcarState) {
	t.Helper()
	c, st := outlineReview(t, planDoc)
	c.AgentMode = true
	st = remount(t, c, st)
	st, err := c.ToggleOutline(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err = c.EditOutline(st, nil)
	if err != nil || !st.ShowOutlineEdit() {
		t.Fatalf("the outline does not open for an edit: %v", err)
	}
	return c, st
}

func remount(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
	t.Helper()
	st, err := c.Mount(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func writePlan(t *testing.T, c *HandcarController, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.RepoPath, "plan.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// editRows is the edit list as text: "Risks <the queue...> [moved]".
func editRows(st HandcarState) string {
	var out []string
	for _, r := range st.OutlineEditRows() {
		s := strings.Repeat("#", r.Level) + " " + r.Heading + " <" + r.Says + ">"
		if r.Changes != "" {
			s += " [" + r.Changes + "]"
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

type itemAction func(HandcarState, *livetemplate.Context) (HandcarState, error)

// act does an action on the section that has a heading.
func act(t *testing.T, st HandcarState, do itemAction, heading string, data map[string]any) HandcarState {
	t.Helper()
	if data == nil {
		data = map[string]any{}
	}
	for _, r := range st.OutlineEditRows() {
		if r.Heading != heading {
			continue
		}
		data["item"] = r.ID
		for _, k := range []string{"h", "s"} {
			if v, ok := data[k]; ok {
				data[k+"-"+r.ID] = v
			}
		}
		st, err := do(st, regionCtx("x", data))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	t.Fatalf("no section %q in\n%s", heading, editRows(st))
	return st
}

func wantRows(t *testing.T, when string, st HandcarState, want string) {
	t.Helper()
	if got := editRows(st); got != want {
		t.Errorf("%s:\n%s\nwant\n%s", when, got, want)
	}
}

func TestOutlineEdit_MoveTakesTheParts(t *testing.T) {
	c, st := outlineEditReview(t)
	wantRows(t, "at first", st, `# Plan <We move email to a queue.>
## Design <Workers take one job.>
### Retries <Five tries.>
## Costs <One server.>
## Risks <The queue can be full.>`)
	st = act(t, st, c.MoveOutlineItem, "Design", map[string]any{"dir": "down"})
	wantRows(t, "Design down", st, `# Plan <We move email to a queue.>
## Costs <One server.>
## Design <Workers take one job.> [moved]
### Retries <Five tries.>
## Risks <The queue can be full.>`)
	st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
	st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
	wantRows(t, "Risks up twice", st, `# Plan <We move email to a queue.>
## Risks <The queue can be full.> [moved]
## Costs <One server.>
## Design <Workers take one job.> [moved]
### Retries <Five tries.>`)
	for _, r := range st.OutlineEditRows() {
		if (r.Heading == "Plan" || r.Heading == "Retries") && (r.Up || r.Down) || r.Heading == "Risks" && r.Up || r.Heading == "Design" && r.Down {
			t.Errorf("%s has buttons to go where it cannot: %+v", r.Heading, r)
		}
	}
	// Back in the order of the document, there is no change left.
	st = act(t, st, c.MoveOutlineItem, "Design", map[string]any{"dir": "up"})
	st = act(t, st, c.MoveOutlineItem, "Design", map[string]any{"dir": "up"})
	st = act(t, st, c.MoveOutlineItem, "Costs", map[string]any{"dir": "up"})
	if n := st.OutlineChangeCount(); n != 0 {
		t.Errorf("%d changes in\n%s", n, editRows(st))
	}
}

func TestOutlineEdit_TextJoinCutAdd(t *testing.T) {
	c, st := outlineEditReview(t)
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": " Say what can\n go wrong. "})
	st = act(t, st, c.SetOutlineItem, "Costs", map[string]any{"h": "What it costs"})
	st = act(t, st, c.JoinOutlineItem, "What it costs", nil)
	st = act(t, st, c.CutOutlineItem, "Retries", nil)
	next, err := c.AddOutlineItem(st, regionCtx("x", nil))
	if err != nil {
		t.Fatal(err)
	}
	st = act(t, next, c.SetOutlineItem, "New section", map[string]any{"h": "Tests", "s": "How we test it."})
	const want = `# Plan <We move email to a queue.>
## Design <Workers take one job.>
### Retries <Five tries.> [cut]
## What it costs <One server.> [joined to “Design”]
## Risks <Say what can go wrong.> [new line]
## Tests <How we test it.> [new]`
	wantRows(t, "after the edits", st, want)

	// A reload, another tab and a restart have it too.
	wantRows(t, "after a reload", remount(t, c, st), want)
	fresh := HandcarState{Outline: true, OutlineEditing: true}
	wantRows(t, "in another tab", remount(t, c, fresh), want)

	// Taking it back.
	st = act(t, st, c.RestoreOutlineItem, "Retries", nil)
	st = act(t, st, c.CutOutlineItem, "Design", nil)
	wantRows(t, "Design cut", st, `# Plan <We move email to a queue.>
## Design <Workers take one job.> [cut]
### Retries <Five tries.>
## What it costs <One server.> [was “Costs”]
## Risks <Say what can go wrong.> [new line]
## Tests <How we test it.> [new]`)
	if r := st.OutlineEditRows()[2]; !r.Out || r.CanBack {
		t.Errorf("a part of a cut section: %+v", r)
	}
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "The queue can be full."})
	st = act(t, st, c.CutOutlineItem, "Tests", nil)
	if got := editRows(st); strings.Contains(got, "Tests") || strings.Contains(got, "new line") {
		t.Errorf("the added section or the old line stays:\n%s", got)
	}
	st, err = c.ResetOutline(st, regionCtx("x", nil))
	if err != nil || st.OutlineChangeCount() != 0 {
		t.Errorf("after starting over (%v):\n%s", err, editRows(st))
	}
}

// The document changes while the outline is edited: no edit is lost, and what is
// new or gone in the document is so in the outline.
func TestOutlineEdit_DocumentChangesUnderneath(t *testing.T) {
	c, st := outlineEditReview(t)
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "Say what can go wrong."})
	st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## Design\n\nWorkers take one job.\n\n## Limits\n\nTen a second.\n\n## Risks\n\nThe queue can be full.\n")
	st = remount(t, c, st)
	wantRows(t, "Costs and Retries gone, Limits new", st, `# Plan <We move email to a queue.>
## Design <Workers take one job.>
## Limits <Ten a second.>
## Risks <Say what can go wrong.> [new line]`)
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## Design\n\nWorkers take one job.\n")
	st = remount(t, c, st)
	wantRows(t, "Risks gone, with a line written for it", st, `# Plan <We move email to a queue.>
## Design <Workers take one job.>
## Risks <Say what can go wrong.> [new]`)
}

func TestOutlineEdit_WritesNoReviewedFile(t *testing.T) {
	c, st := outlineEditReview(t)
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"h": "Dangers", "s": "Say what can go wrong."})
	st = act(t, st, c.MoveOutlineItem, "Dangers", map[string]any{"dir": "up"})
	st = act(t, st, c.JoinOutlineItem, "Costs", nil)
	st = act(t, st, c.CutOutlineItem, "Design", nil)
	if _, err := c.SendOutline(st, regionCtx("x", nil)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(c.RepoPath, "plan.md")); string(b) != planDoc {
		t.Errorf("the document changed:\n%s", b)
	}
}

func TestRestructure_RequestSaysEachChange(t *testing.T) {
	c, st := outlineEditReview(t)
	if got, err := c.SendOutline(st, regionCtx("x", nil)); err != nil || len(got.Comments) != 0 || got.Flash == "" || !got.ShowOutlineEdit() {
		t.Errorf("an outline with no change was sent: %d comments, %v", len(got.Comments), err)
	}
	st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
	st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
	st = act(t, st, c.CutOutlineItem, "Retries", nil)
	st = act(t, st, c.JoinOutlineItem, "Costs", nil)
	// What was typed last comes with the button.
	id := ""
	for _, r := range st.OutlineEditRows() {
		if r.Heading == "Risks" {
			id = r.ID
		}
	}
	st, err := c.SendOutline(st, regionCtx("x", map[string]any{"h-" + id: "What can go wrong", "s-" + id: "The queue fills up."}))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Comments) != 1 || st.Comments[0].Request != csv.RequestRestructure || st.ShowOutlineEdit() {
		t.Fatalf("the request: %+v", st.Comments)
	}
	body := st.Comments[0].Body
	for _, want := range []string{
		"- Cut “Retries” and its parts.",
		"- Join “Costs” into “Design”",
		"- Move “Risks”, with its parts, so that it comes after “Plan”.",
		"- Call “Risks” “What can go wrong”.",
		"- Rewrite “What can go wrong” so that it says: The queue fills up.",
		"# Plan — We move email to a queue.\n## What can go wrong — The queue fills up.\n## Design — Workers take one job.\n\nRules",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the request does not hold %q:\n%s", want, body)
		}
	}
	if b := st.OutlineBar(); b == nil || b.Edit || !strings.Contains(b.Text, "is changing the document") {
		t.Errorf("while the agent works: %+v", b)
	}
	// Only one request at a time, and no edit of what was sent.
	if got, _ := c.SendOutline(st, regionCtx("x", nil)); len(got.Comments) != 1 {
		t.Error("a second request went out")
	}
	if got, _ := c.EditOutline(st, nil); got.ShowOutlineEdit() {
		t.Error("the outline opens while the agent works on it")
	}

	// Done, with one thing left.
	st.Comments[0].Processed = true
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## What can go wrong\n\nThe queue fills up.\n\n## Design\n\nWorkers take one job. One server.\n\n### Retries\n\nFive tries.\n")
	comments := st.Comments
	st = remount(t, c, st)
	st.Comments = comments
	b := st.OutlineBar()
	if b == nil || !b.Again || !b.Edit || b.Text != "3 of 3 sections are where you put them." || !slices.Equal(b.Notes, []string{"“Retries” is still in the document."}) {
		t.Fatalf("after the agent is done: %+v", b)
	}
	st, err = c.SendOutline(st, regionCtx("x", nil))
	if err != nil || len(st.Comments) != 2 || !strings.Contains(st.Comments[1].Body, "- Cut “Retries”") || strings.Contains(st.Comments[1].Body, "- Move “") {
		t.Fatalf("asking again (%v): %d comments\n%s", err, len(st.Comments), st.Comments[len(st.Comments)-1].Body)
	}

	// All done. The next edit starts from the document.
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## What can go wrong\n\nThe queue fills up.\n\n## Design\n\nWorkers take one job. One server.\n")
	comments = st.Comments
	comments[1].Processed = true
	st = remount(t, c, st)
	st.Comments = comments
	if b := st.OutlineBar(); b == nil || b.Again || b.Text != "The headings match your outline." {
		t.Errorf("when it matches: %+v", b)
	}
	st, err = c.EditOutline(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantRows(t, "the next edit", st, `# Plan <We move email to a queue.>
## What can go wrong <The queue fills up.>
## Design <Workers take one job.>`)
}

func TestOutlineMatch(t *testing.T) {
	sections := func(text string) []*SectionRef { return sectionsOf(textDiff(text)) }
	const before = "# P\n\np\n\n## A\n\na\n\n## B\n\nb\n\n## C\n\nc\n"
	start := syncItems(nil, sections(before)) // P A B C
	swapped := moveItem(start, 3, true)       // P A C B
	renamed := slices.Clone(start)
	renamed[1].Heading = "Alpha"
	cut := slices.Clone(start)
	cut[2].Cut = true
	for name, tc := range map[string]struct {
		items []OutlineItem
		now   string
		ok    int
		notes string
	}{
		"nothing to do":         {start, before, 4, ""},
		"moved":                 {swapped, "# P\n\np\n\n## A\n\na\n\n## C\n\nc\n\n## B\n\nb\n", 4, ""},
		"not moved":             {swapped, before, 3, "“C” is in another place."},
		"renamed":               {renamed, strings.Replace(before, "## A", "## Alpha", 1), 4, ""},
		"renamed and rewritten": {renamed, "# P\n\np\n\n## B\n\nb\n\n## Alpha\n\nother words\n\n## C\n\nc\n", 3, "“B” is in another place."},
		"not renamed":           {renamed, before, 3, "“A” is not called “Alpha”."},
		"cut":                   {cut, "# P\n\np\n\n## A\n\na\n\n## C\n\nc\n", 3, ""},
		"not cut":               {cut, before, 3, "“B” is still in the document."},
		"one is missing":        {start, "# P\n\np\n\n## A\n\na\n\n## B\n\nb\n", 3, "“C” is not in the document."},
	} {
		ok, all, notes := matchOutline(tc.items, sections(tc.now))
		if got := strings.Join(notes, " "); ok != tc.ok || got != tc.notes {
			t.Errorf("%s: %d of %d, %q; want %d, %q", name, ok, all, got, tc.ok, tc.notes)
		}
	}
}

func TestOutlineLines_FollowTheirSection(t *testing.T) {
	c, st := outlineReview(t, planDoc)
	c.AgentMode = true
	st = remount(t, c, st)
	o, err := NewOutlineLines("plan.md", planDoc, []SectionSays{{Line: 1, Says: " Email goes\nto a queue. "}, {Line: 13, Says: "It costs one server."}, {Line: 17, Says: "It can fill up."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := AppendJSONL(OutlinePath(c.CSVPath), o); err != nil {
		t.Fatal(err)
	}
	st, err = c.LLMStatusChanged(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	st.Outline = true
	leads := func(st HandcarState) string {
		var out []string
		for _, e := range sectionsOf(st.CurrentDiff) {
			r := st.OutlineRows()[markdownBlockKey(e.from, e.from)]
			out = append(out, fmt.Sprintf("%s: %s%s", e.Heading, r.Lead, map[bool]string{true: " (old)"}[r.Stale]))
		}
		return strings.Join(out, "; ")
	}
	if got, want := leads(st), "Plan: Email goes to a queue.; Design: Workers take one job.; Retries: Five tries.; Costs: It costs one server.; Risks: It can fill up."; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if b := st.OutlineBar(); b == nil || !b.Write || b.Text != "2 sections changed since your agent wrote the line." {
		t.Errorf("the bar: %+v", b)
	}
	// Risks moves up, Costs gets another text.
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## Risks\n\nThe queue can be full.\n\n## Costs\n\nTwo servers.\n")
	st = remount(t, c, st)
	if got, want := leads(st), "Plan: Email goes to a queue.; Risks: It can fill up.; Costs: It costs one server. (old)"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	st, err = c.RequestOutline(st, nil)
	if err != nil || len(st.Comments) != 1 || !strings.Contains(st.Comments[0].Body, "- line 9: Costs\n\nRead") {
		t.Errorf("the request (%v): %+v", err, st.Comments)
	}
	for _, bad := range [][]SectionSays{nil, {{Line: 2, Says: "x"}}, {{Line: 1, Says: " "}}, {{Line: 1, Says: strings.Repeat("x", maxSays+1)}}} {
		if _, err := NewOutlineLines("plan.md", planDoc, bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
}

// Whatever the reviewer presses and however the document changes, each section of
// the document is in the outline once.
func FuzzOutlineEdit(f *testing.F) {
	f.Add(planDoc, planDoc, []byte{0, 1, 9, 17, 26, 35, 44, 2, 3})
	f.Add("# A\n## B\n### C\n## B\n# D\n", "# D\n## B\n# A\n", []byte{8, 16, 1, 1, 1, 12, 25})
	f.Fuzz(func(t *testing.T, before, after string, ops []byte) {
		if len(before)+len(after) > 4000 || len(ops) > 60 {
			return
		}
		once := func(when string, items []OutlineItem, sections []*SectionRef) {
			seen, ids := map[int]int{}, map[string]bool{}
			for _, it := range items {
				if ids[it.ID] {
					t.Fatalf("%s: two items %s", when, it.ID)
				}
				ids[it.ID] = true
				if it.Was != nil {
					seen[it.At]++
				}
			}
			for k := range sections {
				if seen[k] != 1 {
					t.Fatalf("%s: section %d is there %d times", when, k, seen[k])
				}
			}
			itemsMoved(items)
			matchOutline(items, sections)
		}
		sections := sectionsOf(textDiff(before))
		items := syncItems(nil, sections)
		once("at first", items, sections)
		for _, op := range ops {
			if len(items) == 0 {
				break
			}
			i := int(op>>3) % len(items)
			gone := itemsOut(items)
			switch op & 7 {
			case 0, 1:
				items = moveItem(items, i, op&7 == 0)
			case 2:
				items[i].Cut = true
			case 3:
				if k := joinTarget(items, gone, i); k >= 0 && !gone[i] {
					freeJoined(items, i)
					items[i].Joined = items[k].ID
				}
			case 4:
				items[i].Cut, items[i].Joined = false, ""
			case 5:
				items[i].Says, items[i].Rewritten = "x", items[i].Was != nil
			case 6:
				items[i].Heading = "New"
			case 7:
				items = append(items, OutlineItem{ID: newItem(items), Heading: "Added", Level: 2})
			}
		}
		once("after the edits", items, sections)
		sections = sectionsOf(textDiff(after))
		once("in the changed document", syncItems(items, sections), sections)
	})
}

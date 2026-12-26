package review

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/checks"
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

// agentDone marks every request done, as `handcar done` does, and shows the page
// again.
func agentDone(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
	t.Helper()
	for _, cm := range st.Comments {
		if err := AppendJSONL(ProcessedPath(c.CSVPath), ProcessedMark{ID: cm.ID, At: time.Now().UTC().Add(time.Second).Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	return remount(t, c, st)
}

// editRows is the edit list as text: "Risks <the queue...> [moved]".
func editRows(st HandcarState) string {
	var out []string
	for _, r := range outlineList(st) {
		s := strings.Repeat("#", r.Level) + " " + r.Heading + " <" + r.Says + ">"
		if r.Changes != "" {
			s += " [" + r.Changes + "]"
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

func outlineList(st HandcarState) []OutlineRowEdit {
	if v := st.OutlineEditView(); v != nil {
		return v.Rows
	}
	return nil
}

type itemAction func(HandcarState, *livetemplate.Context) (HandcarState, error)

// act does an action on the section that has a heading.
func act(t *testing.T, st HandcarState, do itemAction, heading string, data map[string]any) HandcarState {
	t.Helper()
	if data == nil {
		data = map[string]any{}
	}
	for _, r := range outlineList(st) {
		if r.Heading != heading {
			continue
		}
		data["item"] = r.ID
		for _, k := range []string{"h", "s"} {
			if v, ok := data[k]; ok {
				data[k+"-"+fileTag("plan.md")+"-"+r.ID] = v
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
	for _, r := range outlineList(st) {
		if (r.Heading == "Plan" || r.Heading == "Retries") && (r.Up || r.Down) || r.Heading == "Risks" && r.Up || r.Heading == "Design" && r.Down {
			t.Errorf("%s has buttons to go where it cannot: %+v", r.Heading, r)
		}
	}
	// Back in the order of the document, there is no change left.
	st = act(t, st, c.MoveOutlineItem, "Design", map[string]any{"dir": "up"})
	st = act(t, st, c.MoveOutlineItem, "Design", map[string]any{"dir": "up"})
	st = act(t, st, c.MoveOutlineItem, "Costs", map[string]any{"dir": "up"})
	if n := st.OutlineEditView().Changed; n != 0 {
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
	if r := outlineList(st)[2]; !r.Out || r.CanBack {
		t.Errorf("a part of a cut section: %+v", r)
	}
	st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "The queue can be full."})
	st = act(t, st, c.CutOutlineItem, "Tests", nil)
	if got := editRows(st); strings.Contains(got, "Tests") || strings.Contains(got, "new line") {
		t.Errorf("the added section or the old line stays:\n%s", got)
	}
	st, err = c.ResetOutline(st, regionCtx("x", nil))
	if err != nil || st.OutlineEditView().Changed != 0 {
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
## Risks <Say what can go wrong.> [not in the document now]`)
	// It is back, and is one section again.
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## Risks\n\nThe queue can be full.\n\n## Design\n\nWorkers take one job.\n")
	st = act(t, st, c.SetOutlineItem, "Design", map[string]any{"s": "One job."})
	st = remount(t, c, st)
	if got := editRows(st); strings.Count(got, "Risks") != 1 || !strings.Contains(got, "## Risks <Say what can go wrong.> [") || strings.Contains(got, "not in the document") {
		t.Errorf("when it is back:\n%s", got)
	}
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
	for _, r := range outlineList(st) {
		if r.Heading == "Risks" {
			id = r.ID
		}
	}
	st, err := c.SendOutline(st, regionCtx("x", map[string]any{"h-" + fileTag("plan.md") + "-" + id: "What can go wrong", "s-" + fileTag("plan.md") + "-" + id: "The queue fills up."}))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Comments) != 1 || st.Comments[0].Request != csv.RequestRestructure || st.ShowOutlineEdit() {
		t.Fatalf("the request: %+v", st.Comments)
	}
	body := st.Comments[0].Body
	for _, want := range []string{
		"- Cut “Retries” (line 9) from the document.",
		"- Join “Costs” (line 13) into “Design” (line 5): one section",
		"- Move “Risks” (line 17) so that it comes after “Plan” (line 1).",
		"- Change the heading of “Risks” (line 17) to “What can go wrong”.",
		"- Rewrite “Risks” (line 17) so that its point is: The queue fills up.",
		"- If a line is not true, do not write it.",
		"# Plan\n  We move email to a queue.\n## What can go wrong\n  The queue fills up.\n## Design\n  Workers take one job.\n\nRules",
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
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## What can go wrong\n\nThe queue fills up.\n\n## Design\n\nWorkers take one job. One server.\n\n### Retries\n\nFive tries.\n")
	st = agentDone(t, c, st)
	b := st.OutlineBar()
	if b == nil || !b.Again || !b.Edit || b.Text != "3 of 3 sections are where you put them." || !slices.Equal(b.Notes, []string{"“Retries” is still in the document."}) {
		t.Fatalf("after the agent is done: %+v", b)
	}
	st, err = c.SendOutline(st, regionCtx("x", nil))
	if err != nil || len(st.Comments) != 2 {
		t.Fatalf("asking again: %d comments, %v", len(st.Comments), err)
	}
	if again := st.Comments[1].Body; !strings.Contains(again, "- “Retries” is still in the document.\n\n") || !strings.HasSuffix(again, "---\n\n"+body) {
		t.Errorf("asking again does not say what is wrong and repeat the request:\n%s", again)
	}

	// All done. The next edit starts from the document.
	writePlan(t, c, "# Plan\n\nWe move email to a queue.\n\n## What can go wrong\n\nThe queue fills up.\n\n## Design\n\nWorkers take one job. One server.\n")
	st = agentDone(t, c, st)
	if b := st.OutlineBar(); b == nil || b.Again || !b.Check || b.Text != "The headings match your outline. 1 of your lines is not compared with this text." {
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
	read := func(text string) outlineDoc { return newOutlineDoc(textDiff(text)) }
	const before = "# P\n\np\n\n## A\n\na\n\n## B\n\nb\n\n## C\n\nc\n"
	start := syncItems(nil, read(before), false) // P A B C
	swapped := moveItem(start, 3, true)          // P A C B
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
		"cut and renamed":       {cut, strings.Replace(before, "## B", "## Price", 1), 3, "“Price” is not in your outline."},
		"one nobody asked for":  {start, before + "\n## D\n\nd\n", 4, "“D” is not in your outline."},
		"under another heading": {start, strings.Replace(before, "## C", "### C", 1), 3, "“C” is at another level."},
		"cut":                   {cut, "# P\n\np\n\n## A\n\na\n\n## C\n\nc\n", 3, ""},
		"not cut":               {cut, before, 3, "“B” is still in the document."},
		"one is missing":        {start, "# P\n\np\n\n## A\n\na\n\n## B\n\nb\n", 3, "“C” is not in the document."},
	} {
		m := matchOutline(&OutlineEdit{Items: tc.items}, read(tc.now))
		if got := strings.Join(m.notes, " "); m.ok != tc.ok || got != tc.notes {
			t.Errorf("%s: %d of %d, %q; want %d, %q", name, m.ok, m.all, got, tc.ok, tc.notes)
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

// The agent copies the command from the request: the name of a file cannot add to
// it, or end its JSON.
func TestRequestOutline_FileNameIsNoCommand(t *testing.T) {
	c, st := outlineEditReview(t)
	const name = "a\"}]}\nJSON\ntouch owned $(touch owned) `touch owned`.md"
	c.CSVPath = filepath.Join(t.TempDir(), "it's $(touch owned)", CommentsFileName)
	c.CSVWriter = csv.NewWriter(c.CSVPath)
	st.SelectedFile = name
	st, err := c.RequestOutline(st, nil)
	if err != nil || len(st.Comments) != 1 {
		t.Fatalf("%d requests, %v", len(st.Comments), err)
	}
	_, command, ok := strings.Cut(st.Comments[0].Body, "Send them with:\n\n")
	command, _, _ = strings.Cut(command, "\n\nThen mark")
	if lines := strings.Split(command, "\n"); !ok || len(lines) != 3 || strings.TrimSpace(lines[2]) != "JSON" {
		t.Fatalf("the command:\n%s", command)
	} else if !strings.Contains(lines[0], checks.ShellQuote(filepath.Dir(c.CSVPath))) {
		t.Errorf("the folder is not quoted: %s", lines[0])
	} else {
		var got OutlinePayload
		if err := json.Unmarshal([]byte(lines[1]), &got); err != nil || got.File != name {
			t.Errorf("the payload names %q (%v)", got.File, err)
		}
	}
}

// What a review of the code found.
func TestOutlineEdit_Findings(t *testing.T) {
	type step = func(*testing.T, *HandcarController, HandcarState) HandcarState
	set := func(heading string, data map[string]any) step {
		return func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
			return act(t, st, c.SetOutlineItem, heading, data)
		}
	}
	press := func(do func(*HandcarController) itemAction, heading string, data map[string]any) step {
		return func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
			return act(t, st, do(c), heading, data)
		}
	}
	up := func(heading string) step {
		return press(func(c *HandcarController) itemAction { return c.MoveOutlineItem }, heading, map[string]any{"dir": "up"})
	}
	cut := func(heading string) step {
		return press(func(c *HandcarController) itemAction { return c.CutOutlineItem }, heading, nil)
	}
	join := func(heading string) step {
		return press(func(c *HandcarController) itemAction { return c.JoinOutlineItem }, heading, nil)
	}
	add := func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
		st, err := c.AddOutlineItem(st, regionCtx("x", nil))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	send := func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
		st, err := c.SendOutline(st, regionCtx("x", nil))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	// The agent writes the document and is done, and the page shows the text.
	agent := func(text string) step {
		return func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
			writePlan(t, c, text)
			return agentDone(t, c, st)
		}
	}
	edit := func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
		st, err := c.EditOutline(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	const parts = "# Plan\n\n## One\n\nFirst.\n\n### Tests\n\nRun them.\n\n## Two\n\nSecond.\n\n### Checks\n\nLook at them.\n"
	const code = "# Plan\n\nP.\n\n## The `serve` command\n\nIt serves.\n\n## See [docs](a.md)  and **b**\n\nSee.\n\n## Costs\n\nOne.\n"
	const noCosts = "# Plan\n\nWe move email to a queue.\n\n## Risks\n\nThe queue can be full.\n\n## Design\n\nWorkers take one job.\n\n### Retries\n\nFive tries.\n"
	for name, tc := range map[string]struct {
		doc   string
		steps []step
		bar   string   // the bar's text and notes at the end, when not ""
		has   []string // in the last request
		not   []string
	}{
		"a heading that is another one's while it is typed": {planDoc,
			[]step{set("Risks", map[string]any{"h": "Costs"}), func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
				last := outlineList(st)[4]
				st, err := c.SetOutlineItem(st, regionCtx("x", map[string]any{"h-" + fileTag("plan.md") + "-" + last.ID: "Costs and risks"}))
				if err != nil {
					t.Fatal(err)
				}
				return st
			}, send}, "", []string{"Change the heading of “Risks” (line 17) to “Costs and risks”."}, []string{"“Costs” (line 13) to"}},
		"cut one, and add one with its name": {planDoc,
			[]step{cut("Costs"), add, set("New section", map[string]any{"h": "Costs", "s": "Two servers."}), send}, "",
			[]string{"- Cut “Costs” (line 13) from", "- Add a section “Costs”, after “Risks” (line 17). What it says, in your words: Two servers."}, nil},
		"the name of a part under another heading": {parts,
			[]step{set("Checks", map[string]any{"h": "Tests"}), send}, "", []string{"Change the heading of “Checks” (line 15) to “Tests”."}, []string{"- Move “"}},
		"the agent lost a section": {planDoc,
			[]step{up("Risks"), up("Risks"), send, agent(noCosts), send},
			"", []string{"- “Costs” is not in the document.", "\n## Costs\n", "- Move “Risks” (line 17)"}, nil},
		"the agent renamed a section": {planDoc,
			[]step{up("Risks"), send, agent(strings.Replace(planDoc, "## Costs\n\nOne server.\n\n## Risks\n\nThe queue can be full.\n", "## Risks\n\nThe queue can be full.\n\n## The price\n\nOne server.\n", 1)), send},
			"", []string{"- “The price” is not called “Costs”."}, nil},
		"the agent put a section in another one": {planDoc,
			[]step{up("Risks"), send, agent("# Plan\n\nWe move email to a queue.\n\n## Design\n\nWorkers take one job.\n\n### Retries\n\nFive tries.\n\n### Risks\n\nThe queue can be full.\n\n## Costs\n\nOne server.\n"), send},
			"", []string{"- “Risks” is at another level."}, nil},
		"the same line again": {planDoc,
			[]step{set("Risks", map[string]any{"s": "Say what can go wrong."}), send, agent(planDoc), func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
				o, err := NewOutlineLines("plan.md", planDoc, []SectionSays{{Line: 17, Says: "Nothing can go wrong."}})
				if err != nil {
					t.Fatal(err)
				}
				if err := AppendJSONL(OutlinePath(c.CSVPath), o); err != nil {
					t.Fatal(err)
				}
				c.applyOutline(&st)
				return st
			}, edit, set("Risks", map[string]any{"s": "Say what can go wrong."}), send}, "",
			[]string{"Rewrite “Risks” (line 17) so that its point is: Say what can go wrong."}, nil},
		"three sections into one, from the last": {planDoc,
			[]step{join("Risks"), join("Costs"), send}, "",
			[]string{"- Join “Costs” (line 13) into “Design” (line 5)", "- Join “Risks” (line 17) into “Design” (line 5)"}, []string{"\n## Risks"}},
		"a new section in the document keeps the order of the parts": {"# Plan\n\n## Design\n\nd\n\n### Retries\n\nr\n\n### Timeouts\n\nt\n\n## Costs\n\nc\n",
			[]step{up("Timeouts"), agent("# Plan\n\n## Design\n\nd\n\n### Retries\n\nr\n\n### Timeouts\n\nt\n\n## Limits\n\nl\n\n## Costs\n\nc\n"), send}, "",
			[]string{"- Move “Timeouts” (line 11) so that it comes after “Design” (line 3).", "## Design\n  d\n### Timeouts\n  t\n### Retries\n  r\n## Limits\n"}, nil},
		"headings with Markdown stay as they are": {code,
			[]step{up("Costs"), send}, "", []string{"## The `serve` command\n", "## See [docs](a.md) and **b**\n"}, []string{"Change the heading"}},
		"a new heading with Markdown": {code,
			[]step{set("Costs", map[string]any{"h": "The `cost` flag"}), send, agent(strings.Replace(code, "## Costs", "## The `cost` flag", 1))},
			"The headings match your outline.", nil, nil},
		"joining a section with parts says what to do with them": {parts,
			[]step{join("Two"), send}, "", []string{"- Join “Two” (line 11), with its parts, into “One” (line 3): one section with no headings inside"}, nil},
		"a heading that is a number": {planDoc,
			[]step{set("Costs", map[string]any{"h": float64(2027)}), send}, "", []string{"to “2027”."}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := outlineEditReview(t)
			if tc.doc != planDoc {
				writePlan(t, c, tc.doc)
				st = remount(t, c, st)
			}
			for _, do := range tc.steps {
				st = do(t, c, st)
			}
			if tc.bar != "" {
				if b := st.OutlineBar(); b == nil || strings.Join(append([]string{b.Text}, b.Notes...), " ") != tc.bar {
					t.Errorf("the bar: %+v, want %q", b, tc.bar)
				}
				return
			}
			body := st.Comments[len(st.Comments)-1].Body
			for _, want := range tc.has {
				if !strings.Contains(body, want) {
					t.Errorf("the request does not hold %q:\n%s", want, body)
				}
			}
			for _, bad := range tc.not {
				if strings.Contains(body, bad) {
					t.Errorf("the request holds %q:\n%s", bad, body)
				}
			}
		})
	}
}

// After the outline is sent: what the document must be for the page to say that it
// matches, and what is left to edit when it does not.
func TestOutlineEdit_AfterSending(t *testing.T) {
	start := func(t *testing.T, doc string) (*HandcarController, HandcarState) {
		c, st := outlineEditReview(t)
		writePlan(t, c, doc)
		return c, remount(t, c, st)
	}
	send := func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
		st, err := c.SendOutline(st, regionCtx("x", nil))
		if err != nil || st.ShowOutlineEdit() {
			t.Fatalf("not sent: %v", err)
		}
		return st
	}
	does := func(t *testing.T, c *HandcarController, st HandcarState, doc string) HandcarState {
		writePlan(t, c, doc)
		return agentDone(t, c, st)
	}
	bar := func(t *testing.T, st HandcarState, want string) {
		t.Helper()
		b := st.OutlineBar()
		if b == nil {
			t.Fatalf("no bar, want %q", want)
		}
		if got := strings.Join(append([]string{b.Text}, b.Notes...), " "); got != want {
			t.Errorf("the bar says %q, want %q", got, want)
		}
	}
	edit := func(t *testing.T, c *HandcarController, st HandcarState) HandcarState {
		st, err := c.EditOutline(st, nil)
		if err != nil || !st.ShowOutlineEdit() {
			t.Fatalf("no edit: %v", err)
		}
		return st
	}
	const matches = "The headings match your outline."
	const oneLine = matches + " 1 of your lines is not compared with this text."

	t.Run("numbered again", func(t *testing.T) {
		c, st := start(t, "# P\n\n## Phase 1\n\n### Audit\n\na\n\n## Phase 2\n\n### Build\n\nb\n\n## Phase 3\n\n### Ship\n\ns\n")
		st = act(t, st, c.CutOutlineItem, "Phase 1", nil)
		st = act(t, st, c.SetOutlineItem, "Phase 2", map[string]any{"h": "Phase one"})
		st = act(t, st, c.SetOutlineItem, "Phase 3", map[string]any{"h": "Phase 2"})
		st = act(t, st, c.SetOutlineItem, "Phase one", map[string]any{"h": "Phase 1"})
		st = does(t, c, send(t, c, st), "# P\n\n## Phase 1\n\n### Build\n\nb\n\n## Phase 2\n\n### Ship\n\ns\n")
		bar(t, st, matches)
	})
	t.Run("a new one with the name of an old one", func(t *testing.T) {
		c, st := start(t, "# P\n\n## Editing\n\ne\n\n### Keys\n\nOld keys.\n\n## Costs\n\nc\n")
		st, err := c.AddOutlineItem(st, regionCtx("x", nil))
		if err != nil {
			t.Fatal(err)
		}
		st = act(t, st, c.SetOutlineItem, "New section", map[string]any{"h": "Keys", "s": "All keys."})
		st = does(t, c, send(t, c, st), "# P\n\n## Editing\n\ne\n\n### Keys\n\nOld keys. And one more.\n\n## Costs\n\nc\n\n## Keys\n\nAll keys.\n")
		bar(t, st, oneLine)
	})
	t.Run("headings with reference links", func(t *testing.T) {
		const log = "# Changes\n\n## [Unreleased]\n\nu\n\n## [1.2.0] - 2026-01-01\n\nx\n\n[1.2.0]: http://a.example/2\n[Unreleased]: http://a.example/u\n"
		c, st := start(t, log)
		st = act(t, st, c.SetOutlineItem, "[Unreleased]", map[string]any{"h": "[1.3.0] - 2026-02-01"})
		st = send(t, c, st)
		if body := st.Comments[0].Body; !strings.Contains(body, "\n## [1.2.0] - 2026-01-01\n") {
			t.Errorf("the link is gone from a heading:\n%s", body)
		}
		st = does(t, c, st, strings.Replace(log, "[Unreleased]\n", "[1.3.0] - 2026-02-01\n", 1)+"[1.3.0]: http://a.example/3\n")
		bar(t, st, matches)
	})
	t.Run("a later change is not one against the outline", func(t *testing.T) {
		c, st := start(t, planDoc)
		st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
		st = send(t, c, st)
		const done = "# Plan\n\nWe move email to a queue.\n\n## Design\n\nWorkers take one job.\n\n### Retries\n\nFive tries.\n\n## Risks\n\nThe queue can be full.\n\n## Costs\n\nOne server.\n"
		st = does(t, c, st, done)
		bar(t, st, matches)
		writePlan(t, c, strings.NewReplacer("## Costs", "## Price", "### Retries\n\nFive tries.\n\n", "").Replace(done))
		bar(t, remount(t, c, st), "Your agent can write one line for each section.")
	})
	t.Run("the request is deleted before the agent took it", func(t *testing.T) {
		c, st := start(t, planDoc)
		st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"s": "My line."})
		st = send(t, c, st)
		st, err := c.DeleteComment(st, regionCtx("x", map[string]any{"id": st.Comments[0].ID}))
		if err != nil {
			t.Fatal(err)
		}
		st = edit(t, c, remount(t, c, st))
		if got := editRows(st); !strings.Contains(got, "## Risks <My line.> [new line]") {
			t.Errorf("the edits are gone:\n%s", got)
		}
	})
	t.Run("no headings are left", func(t *testing.T) {
		c, st := start(t, planDoc)
		st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
		st = does(t, c, send(t, c, st), "Plan\n\nWe move email.\n")
		if b := st.OutlineBar(); b == nil || !b.Again || b.Edit || len(b.Notes) != 5 || !strings.HasPrefix(b.Text, "0 of 5") {
			t.Fatalf("the bar: %+v", b)
		}
		if st = send(t, c, st); len(st.Comments) != 2 {
			t.Error("it cannot be sent again")
		}
	})
	t.Run("one the agent added", func(t *testing.T) {
		c, st := start(t, planDoc)
		st = act(t, st, c.CutOutlineItem, "Costs", nil)
		st = does(t, c, send(t, c, st), strings.Replace(planDoc, "# Plan\n", "# Plan\n\n## Overview\n\nAll of it.\n", 1))
		bar(t, st, "4 of 4 sections are where you put them. “Costs” is still in the document. “Overview” is not in your outline.")
		if body := send(t, c, st).Comments[1].Body; strings.Contains(body, "\n## Overview") || !strings.Contains(body, "- “Overview” is not in your outline.") {
			t.Errorf("the second request:\n%s", body)
		}
	})
	t.Run("two tabs", func(t *testing.T) {
		c, st := start(t, planDoc)
		other := remount(t, c, st)
		st = act(t, st, c.SetOutlineItem, "Risks", map[string]any{"h": "Dangers"})
		st = send(t, c, st)
		for _, tab := range []*HandcarState{&other, &st} {
			got, err := c.LLMStatusChanged(*tab, nil)
			if err != nil {
				t.Fatal(err)
			}
			*tab = got
			bar(t, got, "Your agent is changing the document to match your outline.")
		}
		if other, _ = c.SendOutline(other, regionCtx("x", nil)); len(c.loadCommentsFromDisk()) != 1 {
			t.Error("the other tab sent it again")
		}
	})
	t.Run("done with no change in the document", func(t *testing.T) {
		const doc = "# P\n\n## Phase 1\n\n### Audit\n\na\n\n## Phase 2\n\n### Build\n\nb\n\n## Phase 3\n\n### Ship\n\ns\n"
		c, st := start(t, doc)
		st = act(t, st, c.CutOutlineItem, "Phase 1", nil)
		st = act(t, st, c.SetOutlineItem, "Phase 2", map[string]any{"h": "Phase one"})
		st = act(t, st, c.SetOutlineItem, "Phase 3", map[string]any{"h": "Phase 2"})
		st = act(t, st, c.SetOutlineItem, "Phase one", map[string]any{"h": "Phase 1", "s": "The build."})
		want := editRows(st)
		st = agentDone(t, c, send(t, c, st))
		if b := st.OutlineBar(); b == nil || !b.Again || !slices.Equal(b.Notes, []string{"The document did not change."}) {
			t.Errorf("the bar: %+v", b)
		}
		if got := editRows(edit(t, c, st)); got != want {
			t.Errorf("the edits are\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("done while another document is open", func(t *testing.T) {
		c, st := start(t, planDoc)
		if err := os.WriteFile(filepath.Join(c.RepoPath, "other.md"), []byte("# Other\n\n## One\n\n1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		c.SingleFile = ""
		st = act(t, remount(t, c, st), c.SetOutlineItem, "Risks", map[string]any{"h": "Dangers", "s": "My line."})
		st, err := c.selectFile(send(t, c, st), "other.md")
		if err != nil {
			t.Fatal(err)
		}
		st = does(t, c, st, strings.Replace(planDoc, "## Risks", "## Dangers", 1))
		if st, err = c.selectFile(st, "plan.md"); err != nil {
			t.Fatal(err)
		}
		bar(t, st, oneLine)
		if n := edit(t, c, st).OutlineEditView().Changed; n != 0 {
			t.Errorf("%d changes are left", n)
		}
	})
	t.Run("the deleted request comes back with Undo", func(t *testing.T) {
		c, st := start(t, planDoc)
		st = send(t, c, act(t, st, c.CutOutlineItem, "Costs", nil))
		st, err := c.DeleteComment(st, regionCtx("x", map[string]any{"id": st.Comments[0].ID}))
		if err != nil {
			t.Fatal(err)
		}
		if st, err = c.LLMStatusChanged(st, nil); err != nil {
			t.Fatal(err)
		}
		if st, err = c.UndoDelete(st, nil); err != nil {
			t.Fatal(err)
		}
		bar(t, st, "Your agent is changing the document to match your outline.")
	})
	t.Run("parts with one name under sections that move", func(t *testing.T) {
		for _, part := range [][2]string{{"TBD\n\n", "TBD\n\n"}, {"", ""}, {"Store text.\n\n", "Editor text.\n\n"}} {
			store, editor := "## Store\n\ns\n\n### Audit\n\n"+part[0]+"### Build\n\nsb\n\n", "## Editor\n\ne\n\n### Audit\n\n"+part[1]+"### Build\n\neb\n\n"
			c, st := start(t, "# P\n\n"+store+editor)
			st = send(t, c, act(t, st, c.MoveOutlineItem, "Editor", map[string]any{"dir": "up"}))
			// Not all of it: one more section, so that the headings are not the wanted ones.
			st = does(t, c, st, "# P\n\n"+strings.Replace(editor, "Editor text.", "Another text.", 1)+strings.Replace(store, "Store text.", "New text.", 1)+"## More\n\nm\n")
			bar(t, st, "7 of 7 sections are where you put them. “More” is not in your outline.")
			writePlan(t, c, "# P\n\n"+editor+store)
			bar(t, remount(t, c, st), matches)
		}
	})
	t.Run("the part of a cut section and one that is kept", func(t *testing.T) {
		c, st := start(t, "# P\n\n## Phase 1\n\n### Audit\n\na1\n\n## Phase 2\n\n### Audit\n\na2\n\n### Build\n\nb\n\n## Phase 3\n\n### Ship\n\ns\n")
		st = act(t, st, c.CutOutlineItem, "Phase 1", nil)
		st = act(t, st, c.SetOutlineItem, "Phase 2", map[string]any{"h": "Phase one"})
		st = act(t, st, c.SetOutlineItem, "Phase 3", map[string]any{"h": "Phase 2"})
		st = act(t, st, c.SetOutlineItem, "Phase one", map[string]any{"h": "Phase 1"})
		const done = "# P\n\n## Phase 1\n\n### Audit\n\nAll new.\n\n### Build\n\nb\n\n## Phase 2\n\n### Ship\n\ns\n"
		st = does(t, c, send(t, c, st), done+"\n## More\n\nm\n")
		bar(t, st, "6 of 6 sections are where you put them. “More” is not in your outline.")
		writePlan(t, c, done)
		bar(t, remount(t, c, st), matches)
	})
	t.Run("a move in a very long document", func(t *testing.T) {
		var doc strings.Builder
		doc.WriteString("# Changes\n")
		for i := range 140 {
			fmt.Fprintf(&doc, "\n## 1.%d\n\n### Added\n\na%d\n\n### Fixed\n\nf%d\n", i, i, i)
		}
		c, st := start(t, doc.String())
		st = send(t, c, act(t, st, c.MoveOutlineItem, "1.5", map[string]any{"dir": "up"}))
		st = does(t, c, st, doc.String()+"\nOne more line.\n")
		if b := st.OutlineBar(); b == nil || !b.Again || !slices.Equal(b.Notes, []string{"Some sections are in another place."}) {
			t.Errorf("the bar: %+v", b)
		}
	})
	t.Run("editing again keeps what was asked", func(t *testing.T) {
		c, st := start(t, "# P\n\np\n\n## One\n\nFirst.\n\n## Two\n\nSecond.\n\n### Tests\n\nRun them.\n\n## Link\n\nThe link.\n\n## Three\n\nThird.\n")
		st = act(t, st, c.JoinOutlineItem, "Two", nil)
		st = act(t, st, c.SetOutlineItem, "Link", map[string]any{"h": "The link", "s": "Who gets it."})
		st = act(t, st, c.JoinOutlineItem, "Three", nil)
		// The agent joins Two but leaves its part, and loses the link with what goes in it.
		st = does(t, c, send(t, c, st), "# P\n\np\n\n## One\n\nFirst. Second.\n\n### Tests\n\nRun them.\n")
		st = edit(t, c, st)
		wantRows(t, "the list", st, `# P <p>
## One <First.>
### Tests <Run them.> [joined to “One”]
## The link <Who gets it.> [not in the document now]`)
		body := send(t, c, st).Comments[1].Body
		for _, want := range []string{"- Join “Tests” (line 9) into “One” (line 5)", "- Bring back “Link”, after “One” (line 5): it is not in the document any more. Take it with the text that it had, and with the text of “Three”, under the heading “The link”, changed so that its point is: Who gets it."} {
			if !strings.Contains(body, want) {
				t.Errorf("the request does not hold %q:\n%s", want, body)
			}
		}
	})
}

// Another tab hears of the outline while it is sent. It must not find one that has
// no request, and take it back.
func TestSendOutline_AnotherTabLooks(t *testing.T) {
	for range 25 {
		c, st := outlineEditReview(t)
		other := remount(t, c, st)
		st = act(t, st, c.CutOutlineItem, "Costs", nil)
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
					other, _ = c.LLMStatusChanged(other, nil)
				}
			}
		}()
		_, err := c.SendOutline(st, regionCtx("x", nil))
		close(stop)
		<-done
		if e := loadOutlineEdits(c.CSVPath)["plan.md"]; err != nil || e.SentAt == "" {
			t.Fatalf("the other tab took the outline back, %v", err)
		}
		// The other tab cannot send it a second time.
		if other, err = c.SendOutline(other, regionCtx("x", nil)); err != nil || len(c.loadCommentsFromDisk()) != 1 {
			t.Fatalf("%d requests, %v", len(c.loadCommentsFromDisk()), err)
		}
	}
}

// A field that is saved after the reviewer opened another document is saved in its
// own.
func TestOutlineEdit_FieldOfAnotherDocument(t *testing.T) {
	c, st := outlineEditReview(t)
	if err := os.WriteFile(filepath.Join(c.RepoPath, "other.md"), []byte("# Other\n\n## Design\n\nIts own.\n\n## Costs\n\nNone.\n\n## Risks\n\nNone.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.SingleFile = ""
	st = remount(t, c, st)
	row := outlineList(st)[4] // Risks
	field := map[string]any{"s-" + fileTag("plan.md") + "-" + row.ID: "Typed last.", "file": "plan.md"}
	st, err := c.selectFile(st, "other.md")
	if err != nil {
		t.Fatal(err)
	}
	if st, err = c.SetOutlineItem(st, regionCtx("x", field)); err != nil {
		t.Fatal(err)
	}
	if n := st.OutlineEditView().Changed; st.SelectedFile != "other.md" || n != 0 {
		t.Errorf("%s has %d changes:\n%s", st.SelectedFile, n, editRows(st))
	}
	if st, err = c.selectFile(st, "plan.md"); err != nil {
		t.Fatal(err)
	}
	if got := editRows(st); !strings.Contains(got, "## Risks <Typed last.> [new line]") {
		t.Errorf("the line is lost:\n%s", got)
	}

	// The same when an older version of the document was opened.
	old := st
	old.ViewingVersion = true
	field["s-"+fileTag("plan.md")+"-"+row.ID] = "Typed later."
	if _, err = c.SetOutlineItem(old, regionCtx("x", field)); err != nil {
		t.Fatal(err)
	}
	if got := editRows(remount(t, c, st)); !strings.Contains(got, "## Risks <Typed later.> [new line]") {
		t.Errorf("the line is lost:\n%s", got)
	}
}

// Two writes in one tick of the file system's clock have the same mtime.
func TestLoadDiffCached_SecondWriteInOneTick(t *testing.T) {
	c, _ := outlineEditReview(t)
	path := filepath.Join(c.RepoPath, "plan.md")
	at := time.Now()
	for _, text := range []string{"one\n", "two\n"} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		d, err := c.loadDiffCached("", "plan.md")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(sideContent(d, "new"), "\n"); !strings.HasPrefix(got, strings.TrimSpace(text)) {
			t.Errorf("shows %q, want %q", got, text)
		}
	}
	if err := os.Chtimes(path, at, at.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	a, _ := c.loadDiffCached("", "plan.md")
	if b, _ := c.loadDiffCached("", "plan.md"); a != b {
		t.Error("an old file is read twice")
	}
}

// Until the page shows what the agent wrote, nothing is said about the result.
func TestOutlineBar_WaitsForTheText(t *testing.T) {
	c, st := outlineEditReview(t)
	st = act(t, st, c.MoveOutlineItem, "Risks", map[string]any{"dir": "up"})
	st, err := c.SendOutline(st, regionCtx("x", nil))
	if err != nil {
		t.Fatal(err)
	}
	writePlan(t, c, strings.Replace(planDoc, "## Costs\n\nOne server.\n\n## Risks\n\nThe queue can be full.\n", "## Risks\n\nThe queue can be full.\n\n## Costs\n\nOne server.\n", 1))
	if err := AppendJSONL(ProcessedPath(c.CSVPath), ProcessedMark{ID: st.Comments[0].ID, At: time.Now().UTC().Add(time.Second).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if st, err = c.LLMStatusChanged(st, nil); err != nil {
		t.Fatal(err)
	}
	if b := st.OutlineBar(); b == nil || b.Again || b.Edit || !strings.Contains(b.Text, "Refresh") {
		t.Errorf("before the refresh: %+v", b)
	}
	if got, _ := c.SendOutline(st, regionCtx("x", nil)); len(got.Comments) != 1 {
		t.Error("it was sent again before the reviewer saw the result")
	}
	st = remount(t, c, st)
	if b := st.OutlineBar(); b == nil || b.Text != "The headings match your outline." {
		t.Errorf("after the refresh: %+v", b)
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
		once := func(when string, items []OutlineItem, doc outlineDoc) {
			seen, ids := map[int]int{}, map[string]bool{}
			for _, it := range items {
				if ids[it.ID] {
					t.Fatalf("%s: two items %s", when, it.ID)
				}
				ids[it.ID] = true
				if it.inDoc() {
					seen[it.At]++
				}
			}
			for k := range doc.sections {
				if seen[k] != 1 {
					t.Fatalf("%s: section %d is there %d times", when, k, seen[k])
				}
			}
			itemsMoved(items)
			matchOutline(&OutlineEdit{Items: items}, doc)
		}
		doc := newOutlineDoc(textDiff(before))
		items := syncItems(nil, doc, false)
		once("at first", items, doc)
		for _, op := range ops {
			if len(items) == 0 {
				break
			}
			i := int(op>>3) % len(items)
			roots := outRoots(items)
			switch op & 7 {
			case 0, 1:
				items = moveItem(items, i, op&7 == 0)
			case 2:
				items = cutItem(items, i)
			case 3:
				if k := joinTarget(items, roots, i); k >= 0 && roots[i] < 0 {
					rejoin(items, i, items[k].ID)
					items[i].Joined = items[k].ID
				}
			case 4:
				items[i].Cut, items[i].Joined = false, ""
			case 5:
				items[i].Says, items[i].Rewritten = "x", items[i].Was != nil
				if items[i].Was != nil { // one that is only added is not compared
					items[i].Wants = "line of " + items[i].ID
				}
			case 6:
				items[i].Heading = "New"
			case 7:
				items = append(items, OutlineItem{ID: itemID(lastID(items) + 1), Heading: "Added", Level: 2})
			}
		}
		once("after the edits", items, doc)
		doc = newOutlineDoc(textDiff(after))
		once("in the changed document", syncItems(items, doc, false), doc)
		// Each line that was sent is still there, once, also when its section is not.
		e := OutlineEdit{Items: items}
		e.sync(doc, false)
		e.sync(newOutlineDoc(textDiff(before)), false)
		lines := map[string]int{}
		for _, it := range append(slices.Clone(e.Items), e.Gone...) {
			lines[it.Wants]++
		}
		for i, r := range outRoots(items) {
			if w := items[i].Wants; w != "" && r < 0 && lines[w] != 1 {
				t.Fatalf("%q is there %d times", w, lines[w])
			}
		}
		done := syncItems(items, doc, true)
		once("after the agent", done, doc)
		// An outline that the document matches has no change left in it.
		if len(matchOutline(&OutlineEdit{Items: items}, doc).notes) == 0 {
			moved, roots := itemsMoved(done), outRoots(done)
			for i := range done {
				done[i].Rewritten = false
				if ch := itemChanges(done, i, moved[i]); len(ch) > 0 || roots[i] >= 0 {
					t.Fatalf("it matches, and %q has %v", done[i].Heading, ch)
				}
			}
		}
	})
}

package review

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/gitdiff"
)

const sectionDoc = "# Plan\n\nIntro.\n\n## Design\n\nText.\n\n### Queue\n\nMore.\n\n## Risks\n\nOne.\n\nTwo.\n\n"

func sectionReview(t *testing.T) (*HandcarController, HandcarState) {
	t.Helper()
	c, _ := diagramReview(t)
	return c, sectionEdit(t, c, HandcarState{}, sectionDoc)
}

// sectionEdit writes the document and loads the page anew.
func sectionEdit(t *testing.T, c *HandcarController, st HandcarState, text string) HandcarState {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.RepoPath, "system.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	c.diffCache.Clear()
	st, err := c.Mount(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// pickSection taps the button beside the entry with heading id in the list.
func pickSection(t *testing.T, c *HandcarController, st HandcarState, id string) HandcarState {
	t.Helper()
	i := slices.IndexFunc(st.ContentsList(), func(e ContentsEntry) bool { return e.ID == id })
	if i < 0 || st.ContentsList()[i].Section == 0 {
		t.Fatalf("no button for %q in %+v", id, st.ContentsList())
	}
	st, err := c.SelectSection(st, regionCtx("selectSection", map[string]any{"section": st.ContentsList()[i].Section}))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestSectionAt(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		line, to   int
		path       []string
	}{
		{"with a subsection", sectionDoc, 5, 11, []string{"Plan"}},
		{"a subsection", sectionDoc, 9, 11, []string{"Plan", "Design"}},
		{"the last one, less the blank lines", sectionDoc, 13, 17, []string{"Plan"}},
		{"the whole document", sectionDoc, 1, 17, nil},
		{"a skipped level", "# A\n\n#### B\n\nx\n\n## C\n", 3, 5, []string{"A"}},
		{"an empty section", "# A\n\n## B\n## C\n", 3, 3, []string{"A"}},
		{"a hash in a code fence", "# A\n\n## B\n\n```sh\n# no heading\n```\n\nend\n", 3, 9, []string{"A"}},
		{"after front matter", "---\ntitle: x\n---\n\n# A\n\ntext\n", 5, 7, nil},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(tc.text), 0o644); err != nil {
			t.Fatal(err)
		}
		diff, err := gitdiff.LoadDiffNoGit(dir, "a.md")
		if err != nil {
			t.Fatal(err)
		}
		if s := sectionAt(diff, tc.line, tc.line); s == nil || s.To != tc.to || !slices.Equal(s.Path, tc.path) {
			t.Errorf("%s: %+v, want to %d under %v", tc.name, s, tc.to, tc.path)
		}
		if s := sectionAt(diff, 2, 2); s != nil {
			t.Errorf("%s: line 2 is no heading, got %+v", tc.name, s)
		}
	}
}

func TestSection_CommentReachesTheAgent(t *testing.T) {
	c, st := sectionReview(t)
	st = pickSection(t, c, st, "design")
	if st.SelectionLabel() != "L5-L11" || st.SelectionText != "Design" || st.SectionFrom() != 5 || st.SectionTo() != 11 {
		t.Errorf("the box is for %q %s, %d-%d", st.SelectionText, st.SelectionLabel(), st.SectionFrom(), st.SectionTo())
	}
	st = save(t, c, st, "move this to the end")
	if st.CommentMode != "" || st.SelectionText != "" || st.SectionTo() != 0 {
		t.Errorf("after saving: mode %q, text %q", st.CommentMode, st.SelectionText)
	}
	cm := st.Comments[0]
	if cm.LineSpan() != "section L5-L11" || cm.Snippet() != "Design" || openOn(st, "Design") != 1 {
		t.Errorf("the card says %q %q, list %+v", cm.LineSpan(), cm.Snippet(), st.ContentsList())
	}
	agent, err := LoadComments(c.CSVPath, false)
	if err != nil || len(agent) != 1 || agent[0].FromLine != 5 || agent[0].ToLine != 5 {
		t.Fatalf("the agent reads %+v (%v)", agent, err)
	}
	if s := agent[0].Section; s == nil || s.Heading != "Design" || s.Level != 2 || s.FromLine != 5 || s.ToLine != 11 || !slices.Equal(s.Path, []string{"Plan"}) {
		t.Errorf("the agent reads the section %+v", s)
	}

	// The entry opens the thread now. The heading itself takes its own comment,
	// whose box offers the section.
	if got := pickSection(t, c, st, "design"); got.ReplyingID != cm.ID || got.SelectionAnchor != 0 {
		t.Errorf("a second tap replies to %q", got.ReplyingID)
	}
	if st, err = c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 5, "to": 5})); err != nil {
		t.Fatal(err)
	}
	if o := st.SectionOffer(); st.SelectionAnchor != 5 || o == nil || o.Line != 5 || o.Lines != "L5-L11" {
		t.Errorf("a tap on the heading selects %d, offers %+v", st.SelectionAnchor, o)
	}
	st = save(t, c, st, "a better word?")
	if cm := st.Comments[1]; cm.IsSection() || cm.LineSpan() != "L5" {
		t.Errorf("a comment on the heading alone is %+v", cm)
	}
	if st, _ = c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 7, "to": 7})); st.SectionOffer() != nil {
		t.Error("a paragraph offers a section")
	}
}

// The comment follows its section when that moves and changes at once. A comment
// on all its lines would not.
func TestSection_FollowsAMoveAndAnEdit(t *testing.T) {
	c, st := sectionReview(t)
	st = save(t, c, pickSection(t, c, st, "design"), "move this to the end")
	st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 5, "to": 11}))
	if err != nil {
		t.Fatal(err)
	}
	st = save(t, c, st, "all lines")
	st = sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## Risks\n\nOne.\n\nTwo.\n\n## Design\n\nOther words.\n\n### Queue\n\nMore.\n\nAnd more.\n")
	if cm := st.Comments[0]; cm.FromLine != 11 || cm.AnchorOutdated() || cm.Anchor.Section.To != 19 {
		t.Errorf("the section comment is at %d (%s), %+v; want 11 to 19", cm.FromLine, cm.AnchorStatus, cm.Anchor.Section)
	}
	if cm := st.Comments[1]; cm.FromLine == 11 {
		t.Error("a comment on all lines follows too: then the heading need not be the anchor")
	}
	// The agent's commands read the file, which the next emit brings up to date.
	longer := "# Plan\n\nIntro.\n\n## Risks\n\nOne.\n\nTwo.\n\n## Design\n\nOther words.\n\n### Queue\n\nMore.\n\nAnd more.\n\nThe end.\n"
	if err := os.WriteFile(filepath.Join(c.RepoPath, "system.md"), []byte(longer), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded := c.loadCommentsFromDisk()
	now := slices.Clone(loaded)
	diff, err := c.loadDiffFresh("", "system.md")
	if err != nil {
		t.Fatal(err)
	}
	if !relocateComments(now, "system.md", diff) || loaded[0].Anchor.Section.To != 19 {
		t.Fatalf("placing a copy changed the original: %+v", loaded[0].Anchor.Section)
	}
	if err := c.persistAnchors(loaded, now); err != nil {
		t.Fatal(err)
	}
	if agent, err := LoadComments(c.CSVPath, false); err != nil || agent[0].Section == nil || agent[0].Section.ToLine != 21 || agent[0].Section.FromLine != 11 {
		t.Errorf("the agent's list says %+v (%v)", agent, err)
	}
}

func TestSection_HeadingRenamedOrGone(t *testing.T) {
	c, st := sectionReview(t)
	st = save(t, c, pickSection(t, c, st, "risks"), "too short")
	st = sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## Design\n\nText.\n\n### Queue\n\nMore.\n\n## What can fail\n\nOne.\n\nTwo.\n\nThree.\n")
	if cm := st.Comments[0]; cm.Snippet() != "What can fail" || cm.Anchor.Section.To != 19 || cm.AnchorOutdated() {
		t.Errorf("after a new name: %q %+v %s", cm.Snippet(), cm.Anchor.Section, cm.AnchorStatus)
	}
	st = sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## Design\n\nText.\n\n### Queue\n\nMore.\n\nWhat can fail\n\nOne.\n\nTwo.\n\nThree.\n")
	if cm := st.Comments[0]; !cm.AnchorOutdated() || openOn(st, "Queue")+openOn(st, "Design")+openOn(st, "Plan") != 0 {
		t.Errorf("after the heading became text: %s %+v", cm.AnchorStatus, cm.Anchor.Section)
	}
	// It is back: so is the comment.
	st = sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## What can fail\n\nOne.\n\nTwo.\n\nThree.\n")
	if cm := st.Comments[0]; cm.AnchorOutdated() || cm.FromLine != 5 {
		t.Errorf("after the heading came back: %s at %d", cm.AnchorStatus, cm.FromLine)
	}
}

func TestSection_EditAndReanchor(t *testing.T) {
	c, st := sectionReview(t)
	st = save(t, c, pickSection(t, c, st, "design"), "mvoe this")
	id := st.Comments[0].ID
	st = editBody(t, c, st, id, "move this")
	if cm := st.Comments[0]; len(st.Comments) != 1 || cm.Body != "move this" || !cm.IsSection() || cm.Snippet() != "Design" {
		t.Fatalf("after an edit: %+v", st.Comments)
	}
	st.Comments[0].AnchorStatus = anchorOutdated
	st, err := c.ReanchorComment(st, regionCtx("reanchorComment", map[string]any{"id": id}))
	if err != nil {
		t.Fatal(err)
	}
	st = save(t, c, pickSection(t, c, st, "risks"), "move this")
	if cm := st.Comments[0]; len(st.Comments) != 1 || cm.Snippet() != "Risks" || cm.FromLine != 13 || cm.AnchorOutdated() || cm.IsTextLevel() || st.CommentMode != "" {
		t.Errorf("after a move: %+v, mode %q", cm, st.CommentMode)
	}
	// To plain lines: a section no more.
	st.Comments[0].AnchorStatus = anchorOutdated
	if st, err = c.ReanchorComment(st, regionCtx("reanchorComment", map[string]any{"id": id})); err != nil {
		t.Fatal(err)
	}
	if st, err = c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 3, "to": 3})); err != nil {
		t.Fatal(err)
	}
	if st = save(t, c, st, "move this"); st.Comments[0].IsSection() || st.Comments[0].FromLine != 3 {
		t.Errorf("after a move to a line: %+v", st.Comments[0])
	}
}

// Another pick forgets the section, and leaving the file keeps what was typed.
func TestSection_PickIsForgottenAndDraftKept(t *testing.T) {
	c, st := sectionReview(t)
	st, err := c.SelectBlock(pickSection(t, c, st, "design"), regionCtx("selectBlock", map[string]any{"from": 3, "to": 3}))
	if err != nil {
		t.Fatal(err)
	}
	if st = save(t, c, st, "a line"); st.Comments[0].IsSection() {
		t.Error("a comment on a paragraph is on the section picked before")
	}
	st = pickSection(t, c, st, "design")
	st.DraftBody = "unsaved"
	st = c.materializeDraft(st)
	if len(st.Comments) != 2 || !st.Comments[1].Draft || !st.Comments[1].IsSection() {
		t.Errorf("the draft is %+v", st.Comments[len(st.Comments)-1])
	}
	if _, err := c.SelectSection(st, regionCtx("selectSection", map[string]any{"section": 3})); err == nil {
		t.Error("a line that is no heading was taken")
	}
}

func openOn(st HandcarState, heading string) int {
	for _, e := range st.ContentsList() {
		if e.Text == heading {
			return e.Open
		}
	}
	return 0
}

// A comment never goes to another section. When its own is gone it is outdated,
// and the agent is not handed it.
func TestSection_NeverOnAnother(t *testing.T) {
	phases := "# P\n\n## Phase 1\n\nBuild.\n\n### Tests\n\nUnit tests.\n\n## Phase 2\n\nShip.\n\n### Tests\n\nLoad tests.\n"
	for _, tc := range []struct {
		name, text string
		line       int
		after      string
		want       int // its heading's line, 0 for outdated
	}{
		{"deleted, and the next one takes its line", sectionDoc, 5, "# Plan\n\nIntro.\n\n## Risks\n\nOne.\n\nTwo.\n", 0},
		{"deleted, and another has its name", phases, 7, "# P\n\n## Phase 1\n\nBuild.\n\n## Phase 2\n\nShip.\n\n### Tests\n\nLoad tests.\n", 0},
		{"its parent changes places with one that has the same name inside", phases, 7, "# P\n\n## Phase 2\n\nShip.\n\n### Tests\n\nLoad tests.\n\n## Phase 1\n\nBuild.\n\n### Tests\n\nUnit tests.\n", 15},
		{"its parent gets a new name", phases, 7, "# P\n\n## Phase one\n\nBuild.\n\n### Tests\n\nUnit tests.\n\n## Phase 2\n\nShip.\n\n### Tests\n\nLoad tests.\n", 7},
		{"only the heading is deleted", sectionDoc, 9, "# Plan\n\nIntro.\n\n## Design\n\nText.\n\nMore.\n\n## Risks\n\nOne.\n\nTwo.\n", 0},
		{"moved under another parent, with other text", sectionDoc, 9, "# Plan\n\nIntro.\n\n## Design\n\nText.\n\n## Risks\n\nOne.\n\nTwo.\n\n### Queue\n\nOther words.\n", 15},
		{"a new name and new text, in its place", sectionDoc, 13, "# Plan\n\nIntro.\n\n## Design\n\nText.\n\n### Queue\n\nMore.\n\n## What can fail\n\nAll.\n", 13},
		{"twins with the same text under one parent", "# P\n\n## Note\n\nx\n\n## Note\n\nx\n", 3, "# P\n\nNew.\n\n## Note\n\nx\n\n## Note\n\nx\n", 0},
		{"no Markdown headings anymore", sectionDoc, 5, "Only text.\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := diagramReview(t)
			st := sectionEdit(t, c, HandcarState{}, tc.text)
			st, err := c.SelectSection(st, regionCtx("selectSection", map[string]any{"section": tc.line}))
			if err != nil {
				t.Fatal(err)
			}
			st = save(t, c, st, "remove this")
			st = sectionEdit(t, c, st, tc.after)
			cm := st.Comments[0]
			got := cm.FromLine
			if cm.AnchorOutdated() {
				got = 0
			}
			if got != tc.want {
				t.Errorf("the comment is at %d (%s) on %q, want %d", got, cm.AnchorStatus, cm.Snippet(), tc.want)
			}
			if agent, err := LoadComments(c.CSVPath, false); err != nil || (len(agent) == 0) != (tc.want == 0) {
				t.Errorf("the agent is handed %+v (%v)", agent, err)
			}
			// Nothing changes when nothing changed.
			before := st.Comments[0].Anchor.JSON()
			if st = sectionEdit(t, c, st, tc.after); st.Comments[0].Anchor.JSON() != before || st.Comments[0].FromLine != cm.FromLine {
				t.Errorf("a second look moved it to %d", st.Comments[0].FromLine)
			}
		})
	}
}

func TestSection_AfterANewNameItIsStillFound(t *testing.T) {
	c, st := sectionReview(t)
	st = save(t, c, pickSection(t, c, st, "design"), "move this")
	st = sectionEdit(t, c, st, strings.Replace(sectionDoc, "## Design", "## Architecture", 1))
	st = sectionEdit(t, c, st, strings.Replace(sectionDoc, "## Design", "New.\n\n## Architecture", 1))
	if cm := st.Comments[0]; cm.FromLine != 7 || cm.Snippet() != "Architecture" || cm.AnchorOutdated() || cm.Anchor.Section.To != 13 {
		t.Errorf("at %d on %q (%s) %+v", cm.FromLine, cm.Snippet(), cm.AnchorStatus, cm.Anchor.Section)
	}
}

// Headings that share a raw HTML block, headings with the same id, and headings
// in a quote.
func TestSection_ButtonsOfUnusualHeadings(t *testing.T) {
	c, _ := diagramReview(t)
	st := sectionEdit(t, c, HandcarState{}, "<h1>Tool</h1>\n<h3>Fast</h3>\n\nIntro.\n\n## A\n\n<h3>Usage</h3>\n\nof A\n\n> ## Note\n>\n> quoted\n\nmore of A\n\n## B\n\n<h3>Usage</h3>\n\nof B\n")
	var got []string
	for _, e := range st.ContentsList() {
		got = append(got, fmt.Sprintf("%s %d", e.Text, e.Section))
	}
	if want := []string{"Tool 1", "Fast 0", "A 6", "Usage 8", "Note 0", "B 18", "Usage 20"}; !slices.Equal(got, want) {
		t.Fatalf("the list is %v, want %v", got, want)
	}
	pick := func(line int) HandcarState {
		st, err := c.SelectSection(st, regionCtx("selectSection", map[string]any{"section": line}))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if got := pick(6).SelectionLabel(); got != "L6-L16" {
		t.Errorf("A, with a quote that holds a heading, is %s", got)
	}
	st = save(t, c, pick(20), "longer")
	if e := st.ContentsList(); e[3].Open != 0 || e[6].Open != 1 {
		t.Errorf("the count is on %+v", e)
	}
	if o, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 12, "to": 14})); err != nil || o.SectionOffer() != nil {
		t.Errorf("a quote offers %+v (%v)", o.SectionOffer(), err)
	}
}

// The box stays with its section when the file changes under it, and what was
// typed is not lost when the section is gone.
func TestSection_OpenBoxFollows(t *testing.T) {
	c, st := sectionReview(t)
	st = pickSection(t, c, st, "design")
	st.DraftBody = "move this"
	st = sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## Risks\n\nOne.\n\nTwo.\n\n## Design\n\nText.\n\n### Queue\n\nMore.\n")
	if st.SelectionLabel() != "L11-L17" || st.SelectionText != "Design" {
		t.Errorf("the box is for %q %s", st.SelectionText, st.SelectionLabel())
	}
	gone := sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## Risks\n\nOne.\n\nTwo.\n")
	if gone.CommentMode != commentKindFile || gone.DraftBody != "move this" || gone.SelectionAnchor != 0 {
		t.Errorf("with its section gone the box is %q with %q", gone.CommentMode, gone.DraftBody)
	}
	st = sectionEdit(t, c, st, sectionDoc)
	if st = save(t, c, st, "move this"); st.Comments[0].Snippet() != "Design" || st.Comments[0].FromLine != 5 {
		t.Errorf("saved %+v", st.Comments[0])
	}
}

func TestSection_WhatWasTypedGoesToTheThread(t *testing.T) {
	c, st := sectionReview(t)
	st = save(t, c, pickSection(t, c, st, "design"), "move this")
	st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 5, "to": 5}))
	if err != nil {
		t.Fatal(err)
	}
	st.DraftBody = "typed text"
	if got := pickSection(t, c, st, "design"); got.ReplyDraft != "typed text" || got.DraftBody != "" {
		t.Errorf("reply %q, draft %q", got.ReplyDraft, got.DraftBody)
	}
	// From an edit the thread opens clean, and the edit is over.
	st, err = c.EditComment(st, regionCtx("editComment", map[string]any{"id": st.Comments[0].ID}))
	if err != nil {
		t.Fatal(err)
	}
	if got := pickSection(t, c, st, "design"); got.EditingCommentID != "" || got.ReplyDraft != "" || got.DraftBody != "" {
		t.Errorf("editing %q, reply %q, draft %q", got.EditingCommentID, got.ReplyDraft, got.DraftBody)
	}
}

// In Editing mode: a new name typed in the heading, and Enter before it.
func TestSection_InTheEditor(t *testing.T) {
	c, st := sectionReview(t)
	st = save(t, c, pickSection(t, c, st, "design"), "move this")
	lines := strings.Split(strings.TrimSuffix(sectionDoc, "\n"), "\n")
	buffer := func(edit func([]BufferLine) []BufferLine) (pre, post []BufferLine, text string) {
		for i, l := range lines {
			pre = append(pre, BufferLine{ID: fmt.Sprint(i), Text: l})
		}
		post = edit(slices.Clone(pre))
		for _, l := range post {
			text += l.Text + "\n"
		}
		return pre, post, text
	}
	for _, tc := range []struct {
		name, heading string
		line          int
		edit          func([]BufferLine) []BufferLine
	}{
		{"a new name", "What we build", 5, func(b []BufferLine) []BufferLine { b[4].Text = "## What we build"; return b }},
		{"a line put before it", "Design", 6, func(b []BufferLine) []BufferLine {
			b[4].Text = "" // the first half of a split line keeps the id
			return slices.Insert(b, 5, BufferLine{ID: "new", Text: "## Design"})
		}},
	} {
		pre, post, text := buffer(tc.edit)
		if err := os.WriteFile(filepath.Join(c.RepoPath, "system.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		diff, err := c.loadDiffFresh("", "system.md")
		if err != nil {
			t.Fatal(err)
		}
		comments := slices.Clone(st.Comments)
		recaptureAnchors(comments, retrackComments(comments, "system.md", pre, post), diff)
		if cm := comments[0]; cm.FromLine != tc.line || cm.Snippet() != tc.heading || cm.AnchorStatus != anchorOK || cm.Anchor.JSON() == "" {
			t.Errorf("%s: at %d on %q (%s)", tc.name, cm.FromLine, cm.Snippet(), cm.AnchorStatus)
		}
	}

	// Its box opens there too.
	st, err := c.EditComment(st, regionCtx("editComment", map[string]any{"id": st.Comments[0].ID}))
	if err != nil {
		t.Fatal(err)
	}
	st.Editing = true
	for i, l := range strings.Split(strings.TrimSuffix(sectionDoc, "\n"), "\n") {
		st.EditTexts, st.EditIDs = append(st.EditTexts, l), append(st.EditIDs, fmt.Sprint(i))
	}
	if !slices.ContainsFunc(st.EditLines(), func(l EditLine) bool { return l.Composer }) {
		t.Error("no box in Editing mode")
	}
}

// A heading picked and left behind is not the phrase of the next comment.
func TestSection_LeftoverIsNoPhrase(t *testing.T) {
	c, st := sectionReview(t)
	st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 7, "to": 7}))
	if err != nil {
		t.Fatal(err)
	}
	st = save(t, c, st, "a line")
	st = pickSection(t, c, st, "design")
	if st, err = c.selectFile(st, "system.md"); err != nil {
		t.Fatal(err)
	}
	st.Comments[0].AnchorStatus = anchorOutdated
	if st, err = c.ReanchorComment(st, regionCtx("reanchorComment", map[string]any{"id": st.Comments[0].ID})); err != nil {
		t.Fatal(err)
	}
	if st, err = c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 3, "to": 3})); err != nil {
		t.Fatal(err)
	}
	if st = save(t, c, st, "a line"); st.Comments[0].IsTextLevel() || st.Comments[0].Snippet() != "" {
		t.Errorf("placed again as %+v", st.Comments[0])
	}
}

// No document makes the sections run backwards or past the end: an empty
// heading, say, has no text to give it a line.
func FuzzSectionsOf(f *testing.F) {
	for _, s := range []string{"text\n\n# A\n\n#\n", "# A\n#\n##\n", "#\n", "<h1></h1>\n# A\n\n<h2>B</h2>", "- # A\n\n# B", "A\n===\n\nB\n---\n", "---\na: 1\n---\n# A", "# A\r\n\r\n## B\r\n", "# A\n\n[x]: y\n\n#", "> # A\n#"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		diff, err := gitdiff.LoadDiffNoGit(dir, "a.md")
		if err != nil {
			t.Skip()
		}
		last := 0
		for _, s := range sectionsOf(diff) {
			if s.from <= last || s.To < s.from || s.To > len(sideContent(diff, "new")) {
				t.Errorf("%q: section %q is %d to %d, after %d", text, s.Heading, s.from, s.To, last)
			}
			last = s.from
		}
	})
}

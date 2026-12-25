package review

import (
	"os"
	"path/filepath"
	"slices"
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

func pickSection(t *testing.T, c *HandcarController, st HandcarState, id string) HandcarState {
	t.Helper()
	st, err := c.SelectSection(st, regionCtx("selectSection", map[string]any{"id": id}))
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
	if cm.LineSpan() != "section L5-L11" || cm.Snippet() != "Design" || st.SectionComments()["design"] != 1 {
		t.Errorf("the card says %q %q, counts %v", cm.LineSpan(), cm.Snippet(), st.SectionComments())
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
	if o := st.SectionOffer(); st.SelectionAnchor != 5 || o == nil || o.ID != "design" || o.Lines != "L5-L11" {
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
	if cm := st.Comments[0]; cm.Anchor.Section == nil || cm.Anchor.Section.To != cm.ToLine || len(st.SectionComments()) != 0 {
		t.Errorf("after the heading became text: %+v, counts %v", cm.Anchor.Section, st.SectionComments())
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
	if _, err := c.SelectSection(st, regionCtx("selectSection", map[string]any{"id": "nope"})); err == nil {
		t.Error("an unknown heading was taken")
	}
}

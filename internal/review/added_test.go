package review

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/livetemplate/handcar/csv"
)

// addedReview is a review of a.md alone, in a folder that also holds b.md and
// c.md, with one comment on each. b.md was added to it.
func addedReview(t *testing.T) *HandcarController {
	t.Helper()
	repo := t.TempDir()
	store := filepath.Join(repo, ".handcar")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &HandcarController{RepoPath: repo, NoGit: true, SingleFile: "a.md", CSVPath: filepath.Join(store, CommentsFileName)}
	var rows []csv.Row
	for _, f := range []string{"a.md", "b.md", "c.md"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte("# "+f+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, csv.Row{ID: "on-" + f, File: f, FromLine: 1, ToLine: 1, Side: "new", Body: "x", CreatedAt: time.Unix(0, 0)})
	}
	c.CSVWriter = csv.NewWriter(c.CSVPath)
	if err := c.CSVWriter.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := WriteSessionScope(c.CSVPath, "a.md"); err != nil {
		t.Fatal(err)
	}
	appendLine(t, AddedPath(c.CSVPath), AddedFile{File: "b.md", Title: "System"})
	return c
}

// An added file is in the review everywhere a file can be: the page, and what
// each of the agent's commands lists. A file nobody added stays out.
func TestAdded_ScopeAgreesEverywhere(t *testing.T) {
	c := addedReview(t)
	for _, f := range []string{"a.md", "b.md", "c.md"} {
		appendLine(t, QuestionsPath(c.CSVPath), QuestionSet{ID: "q-" + f, File: f, Kind: "file", Steps: []QuestionStep{{ID: "s", Prompt: "p", Options: []QuestionOption{{Label: "x"}, {Label: "y"}}}}})
	}
	st, err := c.Mount(HandcarState{Comments: c.loadCommentsFromDisk()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.SelectedFile != "a.md" || len(st.Files) != 2 || st.Files[1].Path != "b.md" || st.Files[1].CommentCount != 1 {
		t.Errorf("selected %q, files %+v; want a.md open, then b.md with its comment", st.SelectedFile, st.Files)
	}
	var page []string
	for _, cm := range st.scopedComments() {
		page = append(page, cm.File)
	}
	list, err := LoadComments(c.CSVPath, false)
	if err != nil {
		t.Fatal(err)
	}
	var agent []string
	for _, cm := range list {
		agent = append(agent, cm.File)
	}
	open, err := LoadOpenComments(c.CSVPath)
	if err != nil {
		t.Fatal(err)
	}
	questions, err := LoadQuestions(c.CSVPath, true)
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	for _, q := range questions {
		asked = append(asked, q.File)
	}
	want := []string{"a.md", "b.md"}
	if !slices.Equal(page, want) || !slices.Equal(agent, want) || !slices.Equal(asked, want) || !slices.Equal(open.IDs, []string{"on-a.md", "on-b.md"}) {
		t.Errorf("page %v, comments %v, questions %v, --all-open %v; want a.md and b.md in each", page, agent, asked, open.IDs)
	}
	if ImportScope(c.CSVPath, "b.md") != "" || ImportScope(c.CSVPath, "c.md") != "a.md" {
		t.Error("a remote comment can name an added file, and no other")
	}
}

// Approving a document vouches for that document: what the agent added beside
// it is there for comments.
func TestAdded_NotPartOfTheApproval(t *testing.T) {
	c := addedReview(t)
	st, err := c.Mount(HandcarState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.approvedFiles(st); len(got) != 1 || got["a.md"] == "" {
		t.Errorf("approved %v, want a.md alone", got)
	}
}

func TestAdded_ToggleLeadsThereAndBack(t *testing.T) {
	c := addedReview(t)
	st, err := c.Mount(HandcarState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tap := func(path string) {
		t.Helper()
		if st, err = c.ToggleAdded(st, regionCtx("toggleAdded", map[string]any{"path": path})); err != nil {
			t.Fatal(err)
		}
	}
	tap("b.md")
	if p := st.AddedPages(); st.SelectedFile != "b.md" || len(p) != 1 || !p[0].Open {
		t.Fatalf("selected %q, pages %+v; want b.md open", st.SelectedFile, p)
	}
	st.ShowAllComments = true // over the file: a tap brings the file back
	if st.AddedPages()[0].Open {
		t.Error("the button reads pressed while another page is on top")
	}
	tap("b.md")
	if st.ShowAllComments || st.SelectedFile != "b.md" {
		t.Errorf("a tap over another page: all comments %v, selected %q", st.ShowAllComments, st.SelectedFile)
	}
	tap("b.md")
	if st.SelectedFile != "a.md" {
		t.Errorf("a second tap leads to %q, want a.md", st.SelectedFile)
	}
	// A fresh page that opened on the added file has nowhere to go back to but
	// the document.
	st.SelectedFile, st.AddedFrom = "b.md", ""
	st, _ = c.selectFile(st, "b.md")
	tap("b.md")
	if st.SelectedFile != "a.md" {
		t.Errorf("back from a fresh page leads to %q, want a.md", st.SelectedFile)
	}
	if _, err := c.ToggleAdded(st, regionCtx("toggleAdded", map[string]any{"path": "c.md"})); err == nil {
		t.Error("a file nobody added opened")
	}
}

// The record's last line for a file is its title. A file that is gone, or that
// leads out of the folder, gets no button.
func TestAdded_WhatIsOffered(t *testing.T) {
	c := addedReview(t)
	path := AddedPath(c.CSVPath)
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(c.RepoPath, "link.md")); err != nil {
		t.Fatal(err)
	}
	for _, a := range []AddedFile{{File: "b.md", Title: "System today"}, {File: "gone.md", Title: "Gone"}, {File: "../x.md", Title: "Up"}, {File: "link.md", Title: "Link"}, {File: ".", Title: "Folder"}} {
		appendLine(t, path, a)
	}
	st, err := c.Mount(HandcarState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := st.AddedPages(); len(p) != 1 || p[0].Title != "System today" || len(st.Files) != 2 {
		t.Errorf("pages %+v, files %+v; want b.md alone, as \"System today\"", p, st.Files)
	}
}

// Joining a review is not an edit: no refresh notice, nothing for the agent. An
// edit of the file afterwards is one, and has its first text to go back to.
func TestAdded_JoinIsNotAnEdit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra []string // makes it a review of the whole folder
	}{{"one document", nil}, {"a folder", []string{"other.md"}}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSettleHarness(t, burstSettle, tc.extra...)
			diagram := filepath.Join(h.c.RepoPath, "system.md")
			writeStatus(t, diagram, "first")
			appendLine(t, AddedPath(h.c.CSVPath), AddedFile{File: "system.md", Title: "System"})
			has := func() bool { _, ok := h.vs.LatestSHAs()["system.md"]; return ok }
			h.waitFor("the added file's first version", 2*time.Second, has)
			time.Sleep(2 * burstSettle)
			if len(tc.extra) == 0 { // in a folder the file itself is a new one
				if gen, evs := h.c.reviewedGen.Load(), h.filesChanged(); gen != 0 || len(evs) != 0 {
					t.Fatalf("joining asked for %d refreshes and sent %+v", gen, evs)
				}
			}
			before := h.c.reviewedGen.Load()
			writeStatus(t, diagram, "second")
			h.settled(before + 1)
			if hist, err := h.vs.FileHistory("system.md"); err != nil || len(hist) != 2 {
				t.Errorf("history %+v (%v), want the first text and the edit", hist, err)
			}
		})
	}
}

// The document's own edit is not lost when a file joins before it settled.
func TestAdded_JoinKeepsAPendingEdit(t *testing.T) {
	h := newSettleHarness(t, burstSettle)
	h.edit("v1 by the agent")
	h.waitFor("pending edits", time.Second, h.c.editsSettling.Load)
	writeStatus(t, filepath.Join(h.c.RepoPath, "system.md"), "diagram")
	appendLine(t, AddedPath(h.c.CSVPath), AddedFile{File: "system.md", Title: "System"})
	h.settled(1)
	evs := h.filesChanged()
	if len(evs) != 1 || !slices.Contains(evs[0].Files, "doc.md") {
		t.Errorf("events %+v, want one that names doc.md", evs)
	}
}

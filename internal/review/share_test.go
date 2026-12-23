package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/livetemplate"
)

func actionBy(person string, data map[string]interface{}) *livetemplate.Context {
	return livetemplate.NewContext(context.TODO(), "action", data).WithUserID(person)
}

// sharedReview is a review of one file, already shared with Sara, and a page
// each for its owner and for her.
func sharedReview(t *testing.T) (c *HandcarController, owner, sara HandcarState) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "doc.md"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _ = newStatusController(t)
	c.CSVWriter = csv.NewWriter(c.CSVPath)
	c.RepoPath, c.NoGit, c.SingleFile = dir, true, "doc.md"
	c.UIPrefsPath = filepath.Join(dir, "ui-prefs.json")
	c.ShareWith = func(name string) (Share, error) {
		return Share{Name: name, Links: []ShareLink{{URL: "http://192.168.1.2:1/?token=x"}}}, nil
	}
	owner = mountAs(t, c, "")
	owner, err := c.ShareReview(owner, actionBy("", map[string]interface{}{"reviewer": "  Sara  Lee "}))
	if err != nil || owner.ShareError != "" || len(owner.Shares) != 1 || owner.Shares[0].Name != "Sara Lee" {
		t.Fatalf("share: %v %q %+v", err, owner.ShareError, owner.Shares)
	}
	return c, owner, mountAs(t, c, "Sara Lee")
}

func mountAs(t *testing.T, c *HandcarController, person string) HandcarState {
	t.Helper()
	state, err := c.Mount(HandcarState{}, actionBy(person, nil))
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func commentAs(t *testing.T, c *HandcarController, state HandcarState, line int, body string) HandcarState {
	t.Helper()
	state.SelectionAnchor, state.SelectionEnd, state.SelectionSide = line, line, "new"
	state, err := c.AddComment(state, actionBy(state.Person, map[string]interface{}{"body": body}))
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func refreshed(t *testing.T, c *HandcarController, state HandcarState) HandcarState {
	t.Helper()
	state, err := c.CommentsChanged(state, nil)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// A guest's comment carries their name on every page and to the agent, and an
// edit or a delete by one person reaches the other's open page.
func TestShare_CommentsCarryTheName(t *testing.T) {
	c, owner, sara := sharedReview(t)
	sara = commentAs(t, c, sara, 1, "from Sara")
	owner = commentAs(t, c, refreshed(t, c, owner), 2, "from the owner")
	sara = refreshed(t, c, sara)

	by := func(s HandcarState, body string) Comment {
		for _, cm := range s.Comments {
			if cm.Body == body {
				return cm
			}
		}
		t.Fatalf("no comment %q in %+v", body, s.Comments)
		return Comment{}
	}
	if cm := by(owner, "from Sara"); cm.Byline != "Sara Lee" || !cm.NotMine {
		t.Errorf("Sara's on the owner's page: byline %q, NotMine %v", cm.Byline, cm.NotMine)
	}
	if cm := by(owner, "from the owner"); cm.Byline != "" || cm.NotMine {
		t.Errorf("the owner's on their own page: byline %q, NotMine %v", cm.Byline, cm.NotMine)
	}
	if cm := by(sara, "from the owner"); cm.Byline != ownerByline || !cm.NotMine {
		t.Errorf("the owner's on Sara's page: byline %q, NotMine %v", cm.Byline, cm.NotMine)
	}
	sent, err := LoadComments(c.CSVPath, false)
	if err != nil || len(sent) != 2 || sent[0].Author != "Sara Lee" || sent[1].Author != "" {
		t.Fatalf("the agent gets %+v (%v), want both comments and Sara's named", sent, err)
	}

	// Only the writer rewrites or deletes; both resolve.
	id := by(owner, "from Sara").ID
	for name, act := range map[string]func(HandcarState, *livetemplate.Context) (HandcarState, error){
		"edit": c.EditComment, "delete": c.DeleteComment, "re-anchor": c.ReanchorComment,
	} {
		if _, err := act(owner, actionBy("", map[string]interface{}{"id": id})); !errors.Is(err, errNotYours) {
			t.Errorf("the owner's %s of Sara's comment: %v", name, err)
		}
	}
	if owner, err = c.ToggleResolved(owner, actionBy("", map[string]interface{}{"id": id})); err != nil {
		t.Fatal(err)
	}
	if sara = refreshed(t, c, sara); !by(sara, "from Sara").Resolved {
		t.Error("the owner's Resolve did not reach Sara's page")
	}
	if _, err = c.DeleteComment(sara, actionBy("Sara Lee", map[string]interface{}{"id": id})); err != nil {
		t.Fatal(err)
	}
	if owner = refreshed(t, c, owner); len(owner.Comments) != 1 {
		t.Errorf("Sara's delete did not reach the owner's page: %+v", owner.Comments)
	}
}

// A draft, the view settings and the Viewed marks are each person's own.
func TestShare_WhatIsYourOwn(t *testing.T) {
	c, owner, sara := sharedReview(t)
	sara.SelectionAnchor, sara.SelectionEnd, sara.SelectionSide, sara.DraftBody = 1, 1, "new", "half a thought"
	sara = c.materializeDraft(sara)
	if len(sara.Comments) != 1 || !sara.Comments[0].Draft {
		t.Fatalf("no draft: %+v", sara.Comments)
	}
	if owner = refreshed(t, c, owner); len(owner.Comments) != 0 {
		t.Errorf("the owner sees Sara's draft: %+v", owner.Comments)
	}

	saveUIPrefs(c.UIPrefsPath, UIPrefs{ThemeMode: "light", Editor: EditorVSCode, DisabledChecks: []string{"x"}})
	sara, _ = c.CycleTheme(sara, actionBy("Sara Lee", nil))
	sara, _ = c.CycleTheme(sara, actionBy("Sara Lee", nil))
	if got := loadUIPrefs(c.UIPrefsPath); got.ThemeMode != "light" || got.Editor != EditorVSCode {
		t.Errorf("Sara's mode changed the owner's settings: %+v", got)
	}
	sara = mountAs(t, c, "Sara Lee")
	if sara.ThemeMode != "dark" || sara.Editor != "" || len(sara.DisabledChecks) != 1 {
		t.Errorf("Sara's page: mode %q, IDE %q, checks off %v; want her mode, no IDE, the owner's checks", sara.ThemeMode, sara.Editor, sara.DisabledChecks)
	}

	if _, err := c.ToggleViewed(sara, actionBy("Sara Lee", map[string]interface{}{"path": "doc.md"})); err != nil {
		t.Fatal(err)
	}
	if mountAs(t, c, "").ViewedFiles["doc.md"] || !mountAs(t, c, "Sara Lee").ViewedFiles["doc.md"] {
		t.Error("Sara's Viewed mark is not hers alone")
	}
}

// Two people deciding on different suggestions from pages that have not heard
// of each other keep both decisions.
func TestShare_DecisionsDoNotOverwrite(t *testing.T) {
	c, _, _ := sharedReview(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(c.CSVPath), library.SuggestionsFile), []byte(
		`{"id":"s1","file":"doc.md","from_line":1,"to_line":1,"original":"one","proposed":"ONE"}
{"id":"s2","file":"doc.md","from_line":3,"to_line":3,"original":"three","proposed":"THREE"}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	owner, sara := mountAs(t, c, ""), mountAs(t, c, "Sara Lee")
	c.RejectSuggestion(sara, actionBy("Sara Lee", map[string]interface{}{"id": "s1"}))
	c.RejectSuggestion(owner, actionBy("", map[string]interface{}{"id": "s2"}))
	got := map[string]string{}
	for _, d := range loadDecisions(c.decisionsPath()) {
		got[d.SuggestionID] = d.By
	}
	if by, ok := got["s1"]; !ok || by != "Sara Lee" {
		t.Errorf("Sara's decision: %q, %v", by, ok)
	}
	if by, ok := got["s2"]; !ok || by != "" {
		t.Errorf("the owner's decision: %q, %v", by, ok)
	}
}

// What a guest says is work for the agent, and never teaches the owner's
// preferences.
func TestShare_GuestsDoNotTeach(t *testing.T) {
	c, owner, sara := sharedReview(t)
	store := filepath.Dir(c.CSVPath)
	sara = commentAs(t, c, sara, 1, "from Sara")
	id := sara.Comments[0].ID
	if _, err := c.PostReply(sara, actionBy("Sara Lee", map[string]interface{}{"id": id, "body": "and this"})); err != nil {
		t.Fatal(err)
	}
	if n := library.ReviewerSignals(store); n != 0 {
		t.Errorf("Sara's comment and reply count as %d signals", n)
	}
	if _, err := library.Resolve(store + ":" + id); err == nil || !strings.Contains(err.Error(), "Sara Lee") {
		t.Errorf("citing Sara's comment: %v, want it refused by name", err)
	}
	commentAs(t, c, refreshed(t, c, owner), 2, "mine")
	if n := library.ReviewerSignals(store); n != 1 {
		t.Errorf("the owner's comment counts as %d signals, want 1", n)
	}
	if th := loadThreads(c.CSVPath); len(th) != 1 || th[0].Who() != "Sara Lee" || !hasUnreadReviewerReply(th) {
		t.Errorf("Sara's reply: %+v, want it named and handed to the agent", th)
	}
}

func TestShare_Names(t *testing.T) {
	reversed := "a" + string(rune(0x202e)) + "b" // text direction override
	for typed, ok := range map[string]bool{"Sara": true, "José Ñ": true, "李雷": true, "": false, "   ": false,
		"agent": false, "Reviewer": false, "OWNER": false, reversed: false, strings.Repeat("x", 41): false} {
		if _, err := cleanGuestName(typed); (err == nil) != ok {
			t.Errorf("name %q: %v, want accepted %v", typed, err, ok)
		}
	}
}

// Whoever ends the review, everyone's page says so, and names the other one.
func TestShare_EndNamesWhoEnded(t *testing.T) {
	c, owner, sara := sharedReview(t)
	sara, err := c.EndSession(sara, actionBy("Sara Lee", nil))
	if err != nil {
		t.Fatal(err)
	}
	owner, _ = c.ReviewEnded(owner, nil)
	sara, _ = c.ReviewEnded(sara, nil)
	if !owner.SessionEnded || owner.EndedBy != "Sara Lee" || sara.EndedBy != "" {
		t.Errorf("owner's page: ended %v by %q; Sara's: by %q", owner.SessionEnded, owner.EndedBy, sara.EndedBy)
	}
}

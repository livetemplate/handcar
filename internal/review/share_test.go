package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// A guest opens the files of the review and no other, whichever action asks,
// and no link turns editing on for them.
func TestShare_GuestOpensOnlyReviewedFiles(t *testing.T) {
	c, owner, sara := sharedReview(t)
	if err := os.WriteFile(filepath.Join(c.RepoPath, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, act := range map[string]func(HandcarState) (HandcarState, error){
		"selectFile": func(s HandcarState) (HandcarState, error) {
			return c.SelectFile(s, actionBy(s.Person, map[string]interface{}{"path": ".env"}))
		},
		"setURLHash": func(s HandcarState) (HandcarState, error) {
			return c.SetURLHash(s, actionBy(s.Person, map[string]interface{}{"hash": "#.env"}))
		},
		"jumpToSearchResult": func(s HandcarState) (HandcarState, error) {
			return c.JumpToSearchResult(s, actionBy(s.Person, map[string]interface{}{"file": ".env", "new": "1"}))
		},
		"jumpToAnchor": func(s HandcarState) (HandcarState, error) {
			return c.JumpToAnchor(s, actionBy(s.Person, map[string]interface{}{"file": ".env", "line": "1"}))
		},
		"jumpToQuizLine": func(s HandcarState) (HandcarState, error) {
			return c.JumpToQuizLine(s, actionBy(s.Person, map[string]interface{}{"file": ".env", "line": "1"}))
		},
	} {
		if got, _ := act(sara); got.SelectedFile != "doc.md" || got.CurrentDiff == nil || got.CurrentDiff.Path != "doc.md" {
			t.Errorf("a guest's %s opened %q", name, got.SelectedFile)
		}
	}
	for _, hash := range []string{"#:edit", "#doc.md:edit"} {
		data := map[string]interface{}{"hash": hash}
		if got, _ := c.SetURLHash(sara, actionBy("Sara Lee", data)); got.Editing {
			t.Errorf("the link %s turned editing on for a guest", hash)
		}
		if got, _ := c.SetURLHash(owner, actionBy("", data)); !got.Editing {
			t.Errorf("the link %s no longer opens the editor for the owner", hash)
		}
	}
}

// Two people who act in the same instant, or from pages that are behind, keep
// what each of them did.
func TestShare_NothingIsOverwritten(t *testing.T) {
	c, _, _ := sharedReview(t)
	if err := os.WriteFile(SuggestionPath(c.CSVPath), []byte(
		`{"id":"s1","file":"doc.md","from_line":1,"to_line":1,"original":"one","proposed":"ONE"}
{"id":"s2","file":"doc.md","from_line":3,"to_line":3,"original":"three","proposed":"THREE"}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	owner, sara := mountAs(t, c, ""), mountAs(t, c, "Sara Lee")
	c.HideSuggestion(sara, actionBy("Sara Lee", map[string]interface{}{"id": "s1"}))
	c.HideSuggestion(owner, actionBy("", map[string]interface{}{"id": "s2"}))
	if got := mountAs(t, c, "").Hidden; len(got) != 2 {
		t.Errorf("hidden after each hid one: %+v", got)
	}
	for range 20 {
		if err := writeDecisions(c.decisionsPath(), nil); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for id, s := range map[string]HandcarState{"s1": mountAs(t, c, "Sara Lee"), "s2": mountAs(t, c, "")} {
			wg.Go(func() { c.RejectSuggestion(s, actionBy(s.Person, map[string]interface{}{"id": id})) })
		}
		wg.Wait()
		if got := loadDecisions(c.decisionsPath()); len(got) != 2 {
			t.Fatalf("two rejects at once kept %d", len(got))
		}
	}
}

// A page that still shows the text from before an edit keeps its cards on that
// text, and does not write those old lines over the new ones on disk.
func TestShare_CardsStayWithTheTextShown(t *testing.T) {
	c, owner, sara := sharedReview(t)
	owner = commentAs(t, c, owner, 2, "about two")
	sara = refreshed(t, c, sara)
	if err := os.WriteFile(filepath.Join(c.RepoPath, "doc.md"), []byte("new\nnew\none\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	owner = mountAs(t, c, "") // the owner refreshed: the comment is on line 4 now
	if owner.Comments[0].FromLine != 4 {
		t.Fatalf("after a refresh the comment is on line %d, want 4", owner.Comments[0].FromLine)
	}
	sara = refreshed(t, c, sara)
	if got := sara.Comments[0].FromLine; got != 2 {
		t.Errorf("on the page that still shows the old text the comment is on line %d, want 2", got)
	}
	if _, err := c.ToggleResolved(sara, actionBy("Sara Lee", map[string]interface{}{"id": sara.Comments[0].ID})); err != nil {
		t.Fatal(err)
	}
	if on := c.loadCommentsFromDisk()[0]; on.FromLine != 4 || !on.Resolved {
		t.Errorf("on disk after her save: line %d, resolved %v; want 4, true", on.FromLine, on.Resolved)
	}
}

// The text one person is typing survives the other ending the review, and a
// guest's approval is not kept as the owner's.
func TestShare_EndKeepsDraftsAndApprovals(t *testing.T) {
	c, owner, sara := sharedReview(t)
	c.LibraryDir = t.TempDir()
	owner.SelectionAnchor, owner.SelectionEnd, owner.SelectionSide, owner.DraftBody = 1, 1, "new", "not done"
	if _, err := c.endSession(sara, true); err != nil {
		t.Fatal(err)
	}
	c.ReviewEnded(owner, nil)
	if got := mountAs(t, c, "").Comments; len(got) != 1 || !got[0].Draft || got[0].Body != "not done" {
		t.Errorf("the owner's unfinished comment: %+v", got)
	}
	doc := filepath.Join(c.RepoPath, "doc.md")
	approvals := func() string {
		b, _ := os.ReadFile(filepath.Join(c.LibraryDir, library.ApprovalsFile))
		return string(b)
	}
	if strings.Contains(approvals(), filepath.Base(doc)) {
		t.Errorf("Sara's approval is in the owner's library: %s", approvals())
	}
	if _, err := c.endSession(mountAs(t, c, ""), true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(approvals(), filepath.Base(doc)) {
		t.Error("the owner's own approval is no longer kept")
	}
}

func TestShare_QuitAndPauseReachTheOther(t *testing.T) {
	c, owner, sara := sharedReview(t)
	owner, _ = c.ToggleAgentPause(owner, actionBy("", nil))
	if sara = refreshed(t, c, sara); !sara.AgentPaused {
		t.Error("Sara's page does not show the owner's pause")
	}
	c.Quit(sara, actionBy("Sara Lee", nil))
	if owner, _ = c.ReviewEnded(owner, nil); !owner.Quitting || owner.SessionEnded {
		t.Errorf("after Sara quit, the owner's page: stopping %v, ended %v", owner.Quitting, owner.SessionEnded)
	}
}

// After a restart the owner types the name again, maybe in another case.
func TestShare_NameInAnotherCase(t *testing.T) {
	c, _, sara := sharedReview(t)
	commentAs(t, c, sara, 1, "mine")
	again := mountAs(t, c, "sara lee")
	if len(again.Comments) != 1 || again.Comments[0].NotMine {
		t.Fatalf("her comment is not hers: %+v", again.Comments)
	}
	if _, err := c.DeleteComment(again, actionBy("sara lee", map[string]interface{}{"id": again.Comments[0].ID})); err != nil {
		t.Error(err)
	}
}

// A live site that starts after a guest's page opened is shown at the address
// the guest reached, not at the owner's own.
func TestShare_LateSiteUsesTheGuestsAddress(t *testing.T) {
	c := &HandcarController{}
	ctx := livetemplate.NewContext(context.WithValue(context.Background(), requestHostKey{}, "192.168.1.5:4000"), "", nil)
	var state HandcarState
	c.applyLive(&state, ctx)
	c.ProxyBaseURL = "http://127.0.0.1:5000/"
	state, _ = c.LiveAttached(state, livetemplate.NewContext(context.Background(), "liveAttached", nil))
	if state.ProxyBaseURL != "http://192.168.1.5:5000/" {
		t.Errorf("the site is at %q", state.ProxyBaseURL)
	}
}

// The page of a guest's box is opened in the owner's browser, inside the site,
// so only a page of the site can be stored.
func TestShare_BoxOpensOnlyThisSite(t *testing.T) {
	for url, ok := range map[string]bool{"/": true, "/a/b?q=1&r=http://x": true, "/café": true, "/x:y": true,
		"javascript:alert(1)": false, "http://evil.example/": false, "//evil.example/": false, "/\\evil.example/": false,
		"/\t/evil.example": false, "page": false} {
		c := &HandcarController{ExternalMode: true}
		state, _ := c.SetProxyURL(HandcarState{Person: "Sara"}, actionBy("Sara", map[string]interface{}{"url": url}))
		if got := state.CurrentURL == url; got != ok {
			t.Errorf("page %q accepted: %v, want %v", url, got, ok)
		}
	}
}

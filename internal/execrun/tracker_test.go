package execrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
)

// fakeTracker records what a run sends to a ticket.
type fakeTracker struct {
	sent   []string // the moves and notes, in order
	ticket Ticket
}

func (f *fakeTracker) Match(u string) (string, bool) {
	return "github.com/acme/app", strings.Contains(u, "/issues/")
}
func (f *fakeTracker) States(context.Context, string) ([]string, error) {
	return []string{"bug", "in progress", "needs review", "closed"}, nil
}
func (f *fakeTracker) Move(_ context.Context, _, from, state string) error {
	f.sent = append(f.sent, "move "+from+" → "+state)
	f.ticket.State = state
	return nil
}
func (f *fakeTracker) Note(_ context.Context, _, text string) error {
	f.sent = append(f.sent, "note "+text)
	f.ticket.Comments = append(f.ticket.Comments, TicketComment{Author: "me", Body: text})
	return nil
}
func (f *fakeTracker) Read(context.Context, string) (Ticket, error) { return f.ticket, nil }
func (f *fakeTracker) Restore(_ string, before Ticket, moved string) string {
	return "put back " + before.State + " from " + moved
}

// toTicketApproval is a plan-first run from an issue, at its goal and plan page.
func toTicketApproval(t *testing.T, tr *fakeTracker) *session {
	t.Helper()
	return toTicketApprovalAt(t, tr, "")
}

// toTicketApprovalAt is toTicketApproval in a repository whose origin is origin
// ("" for none).
func toTicketApprovalAt(t *testing.T, tr *fakeTracker, origin string) *session {
	t.Helper()
	s := newSession(t, "https://github.com/acme/app/issues/412", Options{})
	s.lib, s.trackers = t.TempDir(), []Tracker{tr}
	tr.ticket = Ticket{State: "open", Labels: []string{"bug"}}
	r, _ := s.store.Load(s.id)
	if origin != "" {
		execruntest.Git(t, r.Repo, "remote", "add", "origin", origin)
	}
	r.PlanFirst = true
	if err := s.store.Save(r); err != nil {
		t.Fatal(err)
	}
	s.call(false)
	s.write(planFile, samplePlan)
	s.call(true)
	s.write(goalFile, buildGoal)
	if _, r, err := s.call(true); !errors.Is(err, ErrHandedOff) || r.Stage != StageGoalReview {
		t.Fatalf("stage %q err %v", r.Stage, err)
	}
	return s
}

// The page asks, once per tracker, which state each step moves the ticket to,
// offering the states that fit; and whether to send the "started" update. Nothing
// is sent before the approval, and Send sends the mapped move and the note.
func TestTracker_StepOnlyAfterApproval(t *testing.T) {
	tr := &fakeTracker{}
	s := toTicketApproval(t, tr)
	var mapQ, sendQ bool
	for _, q := range s.reviews.asked {
		switch {
		case strings.HasPrefix(q.ID, mapQuestion):
			mapQ = len(q.Steps) == 3 && q.Steps[0].Options[0].Label == "in progress" && q.Steps[1].Options[0].Label == "needs review" && q.Steps[2].Options[0].Label == "closed"
		case strings.HasPrefix(q.ID, besideQuestion+"ticket-started-"):
			sendQ = len(q.Steps[0].Shown) == 1 && strings.HasPrefix(q.Steps[0].Shown[0].Text, "handcar: work on this has started.")
		}
	}
	if !mapQ || !sendQ {
		t.Fatalf("questions: %+v", s.reviews.asked)
	}
	if len(tr.sent) != 0 {
		t.Fatalf("sent before the approval: %q", tr.sent)
	}
	s.reviews.steps = map[string][]string{stepStarted: {"in progress"}, stepReview: {"needs review"}, stepDone: {"closed"}, "send": {ticketSend}}
	s.approvePage(approvalFile)
	out, r, _ := s.call(true)
	if r.Stage != StageBuild || !slices.Equal(tr.sent, []string{"move  → in progress", "note handcar: work on this has started. The goal and the plan are approved."}) {
		t.Fatalf("sent %q stage %q\n%s", tr.sent, r.Stage, out)
	}
	if r.TicketBefore == nil || r.TicketBefore.State != "open" || r.TicketMoved != "in progress" || r.TicketMe != "me" {
		t.Errorf("ticket state: %+v moved %q me %q", r.TicketBefore, r.TicketMoved, r.TicketMe)
	}
	// Kept: a later run on this tracker is not asked the mapping again.
	if qs := (Deps{Library: s.lib, Trackers: s.trackers}).ticketQuestions(context.Background(), r); len(qs) != 1 || strings.HasPrefix(qs[0].ID, mapQuestion) {
		t.Errorf("asked again: %+v", qs)
	}
	if got := (Deps{Trackers: s.trackers}).RestoreTicket(r); got != "put back open from in progress" {
		t.Errorf("restore = %q", got)
	}
}

// Skip sends nothing.
func TestTracker_SkipSendsNothing(t *testing.T) {
	tr := &fakeTracker{}
	s := toTicketApproval(t, tr)
	s.reviews.steps = map[string][]string{stepStarted: {"in progress"}, "send": {ticketSkip}}
	s.approvePage(approvalFile)
	if _, r, _ := s.call(true); r.Stage != StageBuild || len(tr.sent) != 0 {
		t.Fatalf("stage %q sent %q", r.Stage, tr.sent)
	}
}

// A comment from the reviewer's account that exec did not post is shown.
func TestTracker_ChangesExecDidNotMakeAreShown(t *testing.T) {
	tr := &fakeTracker{}
	s := toTicketApproval(t, tr)
	s.reviews.steps = map[string][]string{"send": {ticketSend}}
	s.approvePage(approvalFile)
	_, r, _ := s.call(true)
	tr.ticket.Comments = append(tr.ticket.Comments, TicketComment{Author: "me", Body: "Fixed in main, closing."})
	d := Deps{Store: s.store, Library: s.lib, Trackers: s.trackers, Reviews: s.reviews, Out: &s.out}
	d.ticketStep(context.Background(), r, r.ReviewStore, stepReview, []string{"https://github.com/acme/app/pull/431"})
	if !strings.Contains(r.TicketNote, "1 comment on the ticket from your account that exec did not post") {
		t.Errorf("note %q", r.TicketNote)
	}
	if !slices.Contains(tr.sent, "note handcar: the pull request is open: https://github.com/acme/app/pull/431.") {
		t.Errorf("sent %q", tr.sent)
	}
}

// GitHub issues go through gh; a command tracker through the user's commands.
func TestTracker_GitHubAndCommand(t *testing.T) {
	var calls []string
	g := GitHubIssues{Run: func(_ context.Context, stdin string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " ")+"|"+stdin)
		if args[0] == "label" {
			return []byte("bug\nin review\n"), nil
		}
		if args[0] == "issue" && args[1] == "view" {
			return []byte(`{"state":"OPEN","labels":[{"name":"bug"}],"comments":[{"author":{"login":"me"},"body":"hi"}]}`), nil
		}
		return nil, nil
	}}
	ctx := context.Background()
	u := "https://github.com/acme/app/issues/412"
	if key, ok := g.Match(u); !ok || key != "github.com/acme/app" {
		t.Fatalf("match %q %v", key, ok)
	}
	if _, ok := g.Match("https://github.com/acme/app/pull/3"); ok {
		t.Error("a pull request is not a ticket")
	}
	states, _ := g.States(ctx, u)
	tk, _ := g.Read(ctx, u)
	_ = g.Move(ctx, u, "", "in review")
	_ = g.Move(ctx, u, "in review", "closed")
	_ = g.Note(ctx, u, "a note")
	if !slices.Equal(states, []string{"bug", "in review", "closed"}) || tk.State != "open" || tk.Comments[0].Author != "me" {
		t.Errorf("states %q ticket %+v", states, tk)
	}
	for _, want := range []string{"issue edit " + u + " --add-label in review|", "issue close " + u + "|", "issue comment " + u + " --body-file -|a note"} {
		if !slices.Contains(calls, want) {
			t.Errorf("no %q in %q", want, calls)
		}
	}
	if got := g.Restore(u, Ticket{State: "open"}, "closed"); got != "gh issue reopen "+u {
		t.Errorf("restore = %q", got)
	}

	lib := t.TempDir()
	if err := os.WriteFile(filepath.Join(lib, trackersFile), []byte(`{"jira.example.com":{"note":"jira comment {url}","move":"jira move {url} {state}"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var cmds []string
	c := CommandTracker{Library: lib, Run: func(_ context.Context, stdin, command string) ([]byte, error) {
		cmds = append(cmds, command+"|"+stdin)
		return nil, nil
	}}
	ju := "https://jira.example.com/browse/APP-7"
	if key, ok := c.Match(ju); !ok || key != "jira.example.com" {
		t.Fatalf("command match %q %v", key, ok)
	}
	_ = c.Move(ctx, ju, "", "In Review")
	_ = c.Note(ctx, ju, "a note")
	if !slices.Equal(cmds, []string{
		`jira move "$HANDCAR_TICKET_URL" "$HANDCAR_TICKET_STATE" [HANDCAR_TICKET_URL=` + ju + ` PREREVIEW_TICKET_URL=` + ju + ` HANDCAR_TICKET_STATE=In Review PREREVIEW_TICKET_STATE=In Review]|`,
		`jira comment "$HANDCAR_TICKET_URL" [HANDCAR_TICKET_URL=` + ju + ` PREREVIEW_TICKET_URL=` + ju + ` HANDCAR_TICKET_STATE= PREREVIEW_TICKET_STATE=]|a note`,
	}) {
		t.Errorf("commands %q", cmds)
	}
	if _, ok := c.Match("https://other.example.com/x/1"); ok {
		t.Error("a host with no commands matched")
	}
}

// A link or state a shell would read as code reaches a command as data only.
func TestTracker_CommandValuesAreNotCode(t *testing.T) {
	lib := t.TempDir()
	out := filepath.Join(t.TempDir(), "got")
	if err := os.WriteFile(filepath.Join(lib, trackersFile), []byte(`{"jira.example.com":{"note":"cat > /dev/null","move":"printf '%s|%s' {url} {state} > `+out+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := CommandTracker{Library: lib}
	u, state := "https://jira.example.com/browse/APP-7?x=$(touch pwned)", "Done'; touch pwned2; '"
	if err := c.Move(context.Background(), u, "", state); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); string(got) != u+"|"+state {
		t.Errorf("the command got %q", got)
	}
	for _, f := range []string{"pwned", "pwned2"} {
		if _, err := os.Stat(f); err == nil {
			os.Remove(f)
			t.Errorf("%s was run", f)
		}
	}
	if _, ok := (GitHubIssues{}).Match("https://github.com/a;b/c/issues/1"); ok {
		t.Error("a GitHub link with shell characters matched")
	}
}

// A ticket in the repository's own remote gets its note with no question, and
// the page asks neither Send nor the states. The remote can be an ssh or an
// https address.
func TestTicket_OwnIssueSends(t *testing.T) {
	for _, origin := range []string{"git@github.com:acme/app.git", "https://github.com/Acme/app"} {
		tr := &fakeTracker{}
		s := toTicketApprovalAt(t, tr, origin)
		if askedWith(s, besideQuestion+"ticket-") != nil || askedWith(s, mapQuestion) != nil {
			t.Fatalf("%s: the page asked about the ticket: %+v", origin, s.reviews.asked)
		}
		card := askedWith(s, keptQuestion)
		if card == nil || !strings.Contains(card.Steps[0].Prompt, "issues/412 gets a note at each step") {
			t.Fatalf("%s: the card: %+v", origin, card)
		}
		s.approvePage(approvalFile)
		if _, r := s.next(); r.Stage != StageBuild {
			t.Fatalf("%s: stage %q", origin, r.Stage)
		}
		if len(tr.sent) != 1 || !strings.HasPrefix(tr.sent[0], "note handcar: work on this has started") {
			t.Errorf("%s: sent %v", origin, tr.sent)
		}
	}
}

// A ticket in another repository is still asked about: a note there reaches
// people the reviewer may not know. Nothing is sent before the approval.
func TestTicket_ForeignIssueAsks(t *testing.T) {
	tr := &fakeTracker{}
	s := toTicketApprovalAt(t, tr, "git@github.com:someone/else.git")
	if askedWith(s, besideQuestion+"ticket-") == nil || askedWith(s, keptQuestion) != nil {
		t.Fatalf("the page asked %+v", s.reviews.asked)
	}
	if len(tr.sent) != 0 {
		t.Errorf("sent before the approval: %v", tr.sent)
	}
}

// A GitHub issue is closed when the work is merged and moves at no other step,
// unless the reviewer kept a mapping, which then decides.
func TestTicket_GitHubClosesAtMerge(t *testing.T) {
	d := Deps{Library: t.TempDir()}
	gh := GitHubIssues{}
	if got := d.ticketState(gh, "github.com/a/b", stepDone); got != "closed" {
		t.Errorf("done = %q", got)
	}
	for _, step := range []string{stepStarted, stepReview} {
		if got := d.ticketState(gh, "github.com/a/b", step); got != "" {
			t.Errorf("%s = %q", step, got)
		}
	}
	d.updateTicket("github.com/a/b", func(m map[string]string) map[string]string {
		m[ticketMappedKey], m[stepDone] = "1", "shipped"
		return m
	})
	if got := d.ticketState(gh, "github.com/a/b", stepDone); got != "shipped" {
		t.Errorf("kept done = %q", got)
	}
	d.updateTicket("github.com/c/d", func(m map[string]string) map[string]string {
		m[ticketMappedKey], m[stepStarted] = "1", "doing" // a mapping that leaves done alone
		return m
	})
	if got := d.ticketState(gh, "github.com/c/d", stepDone); got != "" {
		t.Errorf("a kept mapping without done = %q", got)
	}
}

// An entry from before the marker, or an empty one, is a mapping the reviewer
// answered; one holding only Send or Skip is not, and forgetting leaves none.
func TestTicket_LegacyEntryCountsAsMapped(t *testing.T) {
	d := Deps{Library: t.TempDir()}
	gh := GitHubIssues{}
	d.updateTicket("github.com/a/b", func(m map[string]string) map[string]string { return m }) // mapping left everything alone
	d.updateTicket("github.com/c/d", func(m map[string]string) map[string]string {
		m[stepDone], m[ticketSendKey] = "shipped", keptSend
		return m
	})
	d.updateTicket("github.com/e/f", func(m map[string]string) map[string]string {
		m[ticketSendKey] = keptSend
		return m
	})
	if got := d.ticketState(gh, "github.com/a/b", stepDone); got != "" {
		t.Errorf("an old empty mapping closed the ticket: %q", got)
	}
	if got := d.ticketState(gh, "github.com/c/d", stepDone); got != "shipped" {
		t.Errorf("an old mapping with a state = %q", got)
	}
	if got := d.ticketState(gh, "github.com/e/f", stepDone); got != "closed" {
		t.Errorf("Send alone is not a mapping: %q", got)
	}
	d.updateTicket("github.com/e/f", func(m map[string]string) map[string]string {
		delete(m, ticketSendKey)
		if len(m) == 0 {
			return nil
		}
		return m
	})
	if _, ok := loadTicketMaps(d.Library)["github.com/e/f"]; ok {
		t.Error("an emptied entry was kept")
	}
}

func TestRemoteKey(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:acme/app.git":          "github.com/acme/app",
		"https://github.com/Acme/app/":         "github.com/acme/app",
		"ssh://git@github.com/acme/app.git":    "github.com/acme/app",
		"https://user@github.com/acme/app":     "github.com/acme/app",
		"ssh://git@github.com:22/acme/app.git": "github.com/acme/app",
	} {
		if got := remoteKey(in); got != want {
			t.Errorf("remoteKey(%q) = %q, want %q", in, got, want)
		}
	}
}

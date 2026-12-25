package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// agentChecksFrom loads the checks a command runs on the agent's own text from
// a checks folder and a learned-checks folder (turned-off checks: TestRunReply_Check).
func agentChecksFrom(t *testing.T, user, learned map[string]string) agentChecks {
	t.Helper()
	dirs := map[string]map[string]string{"user": user, "learned": learned}
	paths := map[string]string{}
	for name, files := range dirs {
		d := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for f, body := range files {
			if err := os.WriteFile(filepath.Join(d, f), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		paths[name] = d
	}
	return newAgentChecks(checks.Load(checks.UserDirs(paths["user"], paths["learned"])...))
}

// report prints what ac says about pieces.
func report(ac agentChecks, w io.Writer, t library.AgentText, pieces []agentPiece) {
	found, notes := ac.read(t, pieces, nil)
	printNotes(w, append(found, notes...))
}

const (
	noBasically = "extends: existence\nname: No basically\nmessage: Cut 'basically'.\ntokens: [basically]\n"
	replyOnly   = "extends: existence\nname: Reply length\nmessage: Say what you changed, not how.\nfiles: [reply.md]\ntokens: [refactored]\n"
	replyJudge  = "---\nkind: judge\nname: Reply says what changed\nfiles: [reply.md]\n---\nDoes the reply say what changed, in one line?\n"
	docJudge    = "---\nkind: judge\nname: Lead with the point\n---\nDoes each section lead with its point?\n"
)

// TestAgentTextCheck: the agent's reply, suggestion and quiz text is checked
// under its own name (reply.md, suggestion.md, quiz.md), so a check's `files:`
// picks it; the built-in checks don't run on it (too noisy on one line), but a
// suggestion's proposed text is file text and gets them. Findings and scoped
// judges are reported.
func TestAgentTextCheck(t *testing.T) {
	ac := agentChecksFrom(t, map[string]string{"reply-judge.md": replyJudge, "doc-judge.md": docJudge},
		map[string]string{"learned-l1.yml": noBasically, "learned-l2.yml": replyOnly})
	long := "The reply is basically a very long sentence that keeps going on and on with words that add nothing at all, only to pass forty words and so trip the built-in sentence length check here, which wants a long one to fire on, so here are some more words."

	var out bytes.Buffer
	report(ac, &out, library.ReplyText, []agentPiece{{Label: "reply", Name: "reply.md", Lines: []string{"I refactored it, basically."}}})
	got := out.String()
	for _, want := range []string{"reply:1:18: warning: Cut 'basically'. (No basically)", "reply:1:3: warning: Say what you changed, not how. (Reply length)",
		`Reply says what changed`, "Does the reply say what changed, in one line?"} {
		if !strings.Contains(got, want) {
			t.Errorf("reply report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Lead with the point") {
		t.Errorf("an unscoped (whole-document) judge was asked about a reply:\n%s", got)
	}
	// A check scoped to replies doesn't fire on a README.
	out.Reset()
	report(ac, &out, library.SuggestionText, []agentPiece{{Label: "suggestion s1 (README.md)", Name: "README.md", Lines: []string{"I refactored it."}, FileText: true}})
	if strings.Contains(out.String(), "Reply length") {
		t.Errorf("a reply-only check fired on a README:\n%s", out.String())
	}

	// No built-ins on agent text: a filler word and a 40-word sentence in a reply
	// print nothing (with no other check matching)...
	bare := agentChecksFrom(t, nil, nil)
	out.Reset()
	report(bare, &out, library.ReplyText, []agentPiece{{Label: "reply", Name: "reply.md", Lines: []string{long}}})
	if out.Len() != 0 {
		t.Errorf("built-in checks ran on a reply:\n%s", out.String())
	}
	// ...but the same text proposed for docs/a.md is file text: the built-ins run.
	out.Reset()
	report(bare, &out, library.SuggestionText, []agentPiece{
		{Label: "suggestion s1 (docs/a.md)", Name: "docs/a.md", Lines: []string{long}, FileText: true},
		{Label: "suggestion s2 (main.go)", Name: "main.go", Lines: []string{long}, FileText: true},
	})
	got = out.String()
	if !strings.Contains(got, "suggestion s1 (docs/a.md):1:") || !strings.Contains(got, "(Sentence length)") || !strings.Contains(got, "(Filler intensifiers)") {
		t.Errorf("a suggestion for docs/a.md wasn't checked as prose:\n%s", got)
	}
	if strings.Contains(got, "main.go") {
		t.Errorf("code was prose-checked:\n%s", got)
	}
}

// TestSuggestionPieces: a suggestion's note is checked as suggestion.md and its
// proposed text under its own file's path.
func TestSuggestionPieces(t *testing.T) {
	ps := suggestionPieces([]review.Suggestion{{ID: "s1", File: "docs/a.md", ProposedText: "a\nb", Note: "shorter"}})
	if len(ps) != 2 || ps[0].Name != "suggestion.md" || ps[0].Lines[0] != "shorter" ||
		ps[1].Name != "docs/a.md" || !ps[1].FileText || len(ps[1].Lines) != 2 {
		t.Fatalf("pieces = %+v", ps)
	}
}

// The checks exec runs on a draft are the reviewer's own, picked by the kind of
// text: a check scoped to goal.md finds in a goal and not in a plan, and the
// built-ins stay out.
func TestDraftFindings(t *testing.T) {
	user, lib := t.TempDir(), t.TempDir()
	t.Setenv("HANDCAR_CHECKS_DIR", user)
	t.Setenv("HANDCAR_LIBRARY_DIR", lib)
	rule := "extends: existence\nname: Goal filler\nmessage: Cut 'simply'.\nfiles: [goal.md]\ntokens: [simply]\n"
	if err := os.WriteFile(filepath.Join(user, "goal-filler.yml"), []byte(rule), 0o644); err != nil {
		t.Fatal(err)
	}
	long := "This sentence simply keeps going on and on with words that add nothing at all, only to pass forty words and so trip the built-in sentence length check, which wants a long one, so here are more words still."
	if got := draftFindings("goal.md", long); len(got) != 1 || !strings.Contains(got[0], "goal.md:1:15: warning: Cut 'simply'. (Goal filler)") {
		t.Errorf("goal findings = %q", got)
	}
	if got := draftFindings("plan.md", long); len(got) != 0 {
		t.Errorf("plan findings = %q", got)
	}
}

// A text with weak wording is held once and posted at the second try, whatever
// it says then. A clean one is posted at once, and the next text in the same
// thread is checked again.
func TestHoldWording_OnceThenPosts(t *testing.T) {
	dir := t.TempDir()
	reply := func(text string) (string, error) {
		var out bytes.Buffer
		err := holdWording(&out, dir, library.ReplyText, []string{"c1"}, replyPieces(text))
		return out.String(), err
	}
	if out, err := reply("I cleared the cache on each save."); err != nil || out != "" {
		t.Fatalf("a clean reply: %v, %q", err, out)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a clean reply left files: %v", left)
	}
	for round := range 2 {
		out, err := reply("The cache was cleared.")
		if !errors.Is(err, errWording) {
			t.Fatalf("round %d: a passive reply was not held: %v", round, err)
		}
		for _, want := range []string{"HELD", "reply:1:11: 'was cleared' hides who acts", "(active)", "be read in two ways?"} {
			if !strings.Contains(out, want) {
				t.Errorf("the held text lacks %q:\n%s", want, out)
			}
		}
		if _, err := reply("The cache was still cleared."); err != nil {
			t.Fatalf("round %d: the second try was held: %v", round, err)
		}
	}
	// A fix that leaves nothing to find ends the round too.
	if _, err := reply("The cache was cleared."); err == nil {
		t.Fatal("not held")
	}
	if _, err := reply("The server cleared the cache."); err != nil {
		t.Fatal(err)
	}
	if _, err := reply("The cache was cleared."); err == nil {
		t.Error("the next reply in the thread was not checked")
	}
}

// A check that cannot remember never stops a post.
func TestHoldWording_PostsWhenItCannotRemember(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := holdWording(io.Discard, filepath.Join(file, "store"), library.ReplyText, []string{"c1"}, replyPieces("It was cleared.")); err != nil {
		t.Errorf("held: %v", err)
	}
}

// What the replaced text says already is not the agent's wording, and code is
// not prose.
func TestSuggestedText_OnlyNewWording(t *testing.T) {
	bare := agentChecksFrom(t, nil, nil)
	find := func(file, was, now string) []string {
		found, _ := bare.read(library.SuggestionText, suggestionPieces([]review.Suggestion{{ID: "s", File: file, OriginalText: was, ProposedText: now}}), nil)
		return found
	}
	if got := find("a.md", "The cache was cleared.", "The cache was cleared on save."); len(got) != 0 {
		t.Errorf("the author's own passive was found: %v", got)
	}
	if got := find("a.md", "The cache was cleared.", "The cache was cleared. The file was saved."); len(got) != 1 {
		t.Errorf("found %v, want the new passive", got)
	}
	if got := find("a.md", "Was  cleared on save.", "The cache was cleared on save."); len(got) != 0 {
		t.Errorf("the author's own passive was found with other capitals: %v", got)
	}
	if got := find("a.go", "", "// The cache was cleared."); len(got) != 0 {
		t.Errorf("code was checked: %v", got)
	}
}

// Each command that posts the agent's words holds weak ones once, with nothing
// written, and an id the agent leaves out does not hold it again.
func TestCommands_HoldWeakWordingOnce(t *testing.T) {
	const weak = "The cache was cleared."
	payload := func(t *testing.T, json string) string {
		f := filepath.Join(t.TempDir(), "p.json")
		if err := os.WriteFile(f, []byte(json), 0o644); err != nil {
			t.Fatal(err)
		}
		return f
	}
	for name, c := range map[string]struct {
		run  func(root string) error
		file string
	}{
		"reply": {func(root string) error { return runReply([]string{"--out", root, "--body", weak, "c1"}) }, review.AgentRepliesFileName},
		"suggest": {func(root string) error {
			return runSuggest([]string{"--out", root, "--file", payload(t, `{"file":"f.md","from_line":1,"original":"a","proposed":"b","note":"`+weak+`"}`)})
		}, review.SuggestionFileName},
		"ask": {func(root string) error {
			return runAsk([]string{"--out", root, "--file", payload(t, `{"file":"f","from_line":1,"to_line":1,"steps":[{"prompt":"Which?","options":[{"label":"A","detail":"`+weak+`"},{"label":"B"}]}]}`)})
		}, review.QuestionsFileName},
		"quiz": {func(root string) error {
			return runQuiz([]string{"--out", root, "--file", payload(t, `{"file":"f","questions":[{"probe":"consequence","prompt":"What?","options":["x","y"],"answer":0,"why":"`+weak+`","from_line":1,"to_line":1}]}`)})
		}, review.QuizFileName},
		"explain": {func(root string) error {
			return runExplain([]string{"--out", root, "--file", payload(t, `{"steps":[{"title":"Start","body":"`+weak+`","anchors":[{"file":"f","from_line":1,"to_line":1}]}]}`)})
		}, review.ExplainFileName},
		"withdraw": {func(root string) error { return runWithdraw([]string{"--out", root, "--reason", weak, "s1"}) }, "withdrawn.jsonl"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			seedStore(t, root, []csv.Row{row("c1")})
			if name == "withdraw" {
				seedSuggestion(t, root, "s1")
			}
			posted := func() bool { _, err := os.Stat(filepath.Join(root, ".handcar", c.file)); return err == nil }
			var err error
			out := captureStderr(t, func() { err = c.run(root) })
			if !errors.Is(err, errWording) || posted() || !strings.Contains(out, "'was cleared' hides who acts") {
				t.Fatalf("first try: %v, posted %v\n%s", err, posted(), out)
			}
			captureStderr(t, func() { err = c.run(root) })
			if err != nil || !posted() {
				t.Fatalf("second try: %v, posted %v", err, posted())
			}
		})
	}
}

// A retry that names only some of what was held, or corrects a suggestion's
// lines, is the second try.
func TestHoldWording_RetryIsKnown(t *testing.T) {
	suggest := func(id string, line int) []string {
		return suggestionKeys([]review.Suggestion{{ID: id, File: "a.md", FromLine: line, ToLine: line}})
	}
	for name, c := range map[string]struct{ first, retry []string }{
		"in another order":   {[]string{"withdraw s1", "withdraw s2"}, []string{"withdraw s2", "withdraw s1"}},
		"only one of two":    {[]string{"withdraw s1", "withdraw s2"}, []string{"withdraw s2"}},
		"at another line":    {suggest("s1", 12), suggest("s1", 14)},
		"with a new made id": {suggest("made-1", 12), suggest("made-2", 12)},
	} {
		dir := t.TempDir()
		hold := func(keys []string) error {
			return holdWording(io.Discard, dir, library.ReplyText, keys, replyPieces("The cache was cleared."))
		}
		if err := hold(c.first); !errors.Is(err, errWording) {
			t.Fatalf("%s: not held: %v", name, err)
		}
		if err := hold(c.retry); err != nil {
			t.Errorf("%s: held again", name)
		}
		if left := library.ReadJSON[map[string]string](filepath.Join(dir, wordingFile)); len(left) != 0 {
			t.Errorf("%s: still remembered after the post: %v", name, left)
		}
	}
}

// Withdrawing what is already withdrawn stays a no-op, whatever the reason says.
func TestWithdraw_AgainIsNotHeld(t *testing.T) {
	root := t.TempDir()
	seedAgentItems(t, root)
	if err := runWithdraw([]string{"--out", root, "--reason", "The text moved on.", "s1"}); err != nil {
		t.Fatal(err)
	}
	if err := runWithdraw([]string{"--out", root, "--reason", "The text was cut.", "s1"}); err != nil {
		t.Errorf("a no-op was held: %v", err)
	}
}

// `exec ask` refuses bad questions before it looks at the wording, so the refusal
// does not use up the hold.
func TestExecAsk_RefusesBeforeItHolds(t *testing.T) {
	f := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(f, []byte(`{"steps":[{"prompt":"The cache was cleared. Which one?","options":[{"label":"A"}]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	err := execAsk(execrun.Store{Root: t.TempDir()}, []string{"r-0a1b", "--file", f}, io.Discard)
	if err == nil || errors.Is(err, errWording) || !strings.Contains(err.Error(), "options") {
		t.Errorf("want the refusal of one option, got %v", err)
	}
}

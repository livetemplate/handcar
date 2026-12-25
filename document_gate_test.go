package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/plain"
)

const (
	clearDoc = "# The login\n\nA failed login is tried once more.\n"
	wordyDoc = "# The login\n\nIn order to help, a failed login is tried once more.\n"
)

// launchDoc opens path as an agent does and returns what it printed, and
// whether it opened. An open review is stopped.
func launchDoc(t *testing.T, env []string, args ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command(prereviewBin(t), append([]string{"--agent", "--port", "0", "--host", "127.0.0.1"}, args...)...)
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(60*time.Second, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	var out strings.Builder
	open := false
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		out.WriteString(sc.Text() + "\n")
		if strings.HasPrefix(sc.Text(), "STORE ") {
			open = true
			break
		}
	}
	if open {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	return out.String(), open
}

// A document an agent wrote from scratch (--draft) is checked before its link is
// printed. Any other opens at once.
func TestLaunch_DocumentCheckedFirst(t *testing.T) {
	repo := execruntest.GitRepo(t)
	doc := filepath.Join(repo, "doc.md")
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(doc, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := append(isolatedEnv(t.TempDir()), "HANDCAR_EXEC_CLAUDE="+execruntest.FakeReader(t))

	put(wordyDoc)
	if out, open := launchDoc(t, env, doc); !open || strings.Contains(out, "HELD") || strings.Contains(out, "READER") {
		t.Fatalf("an existing document did not open at once:\n%s", out)
	}
	if out, open := launchDoc(t, env, "--draft", "--as-is", doc); open {
		t.Fatalf("--draft and --as-is together opened it:\n%s", out)
	}
	out, open := launchDoc(t, env, "--draft", doc)
	if open || strings.Contains(out, "READY") || !strings.Contains(out, "HELD") || !strings.Contains(out, "stock phrase") {
		t.Fatalf("a document that fails its checks was opened:\n%s", out)
	}
	if out, open = launchDoc(t, env, "--as-is", doc); !open || strings.Contains(out, "HELD") {
		t.Fatalf("--as-is did not open it:\n%s", out)
	}
	put(clearDoc)
	if out, open = launchDoc(t, env, "--draft", doc); !open || !strings.Contains(out, "READER") {
		t.Fatalf("a clear document was not read and opened:\n%s", out)
	}
	// The same text again is not read again, and neither is committed text.
	if out, open = launchDoc(t, env, "--draft", doc); !open || strings.Contains(out, "READER") {
		t.Fatalf("shown text was checked again:\n%s", out)
	}
	put(wordyDoc)
	execruntest.Git(t, repo, "add", ".")
	execruntest.Git(t, repo, "commit", "-q", "-m", "doc")
	if out, open = launchDoc(t, env, "--draft", doc); !open {
		t.Fatalf("committed text was held:\n%s", out)
	}
}

// The reader of an open document ends with the review.
func TestLaunch_ReaderEndsWithTheReview(t *testing.T) {
	dir := t.TempDir()
	doc, pidFile, claude := filepath.Join(dir, "doc.md"), filepath.Join(dir, "pid"), filepath.Join(dir, "claude")
	if err := os.WriteFile(doc, []byte(clearDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claude, []byte("#!/bin/sh\necho $$ > '"+pidFile+".new'\nmv '"+pidFile+".new' '"+pidFile+"'\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(prereviewBin(t), "--agent", "--port", "0", "--host", "127.0.0.1", doc)
	cmd.Env = append(isolatedEnv(t.TempDir()), "HANDCAR_EXEC_CLAUDE="+claude)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	pid := 0
	for end := time.Now().Add(30 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no reader started")
		}
		if data, err := os.ReadFile(pidFile); err == nil {
			if pid, err = strconv.Atoi(strings.TrimSpace(string(data))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if processAlive(pid) {
		t.Errorf("the reader (pid %d) still runs", pid)
	}
}

type readerFunc func(task string) (string, error)

func (f readerFunc) Read(_ context.Context, task string) (string, error) { return f(task) }

func TestDocumentGate(t *testing.T) {
	t.Setenv("HANDCAR_LIBRARY_DIR", t.TempDir())
	var out bytes.Buffer
	says := func(verdict string) readerFunc {
		return func(task string) (string, error) {
			_, rest, _ := strings.Cut(task, "\nTEXT ")
			return "TEXT " + rest[:12] + "\n" + verdict, nil
		}
	}
	gate := func(old, text string, r readerFunc) documentGate {
		out.Reset()
		return documentGate{Kind: plain.Document, Name: "doc.md", Text: text, Old: old, Store: t.TempDir(), State: documentStateFile, Reader: r, Out: &out}
	}

	t.Run("only new text counts", func(t *testing.T) {
		var asked string
		g := gate(wordyDoc, wordyDoc+"\nThen the user signs in again.\n", func(task string) (string, error) {
			asked = task
			return says("CLEAR")(task)
		})
		if open, err := g.check(t.Context()); err != nil || open != nil {
			t.Fatalf("held for old text: %v %v\n%s", open, err, out.String())
		}
		if !strings.Contains(asked, "Only these lines are new: 5.") {
			t.Errorf("the reader is not told which lines are new:\n%s", asked)
		}
	})
	t.Run("shown after the tries, with what is open", func(t *testing.T) {
		g := gate("", clearDoc, says("BIG document: \"once more\" the user may expect three\nNOT CLEAR"))
		for try := 1; try < plain.MaxTries; try++ {
			if _, err := g.check(t.Context()); !errors.Is(err, errHeld) {
				t.Fatalf("try %d: %v", try, err)
			}
		}
		open, err := g.check(t.Context())
		if err != nil || len(open) != 1 || !strings.Contains(open[0], "the user may expect three") {
			t.Fatalf("after the tries: %v %v", open, err)
		}
		// Opened again with the same text, it still says so, and asks no reader.
		if err := g.shown(open); err != nil {
			t.Fatal(err)
		}
		reads := g.Reader
		g.Reader = nil
		if again, err := g.check(t.Context()); err != nil || len(again) != 1 {
			t.Fatalf("opened again: %v %v", again, err)
		}
		// An edit somewhere else does not make the open problem an accepted one.
		g.Reader, g.Text = reads, strings.Replace(clearDoc, "# The login\n", "", 1)
		if _, err := g.check(t.Context()); !errors.Is(err, errHeld) {
			t.Fatalf("after an edit elsewhere: %v", err)
		}
	})
	t.Run("a reader reads what is shown with failed counts", func(t *testing.T) {
		g := gate("", wordyDoc, says("CLEAR"))
		for try := 1; try < plain.MaxTries; try++ {
			if _, err := g.check(t.Context()); !errors.Is(err, errHeld) || strings.Contains(out.String(), "READER") {
				t.Fatalf("try %d: %v\n%s", try, err, out.String())
			}
		}
		open, err := g.check(t.Context())
		if err != nil || len(open) != 1 || !strings.Contains(open[0], "stock phrase") || !strings.Contains(out.String(), "READER") {
			t.Fatalf("the last try: %v %v\n%s", open, err, out.String())
		}
	})
	t.Run("an open document is checked later", func(t *testing.T) {
		g := gate("", wordyDoc, says("BIG document: \"once more\" the user may expect three\nNOT CLEAR"))
		now, later := g.look()
		if len(now) != 1 || !strings.Contains(now[0], "stock phrase") || later == nil {
			t.Fatalf("at the start: %v", now)
		}
		open, ok := later(t.Context())
		if !ok || len(open) != 2 || open[0] != now[0] || !strings.Contains(open[1], "the user may expect three") {
			t.Fatalf("later: %v %v", open, ok)
		}
		if err := g.shown(open); err != nil {
			t.Fatal(err)
		}
		if now, later = g.look(); len(now) != 2 || later != nil {
			t.Fatalf("the same text again: %v, asks a reader: %v", now, later != nil)
		}
		// That it opened does not mean that it passed: as a draft, it is held.
		d := g
		d.State, d.Other = documentStateFile, openStateFile
		g.State, g.Other = openStateFile, documentStateFile
		if err := errors.Join(os.Remove(filepath.Join(g.Store, documentStateFile)), g.shown(open)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.check(t.Context()); !errors.Is(err, errHeld) {
			t.Fatalf("a draft that opened with problems is not held: %v", err)
		}
		// A reader of the open document that ends now leaves the tries alone.
		if err := g.shown(open); err != nil || d.load(d.State).Tries != 1 {
			t.Fatalf("the held draft has %d tries: %v", d.load(d.State).Tries, err)
		}
		// One that opened with no problem is not read again.
		if err := g.shown(nil); err != nil {
			t.Fatal(err)
		}
		if open, err := d.check(t.Context()); err != nil || open != nil {
			t.Fatalf("a draft that was read already: %v %v", open, err)
		}
		// With no reader, the agent is not asked for one.
		g = gate("", clearDoc, func(string) (string, error) { return "", errors.New("not found") })
		if now, later = g.look(); len(now) != 0 || later == nil {
			t.Fatalf("a clear text: %v", now)
		}
		if open, ok := later(t.Context()); ok || open != nil || g.load(g.State).Reading || strings.Contains(out.String(), "reader-task.md") {
			t.Fatalf("no reader: %v %v\n%s", open, ok, out.String())
		}
	})
	t.Run("an edit calls the reader back", func(t *testing.T) {
		g := gate("", clearDoc, func(string) (string, error) { return "", errors.New("not found") })
		if _, err := g.check(t.Context()); !errors.Is(err, errHeld) {
			t.Fatal(err)
		}
		g.Text = wordyDoc
		if _, err := g.check(t.Context()); !errors.Is(err, errHeld) || g.load(g.State).Reading {
			t.Fatalf("still waits for a reader of the old text: %v", err)
		}
	})
	t.Run("no reader is said", func(t *testing.T) {
		g := gate("", clearDoc, func(string) (string, error) { return "", errors.New("not found") })
		if _, err := g.check(t.Context()); !errors.Is(err, errHeld) || !strings.Contains(out.String(), "reader-task.md") {
			t.Fatalf("the agent is not asked to start a reader: %v\n%s", err, out.String())
		}
		if err := os.WriteFile(filepath.Join(g.Store, "reader-answer.md"), []byte("NO READER: no sub-agents"), 0o600); err != nil {
			t.Fatal(err)
		}
		open, err := g.check(t.Context())
		if err != nil || len(open) != 1 || !strings.Contains(open[0], "No new reader checked this before you: no sub-agents") {
			t.Fatalf("%v %v", open, err)
		}
	})
}

// The review page's checks follow the text: handcar counts again, and a reader's
// problem goes once a line it quotes changes. Each problem stands at its quote.
func TestDocumentGate_Results(t *testing.T) {
	t.Setenv("HANDCAR_LIBRARY_DIR", t.TempDir())
	read := "# The login\n\nIn order to help, a failed login is tried **once** more.\n\n| Story | When |\n|---|---|\n| Lock the user | milestone 2 |\n\nA user who waits\nlong gives up.\n"
	reader := fromReader + "\"tried once more\" The user may expect \"three tries\"."
	row := fromReader + "“Lock the user | milestone 2” Nothing says how to unlock."
	wrapped := fromReader + "\"who waits long\" How long?"
	bare := fromReader + "the whole text never says who it is for."
	bare2 := fromReader + "the whole text never says when."
	g := documentGate{Kind: plain.Document, Name: "doc.md", Text: read}
	results := g.results([]string{"doc.md:3: counted at the launch (plain-words)", reader, row, wrapped, bare, bare2})
	// at names each finding by its check and its place.
	at := func(text string) []string {
		var out []string
		for _, r := range results(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) {
			if (r.Status == checks.StatusFail) != (len(r.Findings) > 0) {
				t.Errorf("%s: %s with %d findings", r.ID, r.Status, len(r.Findings))
			}
			for _, f := range r.Findings {
				out = append(out, fmt.Sprintf("%s %d:%d-%d:%d", r.ID, f.Line, f.FromCol, f.EndLine, f.ToCol))
			}
		}
		return out
	}
	const word, once, lock, waits, all, all2 = "plain-words 3:0-3:11", "new-reader 3:36-3:55", "new-reader 7:2-7:15", "new-reader 9:7-10:4", "new-reader 1:0-1:11", "new-reader 1:0-1:10"
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"the same text":       {read, []string{word, once, lock, waits, all, all2}},
		"other marks":         {strings.Replace(read, "**once**", "_once_", 1), []string{word, "new-reader 3:36-3:53", lock, waits, all, all2}},
		"the counted phrase":  {strings.Replace(read, "In order to help, a", "A", 1), []string{lock, waits, all, all2}},
		"a quoted passage":    {strings.Replace(read, "**once** more", "three more times", 1), []string{word, lock, waits, all, all2}},
		"a quoted cell":       {strings.Replace(read, "milestone 2", "milestone 1", 1), []string{word, once, waits, all, all2}},
		"a new stock phrase":  {read + "\nIt is robust.\n", []string{word, "plain-words 12:6-12:12", once, lock, waits, all, all2}},
		"the text moved down": {"New.\n\n" + read, []string{"plain-words 5:0-5:11", "new-reader 5:36-5:55", "new-reader 9:2-9:15", "new-reader 11:7-12:4", "new-reader 1:0-1:4", "new-reader 1:0-1:3"}},
	} {
		if got := at(tc.text); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}

	// What git has is not checked.
	g.Old = read
	if got := g.results(nil)(strings.Split(read, "\n")); len(got) != 2 || got[0].Status != checks.StatusPass || got[1].Status != checks.StatusPass {
		t.Errorf("a committed text: %+v", got)
	}
	// A document that no reader could read says so.
	got := g.results([]string{noReader + "no sub-agents."})([]string{"A text."})
	if r := got[len(got)-1]; r.ID != "new-reader" || r.Status != checks.StatusError || !strings.Contains(r.Err, "no sub-agents") {
		t.Errorf("no reader: %+v", r)
	}
}

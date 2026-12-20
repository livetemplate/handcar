package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// A document an agent opens is checked before its link is printed.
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
	out, open := launchDoc(t, env, doc)
	if open || strings.Contains(out, "READY") || !strings.Contains(out, "HELD") || !strings.Contains(out, "stock phrase") {
		t.Fatalf("a document that fails its checks was opened:\n%s", out)
	}
	if out, open = launchDoc(t, env, "--as-is", doc); !open || strings.Contains(out, "HELD") {
		t.Fatalf("--as-is did not open it:\n%s", out)
	}
	put(clearDoc)
	if out, open = launchDoc(t, env, doc); !open || !strings.Contains(out, "READER") {
		t.Fatalf("a clear document was not read and opened:\n%s", out)
	}
	// The same text again is not read again, and neither is committed text.
	if out, open = launchDoc(t, env, doc); !open || strings.Contains(out, "READER") {
		t.Fatalf("shown text was checked again:\n%s", out)
	}
	put(wordyDoc)
	execruntest.Git(t, repo, "add", ".")
	execruntest.Git(t, repo, "commit", "-q", "-m", "doc")
	if out, open = launchDoc(t, env, doc); !open {
		t.Fatalf("committed text was held:\n%s", out)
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
	t.Run("an edit calls the reader back", func(t *testing.T) {
		g := gate("", clearDoc, func(string) (string, error) { return "", errors.New("not found") })
		if _, err := g.check(t.Context()); !errors.Is(err, errHeld) {
			t.Fatal(err)
		}
		g.Text = wordyDoc
		if _, err := g.check(t.Context()); !errors.Is(err, errHeld) || g.load().Reading {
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

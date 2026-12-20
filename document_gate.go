package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/names"
	"github.com/livetemplate/handcar/internal/plain"
)

// A document an agent opens for review (`handcar --agent <file>`) is checked
// before the link is printed, as a run's goal and plan are: handcar counts its
// words and sentences, and a reader who has not seen the work reads it. Only
// its new text counts: what git has, or what an earlier launch showed, opens as
// it is. `--as-is` opens someone else's document with no check.

// A new goal the agent proposes for a run (`exec goal`) goes through the same
// gate before the reviewer is asked about it.

// documentState is what one document's gate remembers between launches, in the
// review's own store.
type documentState struct {
	Tries int    `json:"tries,omitempty"`
	Shown string `json:"shown,omitempty"` // the text the last launch showed
	// Open is what was still open in Shown: the page says it again when the
	// same text is opened again.
	Open []string `json:"open,omitempty"`
	execrun.ReaderState
}

const (
	documentStateFile = "document-checks.json"
	goalStateFile     = "goal-change-checks.json"
)

// errHeld means a document is not shown yet; what to do was printed.
var errHeld = errors.New("not shown yet: do what is printed above, then run the same command again")

// documentGate checks one text an agent wants to show.
type documentGate struct {
	Kind   string // plain.Document or plain.Goal
	Name   string // the name the checks see
	Text   string
	Old    string // what the reviewer has already: its lines are not checked
	Store  string // where State and the reader's files are
	State  string // the state file's name
	Hint   string // what to do when the text is not the agent's own
	Reader execrun.Reader
	Out    io.Writer
}

// check returns what the page says is still open. errHeld means the document
// must not be shown yet. Once it is, the caller says so with shown.
func (g documentGate) check(ctx context.Context) (open []string, err error) {
	if err := os.MkdirAll(g.Store, 0o755); err != nil {
		return nil, err
	}
	text := g.Text
	st := g.load()
	if text != "" && text == st.Shown {
		return st.Open, nil
	}
	seen := st.Shown
	if len(st.Open) > 0 {
		seen = "" // shown with problems: its lines were never accepted
	}
	fresh := newLines(text, g.Old, seen)
	if len(fresh) == 0 {
		return nil, nil
	}

	changed := library.ChangedRules(library.LoadLearnings(library.Dir()), g.Kind)
	found := plain.Count(g.Kind, g.Name, text, fresh, changed)
	found = append(found, ownFindings(g.Name, text, fresh)...)
	if len(found) > 0 && st.Tries+1 < plain.MaxTries {
		return g.sendBack(st, found)
	}
	// On its last try it will be shown, so a reader reads it all the same.

	texts := []plain.Text{{Kind: g.Kind, Body: text}}
	lines := ""
	if n := strings.Count(strings.TrimRight(text, "\n"), "\n") + 1; len(fresh) < n {
		lines = lineRanges(fresh, n)
	}
	desk := execrun.ReaderDesk{Dir: g.Store, Reader: g.Reader, Out: g.Out, Agent: true}
	answer, why, ask, err := desk.Answer(ctx, &st.ReaderState, texts, judgeQuestions(g.Name), lines)
	switch {
	case err != nil:
		return nil, err
	case ask != "":
		if err := g.save(st); err != nil {
			return nil, err
		}
		fmt.Fprintf(g.Out, "HELD   %s is not shown yet\n%s\nThen run the same command again.\n", g.Name, indent(ask))
		return nil, errHeld
	case why != "":
		return append(found, "No new reader checked this before you: "+why+"."), nil
	case answer.Clear:
		return found, nil
	}
	for _, p := range answer.Big {
		found = append(found, "You could agree to the wrong thing here: "+execrun.OneLine(p.Text, 400))
	}
	return g.sendBack(st, found)
}

// sendBack holds the document with what was found, until its tries are used.
// Then it is shown with what is still open.
func (g documentGate) sendBack(st documentState, found []string) ([]string, error) {
	if st.Tries++; st.Tries >= plain.MaxTries {
		return found, nil
	}
	// A reader who is out was asked about a text that now changes.
	st.ReaderState = execrun.ReaderState{}
	fmt.Fprintf(g.Out, "HELD   %s is not shown yet (try %d of %d). Fix this, then run the same command again:\n", g.Name, st.Tries, plain.MaxTries)
	for _, f := range found {
		fmt.Fprintf(g.Out, "       - %s\n", f)
	}
	if g.Hint != "" {
		fmt.Fprintln(g.Out, "       "+g.Hint)
	}
	if err := g.save(st); err != nil {
		return nil, err
	}
	return nil, errHeld
}

// shown records that the reviewer sees the text now, with open.
func (g documentGate) shown(open []string) error {
	return g.save(documentState{Shown: g.Text, Open: open})
}

func (g documentGate) load() documentState {
	return library.ReadJSON[documentState](filepath.Join(g.Store, g.State)) // unreadable: checked as new
}

func (g documentGate) save(st documentState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return library.WriteFileAtomic(filepath.Join(g.Store, g.State), data, 0o600)
}

// gateFor is the gate of a document opened for review: the file at path, shown
// as rel, with its review's store. ok is false for a file that is not prose.
func gateFor(path, rel, store string, out io.Writer) (g documentGate, ok bool, err error) {
	if !checks.IsProse(rel) {
		return g, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return g, false, err
	}
	return documentGate{Kind: plain.Document, Name: rel, Text: string(data), Old: committedText(context.Background(), path),
		Store: store, State: documentStateFile, Hint: "If someone else wrote this document, add --as-is to open it as it is.",
		Reader: claudeReader(), Out: out}, true, nil
}

// committedText is path as the last commit has it; "" for a file git does not
// know.
func committedText(ctx context.Context, path string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", filepath.Dir(path), "show", "HEAD:./"+filepath.Base(path)).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// newLines are the 1-based lines of text that none of the olds has. A line that
// only moved is not new, and a blank one never is.
func newLines(text string, olds ...string) map[int]bool {
	have := map[string]bool{"": true}
	for _, old := range olds {
		for _, l := range strings.Split(old, "\n") {
			have[strings.TrimSpace(l)] = true
		}
	}
	fresh := map[int]bool{}
	for i, l := range strings.Split(text, "\n") {
		if !have[strings.TrimSpace(l)] {
			fresh[i+1] = true
		}
	}
	return fresh
}

// lineRanges writes lines as "3-5, 9", out of n.
func lineRanges(lines map[int]bool, n int) string {
	var out []string
	for i := 1; i <= n; i++ {
		if !lines[i] {
			continue
		}
		from := i
		for lines[i+1] {
			i++
		}
		if from == i {
			out = append(out, fmt.Sprint(from))
		} else {
			out = append(out, fmt.Sprintf("%d-%d", from, i))
		}
	}
	return strings.Join(out, ", ")
}

// ownFindings is what the reviewer's own checks find in the new lines of a
// document called name.
func ownFindings(name, text string, only map[int]bool) []string {
	var out []string
	own := newAgentChecks(newCheckRun("").lib).own
	for _, r := range own.RunAll(context.Background(), "", name, strings.Split(text, "\n"), false) {
		for _, f := range r.Findings {
			if only == nil || only[f.Line] {
				out = append(out, findingLine(name, r, f))
			}
		}
	}
	return out
}

// judgeQuestions are the rubrics of the reviewer's own judges that are about a
// text called name. A judge scoped to no file is left out: its rubric may be
// about another kind of text.
func judgeQuestions(name string) []string {
	var out []string
	for _, r := range newAgentChecks(newCheckRun("").lib).own.Rules {
		if r.IsJudge() && len(r.Files) > 0 && r.Applies(name) {
			out = append(out, r.Rubric)
		}
	}
	return out
}

// claudeReader starts the reader with the Claude Code that `handcar exec` runs.
func claudeReader() execrun.Reader { return execrun.ClaudeReader{Bin: names.Env("EXEC_CLAUDE")} }

func indent(s string) string {
	return "       " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n       ")
}

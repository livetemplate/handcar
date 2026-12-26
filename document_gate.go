package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/names"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/review"
)

// A document an agent opens for review (`handcar --agent <file>`) is checked as
// a run's goal and plan are: handcar counts its words and sentences, and a
// reader who has not seen the work reads it. Only its new text counts, not what
// git has or what an earlier launch showed. The document opens at once, and the
// page says what the checks found (look). With `--draft` the agent says that it
// wrote the document from scratch: then it opens after it passed (check).
// `--as-is` opens a document with no check.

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
	// openStateFile is for a document that opened before its checks: a reader
	// that ends late never writes over the tries of one that is held.
	openStateFile = "document-open-checks.json"
	goalStateFile = "goal-change-checks.json"
)

// How the problems that handcar did not count itself begin.
const (
	fromReader = "You could agree to the wrong thing here: "
	noReader   = "No new reader checked this before you: "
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
	Other  string // the state file of the document's other launches, "" for none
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
	st, other := g.load(g.State), g.load(g.Other)
	if len(other.Open) > 0 {
		other = documentState{} // it opened, but it never passed
	}
	fresh, open := g.toCheck(st, other)
	if len(fresh) == 0 {
		return open, nil
	}
	found := g.counted(g.Text, fresh)
	if len(found) > 0 && st.Tries+1 < plain.MaxTries {
		return g.sendBack(st, found)
	}
	// On its last try it will be shown, so a reader reads it all the same.

	answer, why, ask, err := g.read(ctx, &st, fresh, true)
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
		return append(found, noReader+why+"."), nil
	case answer.Clear:
		return found, nil
	}
	return g.sendBack(st, withReader(found, answer))
}

// look checks a document that opens at once. now is what the page can say from
// the start: what handcar counts, or what an earlier launch found in this same
// text. later, unless it is nil, asks a reader, which takes about a minute, and
// returns all that is open then. ok is false when no reader could read it: the
// next launch tries again.
func (g documentGate) look() (now []string, later func(ctx context.Context) (open []string, ok bool)) {
	st := g.load(g.State)
	fresh, open := g.toCheck(st, g.load(g.Other))
	if len(fresh) == 0 {
		return open, nil
	}
	now = g.counted(g.Text, fresh)
	return now, func(ctx context.Context) ([]string, bool) {
		answer, why, _, err := g.read(ctx, &st, fresh, false)
		if err != nil || why != "" {
			if ctx.Err() == nil {
				slog.Info("no reader read the document", "why", why, "err", err)
			}
			return nil, false
		}
		if !answer.Clear {
			return withReader(slices.Clone(now), answer), true
		}
		return now, true
	}
}

// toCheck returns the lines of the text to check. There are none in a text that
// one of the earlier launches showed: open is then what was still open in it.
func (g documentGate) toCheck(earlier ...documentState) (fresh map[int]bool, open []string) {
	olds := []string{g.Old}
	for _, st := range earlier {
		if g.Text != "" && g.Text == st.Shown {
			return nil, st.Open
		}
		if len(st.Open) == 0 { // shown with problems, its lines were never accepted
			olds = append(olds, st.Shown)
		}
	}
	return newLines(g.Text, olds...), nil
}

// counted is what handcar finds itself in the fresh lines of text.
func (g documentGate) counted(text string, fresh map[int]bool) []string {
	changed := library.ChangedRules(library.LoadLearnings(library.Dir()), g.Kind)
	return append(plain.Count(g.Kind, g.Name, text, fresh, changed), ownFindings(g.Name, text, fresh)...)
}

// read has a reader read the text. With agent, the calling agent is asked to
// start one when handcar cannot.
func (g documentGate) read(ctx context.Context, st *documentState, fresh map[int]bool, agent bool) (a plain.Answer, why, ask string, err error) {
	lines := ""
	if n := strings.Count(strings.TrimRight(g.Text, "\n"), "\n") + 1; len(fresh) < n {
		lines = lineRanges(fresh, n)
	}
	desk := execrun.ReaderDesk{Dir: g.Store, Reader: g.Reader, Out: g.Out, Agent: agent}
	return desk.Answer(ctx, &st.ReaderState, []plain.Text{{Kind: g.Kind, Body: g.Text}}, judgeQuestions(g.Name), lines)
}

// withReader is found and the big problems of a reader's answer.
func withReader(found []string, answer plain.Answer) []string {
	for _, p := range answer.Big {
		found = append(found, fromReader+execrun.OneLine(p.Text, 400))
	}
	return found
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

// results returns what the Checks of the review page say about the document, as
// its text is when they ask. handcar counts again each time. A reader's problem
// in open quotes the text it is about, and is gone once a line it quotes
// changes: the reviewer then reads another text than the reader did. What the
// reviewer's own checks found is left out, because the page runs them itself.
func (g documentGate) results(open []string) func(lines []string) []checks.Result {
	return func(lines []string) []checks.Result {
		text := strings.Join(lines, "\n")
		changed := library.ChangedRules(library.LoadLearnings(library.Dir()), g.Kind)
		out := plain.Results(lines, newLines(text, g.Old), changed)
		reader := checks.Result{ID: "new-reader", Name: "New reader", Type: "reader", Level: checks.LevelWarning, Source: checks.SourceGuide,
			Category: plain.GuideCategory, Description: "An agent that has not seen the work looks for what could make you agree to the wrong thing."}
		at := map[checks.Finding]bool{} // two problems at one place would count as one
		for _, p := range open {
			if why, ok := strings.CutPrefix(p, noReader); ok {
				reader.Status, reader.Err = checks.StatusError, noReader+why
			}
			if said, ok := strings.CutPrefix(p, fromReader); ok && quotesStand(p, g.Text, text) {
				f := quotedPlace(said, lines)
				for at[f] && f.ToCol > f.FromCol+1 {
					f.ToCol--
				}
				at[f] = true
				f.Message, f.Severity = said, checks.LevelWarning
				reader.Findings, reader.Status = append(reader.Findings, f), checks.StatusFail
			}
		}
		if reader.Status != "" {
			out = append(out, reader)
		}
		return out
	}
}

// quotedPlace is where the first quote of problem that is in lines stands. It
// compares words, so a quote can run over a line break and leave out the marks
// of Markdown. A problem with no such quote is about the whole text: it gets the
// first line that has words.
func quotedPlace(problem string, lines []string) checks.Finding {
	type word struct {
		text           string
		line, from, to int
	}
	var words []word
	for i, l := range lines {
		rs, from := []rune(l), -1
		for c := 0; c <= len(rs); c++ {
			switch in := c < len(rs) && (unicode.IsLetter(rs[c]) || unicode.IsDigit(rs[c])); {
			case in && from < 0:
				from = c
			case !in && from >= 0:
				words = append(words, word{strings.ToLower(string(rs[from:c])), i + 1, from, c})
				from = -1
			}
		}
	}
	for _, m := range quotedRE.FindAllStringSubmatch(problem, -1) {
		for _, part := range quoteCuts.Split(m[1]+m[2], -1) {
			want := strings.Fields(justWords(part))
			if len(want) == 0 {
				continue
			}
			for i := 0; i+len(want) <= len(words); i++ {
				n := 0
				for n < len(want) && words[i+n].text == want[n] {
					n++
				}
				if n == len(want) {
					first, last := words[i], words[i+n-1]
					return checks.Finding{Line: first.line, FromCol: first.from, EndLine: last.line, ToCol: last.to}
				}
			}
		}
	}
	if len(words) == 0 {
		return checks.Finding{Line: 1, EndLine: 1}
	}
	first := words[0].line
	return checks.Finding{Line: first, EndLine: first, ToCol: len([]rune(lines[first-1]))}
}

var (
	quotedRE  = regexp.MustCompile(`"([^"]+)"|“([^”]+)”`)
	quoteCuts = regexp.MustCompile(`\||…|\.\.\.`) // where a reader joins the cells of a row, or leaves words out
)

// quotesStand reports whether the line of each passage that problem quotes from
// the text a reader read is as it was. A fix often keeps the quoted words and
// changes the rest of their line. A quote that is not in what was read, word
// for word, says nothing.
func quotesStand(problem, read, now string) bool {
	was, is := wordLines(read), map[string]bool{}
	for _, l := range wordLines(now) {
		is[l] = true
	}
	for _, m := range quotedRE.FindAllStringSubmatch(problem, -1) {
		var parts []string
		for _, part := range quoteCuts.Split(m[1]+m[2], -1) {
			if p := justWords(part); strings.TrimSpace(p) != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) == 0 {
			continue
		}
		var held []string // the lines with all of the quote
		for _, l := range was {
			if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(l, p) }) {
				held = append(held, l)
			}
		}
		if len(held) > 0 {
			if !slices.ContainsFunc(held, func(l string) bool { return is[l] }) {
				return false
			}
			continue
		}
		// A quote over more than one line.
		all, left := justWords(read), justWords(now)
		if slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(all, p) && !strings.Contains(left, p) }) {
			return false
		}
	}
	return true
}

// wordLines is justWords of each line of text.
func wordLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = justWords(l)
	}
	return lines
}

// justWords is text's words in lower case, a space around each: a reader quotes
// without the marks of Markdown.
func justWords(text string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ") + " "
}

func (g documentGate) load(file string) documentState {
	if file == "" {
		return documentState{}
	}
	return library.ReadJSON[documentState](filepath.Join(g.Store, file)) // unreadable: checked as new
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
		Store: store, State: documentStateFile, Other: openStateFile, Hint: "If you did not write this document from scratch, leave out --draft: it then opens at once.",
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

// outlineReader is the same reader for the reviewer's outline, when it can start.
func documentReader() (review.DocumentReader, bool) {
	_, err := exec.LookPath(cmp.Or(names.Env("EXEC_CLAUDE"), "claude"))
	return claudeReader(), err == nil
}

func indent(s string) string {
	return "       " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n       ")
}

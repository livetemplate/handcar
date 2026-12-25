package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/review"
	"github.com/livetemplate/handcar/internal/skills"
)

// The agent's own text (its replies, suggestions, questions, quizzes and
// walkthroughs) is checked before the reviewer sees it. What handcar finds holds
// the command once (holdWording): the agent fixes the wording and runs it again,
// and that time it is posted whatever it says. A text with no finding is posted
// at the first try.
//
// Each kind is checked under its own name (library.AgentTexts: reply.md,
// suggestion.md, question.md, quiz.md, explain.md) so a check's `files:` picks it.
// The checks are the reviewer's own and the guide's word lists for such a text
// (plain.Wording). The built-in checks were tuned for documents and are noisy on
// a one-line reply, and a command check or Vale needs a file on disk.

// agentChecks are the rules `handcar check` runs, minus command checks:
// all of them for a suggestion's proposed text (file text), and without the
// built-ins for the agent's own words.
type agentChecks struct{ file, own *checks.Library }

func newAgentChecks(lib *checks.Library) agentChecks {
	file := slices.DeleteFunc(slices.Clone(lib.Rules), (*checks.Rule).Async)
	own := slices.DeleteFunc(slices.Clone(file), func(r *checks.Rule) bool { return r.Source == checks.SourceBuiltin })
	return agentChecks{file: &checks.Library{Rules: file}, own: &checks.Library{Rules: own}}
}

// agentPiece is one piece of agent text to check.
type agentPiece struct {
	Label string // where a finding is reported: "reply", "suggestion s1 (docs/a.md)"
	Name  string // the name checks see: the kind's file, or the suggested file's path
	Lines []string
	// FileText is a suggestion's proposed text: it lands in the file, so it is
	// checked as file text, built-ins included, and no judge is asked about it.
	FileText bool
	// Was is the text a suggestion replaces: what is found in it too is not the
	// agent's.
	Was []string
}

// read returns what the checks find in pieces of kind t, and what does not hold
// a text: a check that is broken, and the rubrics of the judges scoped to it.
func (a agentChecks) read(t library.AgentText, pieces []agentPiece, changed map[string]string) (found, notes []string) {
	asked := map[string]bool{}
	for _, p := range pieces {
		lib := a.own
		if p.FileText {
			lib = a.file
		}
		old := map[string]int{} // findings in the text that p replaces
		if len(p.Was) > 0 {
			for _, r := range lib.RunAll(context.Background(), "", p.Name, p.Was, false) {
				for _, f := range r.Findings {
					old[wasKey(r.ID, f)]++
				}
			}
		}
		for _, r := range lib.RunAll(context.Background(), "", p.Name, p.Lines, false) {
			if r.Status == checks.StatusError {
				notes = append(notes, errorLine(p.Label, r))
			}
			for _, f := range r.Findings {
				if k := wasKey(r.ID, f); old[k] > 0 {
					old[k]--
					continue
				}
				found = append(found, findingLine(p.Label, r, f))
			}
		}
		if !p.FileText || checks.IsProse(p.Name) {
			for _, f := range plain.Wording(t.Kind, p.Was, changed) {
				old[wasKey("", f)]++
			}
			for _, f := range plain.Wording(t.Kind, p.Lines, changed) {
				if k := wasKey("", f); old[k] > 0 {
					old[k]--
					continue
				}
				found = append(found, fmt.Sprintf("%s:%d:%d: %s", p.Label, f.Line, f.FromCol+1, f.Message))
			}
		}
		if p.FileText {
			continue
		}
		for _, r := range lib.Rules {
			// An unscoped judge is a whole-document rubric: noise on a reply.
			if r.IsJudge() && len(r.Files) > 0 && r.Applies(p.Name) && !asked[r.ID] {
				asked[r.ID] = true
				notes = append(notes, fmt.Sprintf("judge %q asks of your %s: %s", r.Name, t.Noun, strings.Join(strings.Fields(r.Rubric), " ")))
			}
		}
	}
	return found, notes
}

// wasKey is a finding without its place, to know it again in another text, where
// the match can have other capitals and spaces. A message quotes its match.
func wasKey(rule string, f checks.Finding) string {
	msg := f.Message
	if f.Match != "" {
		msg = strings.ReplaceAll(msg, f.Match, "")
	}
	return rule + "\x00" + msg + "\x00" + strings.ToLower(strings.Join(strings.Fields(f.Match), " "))
}

// readAgentText runs read with the reviewer's checks and learnings as they are
// now. A text with something to say about it also gets the skills to write with.
func readAgentText(t library.AgentText, pieces []agentPiece) (found, notes []string) {
	lib := library.Dir()
	found, notes = newAgentChecks(newCheckRun("").lib).read(t, pieces, library.ChangedRules(library.LoadLearnings(lib), t.Kind))
	if lib != "" && len(found)+len(notes) > 0 {
		if ww := skills.WriteWithFor(lib)[t.Kind]; len(ww) > 0 {
			notes = append(notes, fmt.Sprintf("write your %s with these skills: %s", t.Noun, strings.Join(ww, ", ")))
		}
	}
	return found, notes
}

// checkAgentText prints what the checks say about pieces of kind t to w.
func checkAgentText(w io.Writer, t library.AgentText, pieces []agentPiece) {
	found, notes := readAgentText(t, pieces)
	printNotes(w, append(found, notes...))
}

func printNotes(w io.Writer, notes []string) {
	for _, n := range notes {
		fmt.Fprintf(w, "handcar: %s\n", n)
	}
}

// wordingFile remembers, in the review's store, which texts were held once.
const wordingFile = "agent-wording.json"

// errWording means a text was not posted; what to do was printed.
var errWording = errors.New("not posted yet: do what is printed above, then run the same command again")

// holdWording checks pieces of kind t that the agent is about to post in the
// review whose store is dir. It returns errWording when the agent must look at
// the wording first, once. keys name what the text is for: when the agent runs
// the command again, with other words, one of them is still the same. Whatever
// goes wrong here, the text is posted. Call it last before the text is written:
// a try that something else refuses would use up the hold.
func holdWording(w io.Writer, dir string, t library.AgentText, keys []string, pieces []agentPiece) error {
	found, notes := readAgentText(t, pieces)
	path := filepath.Join(dir, wordingFile)
	hold := false
	if _, err := os.Stat(path); err == nil || len(found) > 0 {
		// held has each key with the try it was held in: the retry can leave some
		// of them out, and all of that try's keys go when it is posted.
		if err := library.EditJSON(dir, path, func(held *map[string]string) (bool, error) {
			tries := map[string]bool{}
			for _, k := range keys {
				if try, ok := (*held)[t.Kind+" "+k]; ok {
					tries[try] = true
				}
			}
			hold = len(found) > 0 && len(tries) == 0
			if hold {
				if *held == nil {
					*held = map[string]string{}
				}
				for _, k := range keys {
					(*held)[t.Kind+" "+k] = t.Kind + " " + keys[0]
				}
			}
			maps.DeleteFunc(*held, func(_, try string) bool { return tries[try] })
			return hold || len(tries) > 0, nil
		}); err != nil {
			slog.Debug("wording check", "err", err)
			hold = false
		}
	}
	if !hold {
		printNotes(w, append(found, notes...))
		return nil
	}
	fmt.Fprintf(w, "HELD   not posted yet: your %s. Look at this wording:\n", t.Noun)
	for _, f := range found {
		fmt.Fprintf(w, "       - %s\n", f)
	}
	fmt.Fprintln(w, "       Then read the text once more, and ask:")
	for _, q := range append(slices.Clone(plain.WordingQuestions), notes...) {
		fmt.Fprintf(w, "       - %s\n", q)
	}
	fmt.Fprintln(w, "       Change what is unclear and keep what is right. The next try is posted as it is.")
	return errWording
}

// replyPieces is a reply's text.
func replyPieces(text string) []agentPiece {
	return []agentPiece{{Label: "reply", Name: library.ReplyText.File, Lines: strings.Split(text, "\n")}}
}

// suggestionPieces is each suggestion's note (as suggestion.md) and its
// proposed text (under its file's path).
func suggestionPieces(sugs []review.Suggestion) []agentPiece {
	var out []agentPiece
	for _, s := range sugs {
		if s.Note != "" {
			out = append(out, agentPiece{Label: "suggestion " + s.ID + " note", Name: library.SuggestionText.File, Lines: strings.Split(s.Note, "\n")})
		}
		if s.ProposedText != "" {
			out = append(out, agentPiece{Label: "suggestion " + s.ID + " (" + s.File + ")", Name: s.File, Lines: strings.Split(s.ProposedText, "\n"), FileText: true, Was: strings.Split(s.OriginalText, "\n")})
		}
	}
	return out
}

// suggestionKeys name suggestions by their place, as an id the agent left out is
// made anew at each try, and by their id, as a retry can correct the place.
func suggestionKeys(sugs []review.Suggestion) []string {
	var out []string
	for _, s := range sugs {
		out = append(out, fmt.Sprintf("%s:%d-%d", s.File, s.FromLine, s.ToLine), "id "+s.ID)
	}
	return out
}

// questionPieces is each question's prompt and options, as question.md.
func questionPieces(set string, steps []review.QuestionStep) []agentPiece {
	var out []agentPiece
	for i, s := range steps {
		lines := strings.Split(s.Prompt, "\n")
		for _, o := range s.Options {
			lines = append(lines, o.Label)
			if o.Detail != "" {
				lines = append(lines, strings.Split(o.Detail, "\n")...)
			}
		}
		out = append(out, agentPiece{Label: fmt.Sprintf("question %d%s", i+1, set), Name: library.QuestionText.File, Lines: lines})
	}
	return out
}

// quizPieces is each question's prompt, options and explanation, as quiz.md.
func quizPieces(quizzes []review.Quiz) []agentPiece {
	var out []agentPiece
	for _, q := range quizzes {
		for _, qu := range q.Questions {
			var lines []string
			for _, t := range append(append([]string{qu.Prompt}, qu.Options...), qu.Why) {
				lines = append(lines, strings.Split(t, "\n")...)
			}
			out = append(out, agentPiece{Label: "quiz " + review.QuizThreadID(q.ID, qu.ID), Name: library.QuizText.File, Lines: lines})
		}
	}
	return out
}

// explainPieces is each step's title and body, and each summary, as explain.md.
func explainPieces(exps []review.Explanation) []agentPiece {
	var out []agentPiece
	for _, e := range exps {
		if e.Summary != "" {
			out = append(out, agentPiece{Label: "explanation " + e.ID + " summary", Name: library.ExplainText.File, Lines: strings.Split(e.Summary, "\n")})
		}
		for _, s := range e.Steps {
			lines := strings.Split(s.Title, "\n")
			if s.Body != "" {
				lines = append(lines, strings.Split(s.Body, "\n")...)
			}
			out = append(out, agentPiece{Label: "explanation " + e.ID + " step " + s.ID, Name: library.ExplainText.File, Lines: lines})
		}
	}
	return out
}

// draftFindings is what the reviewer's own checks find in a draft that
// `handcar exec` is about to show: its goal, plan or pull request text,
// checked as the kind of text name is. The built-ins and command checks are
// left out, as for the agent's other text; a broken rule finds nothing.
func draftFindings(name, text string) []string {
	return ownFindings(name, text, nil)
}

// Package plain is what a plan, goal or document is held to before the reviewer
// sees it: a guide the agent writes from, a count of its words and sentences,
// and the questions for a reader who has not seen the work. It holds no state
// and starts nothing; `handcar exec` and a document's launch both drive it.
package plain

import (
	"embed"
	"fmt"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/checks"
)

// The kinds of text the guide knows. They are the library's kinds of agent
// text (library.PlanText.Kind and so on), and Document for any other file.
const (
	Plan     = "plan"
	Goal     = "goal"
	PR       = "pr"
	Document = "document"
)

// Rule is one named rule of the guide. A learned rule can change it by its ID,
// which then takes it out of the guide and out of the checks. So an ID is never
// renamed or reused: that would turn a rule back on that a reviewer turned off.
type Rule struct {
	ID    string
	Text  string
	Kinds []string // the kinds it is for; none means all
	// Check is the count or word list behind the rule (a file in rules/, or
	// "word-limit"), "" when only a reader can tell.
	Check string
	// Page is a word list (a file in rules/) that runs only on the short texts an
	// agent posts on the page (Wording), "" for none. In a document it would find
	// too much.
	Page string
	// Covers are handcar's built-in checks on the same habit: they go off with
	// the rule, so a review page does not flag what the reviewer asked for.
	Covers []string
}

// MaxWords is the most words the reviewer's part of a plan has, without its
// diagrams. MaxSentence is the most words a sentence has.
const (
	MaxWords    = 500
	MaxSentence = 25

	// What the guide asks for instead: a writer that cannot count exactly goes
	// over the number it is given.
	aimWords    = 350
	aimSentence = 18
)

// Rules is the guide. The rules on wording follow the aims of Simplified
// Technical English (ASD-STE100), in handcar's own words: the standard is under
// copyright, so none of its text or its word list is here. The rules on
// structure come from what reviewers asked for.
var Rules = []Rule{
	{ID: "your-part-first", Kinds: []string{Plan}, Text: "Start with the part the reader decides on: what is wrong today, what will happen and what you decided. End that part with their choices, how they will know it works, and the risks. Put file names, test names, steps and all else for an agent after a heading \"" + AgentHeading + "\"."},
	{ID: "word-limit", Kinds: []string{Plan}, Check: "word-limit", Text: fmt.Sprintf("Aim for %d words above that heading, and never go over %d. Diagrams do not count.", aimWords, MaxWords)},
	{ID: "evidence-first", Kinds: []string{Plan, Document}, Text: "Say what is wrong with something the reader can check: a number, a quote, a thing that happens. Then say what you will do."},
	{ID: "short-decisions", Kinds: []string{Plan}, Text: "Number the decisions, one or two sentences each. Leave out the choices you did not make, unless the reader would ask about one."},
	{ID: "open-questions", Text: "Put each question to the reader where they cannot miss it, as a question. Do not hide one inside an explanation."},
	{ID: "picture", Kinds: []string{Plan, Document}, Text: "Draw a small diagram when three or more parts or steps depend on each other. Put it beside the text it explains, and do not repeat it in words."},
	{ID: "earn-its-place", Text: "Leave out what does not change what the reader does or decides. Say each thing once."},
	{ID: "parts-agree", Text: "Read the whole text again after each change. A name, a number or a decision must be the same everywhere."},
	{ID: "lead-with-the-point", Text: "Put the answer first in each section, then the reason."},

	{ID: "short-sentences", Check: "short-sentences", Covers: []string{"sentence-length"}, Text: fmt.Sprintf("Write one fact or one instruction per sentence. Aim for at most %d words in a sentence, and never go over %d.", aimSentence, MaxSentence)},
	{ID: "short-paragraphs", Text: "Keep a paragraph to one subject and at most six sentences."},
	{ID: "active", Page: "active", Text: "Say who or what acts: \"the client keeps the lock\", not \"the lock is kept\"."},
	{ID: "clear-this", Page: "clear-this", Text: "Name the thing when \"this\", \"that\" or \"it\" could stand for two things."},
	{ID: "simple-tenses", Text: "Use the simple present, past and future."},
	{ID: "firm-verbs", Text: "Use \"can\", \"will\" and \"must\". Do not use \"should\", \"would\", \"may\", \"might\" or \"could\"."},
	{ID: "condition-first", Text: "Put the condition before the command: \"If the build fails, read the log.\""},
	{ID: "one-word", Text: "Use one word for one thing, through the whole text. Do not change the word to vary the style."},
	{ID: "explain-terms", Text: "Use words that a person outside this work knows. Say what any other term means the first time you use it, in under ten words."},
	{ID: "no-noun-chains", Text: "Put at most three nouns in a row. Break a longer chain with \"of\", \"for\" or \"in\"."},
	{ID: "plain-words", Check: "plain-words", Page: "plain-words", Covers: []string{"filler-intensifiers", "weasel-words"}, Text: "State the fact, not how important it is. Leave out stock phrases and praise words, such as \"robust\", \"seamless\", \"leverage\" and \"in order to\"."},
	{ID: "two-sentences", Text: "Write two sentences, or name the relation (because, but, for example). Do not join them with a semicolon or a dash."},
	{ID: "quiet-format", Text: "Do not use bold for emphasis. Use a list for three or more parallel items or for steps in order."},
}

// Known reports whether id names a rule of the guide.
func Known(id string) bool {
	return slices.ContainsFunc(Rules, func(r Rule) bool { return r.ID == id })
}

// IDs lists the guide's rules, for a message that has to name them.
func IDs() []string {
	var out []string
	for _, r := range Rules {
		out = append(out, r.ID)
	}
	return out
}

// Covered are handcar's built-in checks that the changed rules stand behind.
func Covered(changed map[string]string) []string {
	var out []string
	for _, r := range Rules {
		if _, ok := changed[r.ID]; ok {
			out = append(out, r.Covers...)
		}
	}
	return out
}

func rulesFor(kind string, changed map[string]string) []Rule {
	var out []Rule
	for _, r := range Rules {
		if _, ok := changed[r.ID]; !ok && (len(r.Kinds) == 0 || slices.Contains(r.Kinds, kind)) {
			out = append(out, r)
		}
	}
	return out
}

//go:embed rules/*.yml examples/*.md
var files embed.FS

// Guide is what an agent reads before it writes a text of kind. changed holds,
// by the ID of the guide rule, what the reviewer wants instead: those words
// stand where the rule stood.
func Guide(kind string, changed map[string]string) string {
	var b strings.Builder
	b.WriteString("These rules are for the prose, never for code, commands, flags, file paths,\nnames or quoted errors:\n\n")
	for _, r := range rulesFor(kind, changed) {
		b.WriteString("- " + r.Text + "\n")
	}
	var said []string
	for _, r := range Rules {
		if t, ok := changed[r.ID]; ok && !slices.Contains(said, t) {
			said = append(said, t)
		}
	}
	if len(said) > 0 {
		b.WriteString("\nThe reviewer asked for these. They come before every rule above:\n\n")
		for _, t := range said {
			b.WriteString("- " + strings.Join(strings.Fields(t), " ") + "\n")
		}
	}
	if kind == Plan {
		for _, e := range []struct{ title, file string }{{"A good plan", "good-plan"}, {"The same plan, written badly", "bad-plan"}} {
			data, _ := files.ReadFile("examples/" + e.file + ".md")
			b.WriteString("\n" + e.title + ":\n\n~~~~markdown\n" + strings.TrimSpace(string(data)) + "\n~~~~\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// wordRules are the rules in rules/, by ID.
func wordRule(id string) *checks.Rule {
	data, err := files.ReadFile("rules/" + id + ".yml")
	if err != nil {
		return nil
	}
	return checks.ParseRule(id, checks.SourceBuiltin, "", data)
}

package plain

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/livetemplate/handcar/internal/checks"
)

// WordingQuestions are what an agent asks about a short text of its own when
// handcar sends it back: no word list can answer them.
var WordingQuestions = []string{
	"Does each sentence say who or what acts?",
	"Is there praise, padding, or a list of three that is there for its rhythm?",
	"Can \"this\", \"it\" or a whole sentence be read in two ways?",
}

// Wording is what the word lists find in a short text an agent posts on the
// page: a reply, a note, a question. kind is the library's kind of the text. It
// counts no words or sentences. A rule in changed does not run.
func Wording(kind string, lines []string, changed map[string]string) []checks.Finding {
	doc := checks.NewDoc("text.md", ownWords(lines))
	var out []checks.Finding
	for _, r := range rulesFor(kind, changed) {
		if r.Page == "" {
			continue
		}
		for _, f := range checks.RunInline(wordRule(r.Page), doc).Findings {
			if r.Page == "active" && !hidesActor(f.Match) || r.Page == "clear-this" && saysWhat(f.Match) {
				continue
			}
			f.Message += " (" + r.ID + ")"
			out = append(out, f)
		}
	}
	return out
}

// quoteRE is a line that quotes someone, or words in double quotes.
var quoteRE = regexp.MustCompile(`^\s*>.*|"[^"]*"|“[^”]*”`)

// ownWords is lines with what they quote blanked: those are the words of someone
// else. Each character keeps its column.
func ownWords(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = quoteRE.ReplaceAllStringFunc(l, func(q string) string { return strings.Repeat(" ", utf8.RuneCountInString(q)) })
	}
	return out
}

// states are words that end as a passive verb does and mostly say how something
// is, so there is no one to name.
var states = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`red indeed need speed used supposed based related limited finished tired
		interested needed required deprecated named called broken complicated expected allowed fixed closed hidden
		mixed advanced detailed shared nested sorted enabled disabled supported affected`) {
		states[w] = true
	}
}

// hidesActor reports whether match, found by rules/active.yml, is a passive that
// does not say who acts. "Unchanged" and its like say how something is.
func hidesActor(match string) bool {
	last := lastWord(match)
	return last != "by" && !states[last] && !strings.HasPrefix(last, "un")
}

// saysWhat reports whether match, found by rules/clear-this.yml, goes on to name
// the thing: "This is the file you named."
func saysWhat(match string) bool {
	return slices.Contains([]string{"the", "a", "an", "your", "my", "our"}, lastWord(match))
}

func lastWord(s string) string {
	words := strings.Fields(strings.ToLower(s))
	return words[len(words)-1]
}

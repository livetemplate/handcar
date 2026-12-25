package plain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/checks"
)

// AgentHeading starts the part of a plan that is for the agent alone. What is
// above it is the reviewer's part.
const AgentHeading = "## For the agent"

// ReviewersPart is the part of a plan that its reviewer decides on: all of it
// when it has no AgentHeading. A heading inside a code block is not one.
func ReviewersPart(text string) string {
	lines := strings.Split(text, "\n")
	for i, inCode := range codeLines(lines) {
		if !inCode && strings.EqualFold(strings.TrimSpace(lines[i]), AgentHeading) {
			return strings.TrimRight(strings.Join(lines[:i], "\n"), "\n") + "\n"
		}
	}
	return text
}

var fenceRE = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})\\s*(\\S*)")

// codeLines says, for each line, whether it is in a fenced block or opens or
// closes one.
func codeLines(lines []string) []bool {
	out := make([]bool, len(lines))
	fence := ""
	for i, l := range lines {
		m := fenceRE.FindStringSubmatch(l)
		switch {
		case fence == "" && m != nil:
			fence, out[i] = m[1], true
		case fence != "":
			out[i] = true
			if m != nil && m[2] == "" && strings.HasPrefix(m[1], fence) {
				fence = ""
			}
		}
	}
	return out
}

var wordRE = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}'’./_-]*`)

// Words counts the words a reader reads: diagrams are left out, other code
// blocks are not.
func Words(text string) int {
	n, diagram, fence := 0, false, ""
	for _, l := range strings.Split(text, "\n") {
		if m := fenceRE.FindStringSubmatch(l); m != nil {
			switch {
			case fence == "":
				fence, diagram = m[1], strings.EqualFold(m[2], "mermaid")
				continue
			case m[2] == "" && strings.HasPrefix(m[1], fence):
				fence, diagram = "", false
				continue
			}
		}
		if !diagram {
			n += len(wordRE.FindAllString(l, -1))
		}
	}
	return n
}

// Count is what the guide's counts and word lists find in text, one line each.
// name is the file as the findings call it. only holds the lines to look at (1
// is the first); nil looks at them all. Of a plan, only the reviewer's part is
// looked at. A rule in changed is not counted.
func Count(kind, name, text string, only map[int]bool, changed map[string]string) []string {
	if kind == Plan {
		text = ReviewersPart(text)
	}
	doc := checks.NewDoc("text.md", strings.Split(text, "\n"))
	var out []string
	for _, r := range rulesFor(kind, changed) {
		if r.Check == "" {
			continue
		}
		if r.Check == "word-limit" {
			if n := Words(text); n > MaxWords {
				out = append(out, fmt.Sprintf("%s: the part the reviewer decides on has %d words, and the limit is %d. Cut what they do not need to decide. Move what only an agent needs below a line %q. (%s)", name, n, MaxWords, AgentHeading, r.ID))
			}
			continue
		}
		for _, f := range run(r, doc, only).Findings {
			out = append(out, fmt.Sprintf("%s:%d: %s (%s)", name, f.Line, f.Message, r.ID))
		}
	}
	return out
}

// Results is what Count finds in a document, as check results for the review
// page: one per word list, also when it found nothing.
func Results(lines []string, only map[int]bool, changed map[string]string) []checks.Result {
	doc := checks.NewDoc("text.md", lines)
	var out []checks.Result
	for _, r := range rulesFor(Document, changed) {
		if r.Check != "" {
			out = append(out, run(r, doc, only))
		}
	}
	return out
}

// GuideCategory groups the guide's checks on the Checks page.
const GuideCategory = "Writing guide"

// run is one word list's result on the lines in only (nil: on all).
func run(r Rule, doc *checks.Doc, only map[int]bool) checks.Result {
	res := checks.RunInline(wordRule(r.Check), doc)
	res.ID, res.Category = r.ID, GuideCategory
	if only != nil {
		res.Findings = slices.DeleteFunc(res.Findings, func(f checks.Finding) bool { return !touches(only, f) })
	}
	if len(res.Findings) == 0 && res.Status == checks.StatusFail {
		res.Status = checks.StatusPass
	}
	return res
}

func touches(lines map[int]bool, f checks.Finding) bool {
	for l := f.Line; l <= max(f.EndLine, f.Line); l++ {
		if lines[l] {
			return true
		}
	}
	return false
}

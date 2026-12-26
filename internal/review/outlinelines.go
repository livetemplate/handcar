package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// OutlineFileName holds what the agent says each section of a document says, one
// submission of `handcar outline` on a line. It is AGENT-owned and append-only.
// Of two lines for one section the later wins.
const OutlineFileName = "outline.jsonl"

// OutlineLines is one submission: lines for sections of one document.
type OutlineLines struct {
	File     string        `json:"file"`
	At       string        `json:"at"`
	Known    []uint32      `json:"known,omitempty"` // the sections' Known, once
	Sections []OutlineLine `json:"sections"`
}

// OutlineLine is what the agent says that a section says.
type OutlineLine struct {
	Section *SectionRef `json:"section"`
	Text    uint32      `json:"text"` // a hash of its own text, without its parts
	Says    string      `json:"says"`
}

// SectionSays is one line of the agent's payload.
type SectionSays struct {
	Line int    `json:"line"` // its heading's
	Says string `json:"says"`
}

// maxSays bounds a line, in characters: it must be read at a glance.
const maxSays = 240

// OutlinePath is the lines' file in the store whose CSV is at csvPath.
func OutlinePath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), OutlineFileName)
}

// NewOutlineLines is a submission for a document with this text. A line that is
// no section's heading is refused, so that no line lands on a wrong section.
func NewOutlineLines(file, text string, says []SectionSays) (OutlineLines, error) {
	out := OutlineLines{File: file, At: time.Now().UTC().Format(time.RFC3339)}
	if len(says) == 0 {
		return out, errors.New("no sections in the payload")
	}
	diff := textDiff(text)
	all := sectionsOf(diff)
	hashes := ownHashes(splitLines(text), all)
	at := map[int]int{}
	for i, s := range all {
		at[s.from] = i
	}
	for _, l := range says {
		i, ok := at[l.Line]
		if !ok {
			return out, fmt.Errorf("line %d of %s is not a heading that has a section", l.Line, file)
		}
		line := strings.Join(strings.Fields(l.Says), " ")
		switch n := utf8.RuneCountInString(line); {
		case n == 0:
			return out, fmt.Errorf("line %d: \"says\" is empty", l.Line)
		case n > maxSays:
			return out, fmt.Errorf("line %d: \"says\" has %d characters, at most %d", l.Line, n, maxSays)
		}
		ref := *all[i]
		out.Known, ref.Known = ref.Known, nil
		out.Sections = append(out.Sections, OutlineLine{Section: &ref, Text: hashes[i], Says: line})
	}
	return out, nil
}

// ownHashes is a hash of each section's own text: up to the next heading.
func ownHashes(lines []string, all []*SectionRef) []uint32 {
	out := make([]uint32, len(all))
	for i, s := range all {
		end := len(lines)
		if i+1 < len(all) {
			end = all[i+1].from - 1
		}
		var own []string
		for _, l := range lines[min(s.from, end):end] {
			if l = normLine(l); l != "" {
				own = append(own, l)
			}
		}
		out[i] = hash32(strings.Join(own, "\n"))
	}
	return out
}

func loadOutlineLines(path, file string) []OutlineLines {
	var out []OutlineLines
	readJSONL(path, func(line []byte) {
		var o OutlineLines
		if json.Unmarshal(line, &o) != nil || o.File != file {
			return
		}
		for i := range o.Sections {
			if o.Sections[i].Section == nil {
				return
			}
			o.Sections[i].Section.Known = o.Known
		}
		out = append(out, o)
	})
	return out
}

// OutlineSaid is the agent's line as the page shows it.
type OutlineSaid struct {
	Says  string `json:"says"`
	Stale bool   `json:"stale"` // the section's own text is another one now
}

// applyOutline places the agent's lines on the open document, by the line of
// each heading, and reads the reviewer's outline of it.
func (c *HandcarController) applyOutline(state *HandcarState) {
	state.OutlineSeen = c.outlineSeen()
	state.OutlineSaid, state.OutlineEdit = nil, nil
	if !state.IsMarkdown() || c.CSVPath == "" {
		return
	}
	file := state.CurrentDiff.Path
	state.OutlineEdit = loadOutlineEdits(c.CSVPath)[file]
	subs := loadOutlineLines(OutlinePath(c.CSVPath), file)
	if len(subs) == 0 {
		return
	}
	all := sectionsOf(state.CurrentDiff)
	hashes := ownHashes(sideContent(state.CurrentDiff, "new"), all)
	state.OutlineSaid = map[int]OutlineSaid{}
	for _, o := range subs {
		was := make([]*SectionRef, len(o.Sections))
		for i, l := range o.Sections {
			was[i] = l.Section
		}
		to, _ := pairSections(was, all)
		for i, l := range o.Sections {
			if k := to[i]; k >= 0 {
				state.OutlineSaid[all[k].from] = OutlineSaid{Says: l.Says, Stale: hashes[k] != l.Text}
			}
		}
	}
}

func (c *HandcarController) outlineSeen() string {
	return statusFingerprint(OutlinePath(c.CSVPath)) + "|" + statusFingerprint(outlineEditsPath(c.CSVPath))
}

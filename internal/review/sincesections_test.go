package review

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func sinceSummary(before, after string) string {
	s := compareSections(before, after)
	if s == nil {
		return "no sections"
	}
	var out []string
	for _, line := range slices.Sorted(func(yield func(int) bool) {
		for l := range s.sections {
			if !yield(l) {
				return
			}
		}
	}) {
		sec := s.sections[line]
		out = append(out, strings.TrimSpace(fmt.Sprintf("L%d %s %s", line, sec.State, sec.Note)))
	}
	return fmt.Sprintf("%v; added %v, removed %d, gone %v", out, s.added, s.removed, s.gone)
}

func TestCompareSections(t *testing.T) {
	const doc = "# Plan\n\nIntro.\n\n## Design\n\nThe queue holds it.\n\n### Retries\n\nThree tries.\n\n## Costs\n\nOne server.\n\n## Risks\n\nIt can be full.\n"
	const design = "## Design\n\nThe queue holds it.\n\n### Retries\n\nThree tries.\n"
	const costs, risks = "## Costs\n\nOne server.\n", "## Risks\n\nIt can be full.\n"
	join := func(parts ...string) string {
		return strings.Join(append([]string{"# Plan\n\nIntro.\n"}, parts...), "\n")
	}
	if join(design, costs, risks) != doc {
		t.Fatal("the parts are not the document")
	}
	for _, tc := range []struct{ name, after, want string }{
		{"nothing", doc, "[]; added [], removed 0, gone []"},
		{"a small one moves up, the large ones stay", join(risks, design, costs), "[L5 moved Moved here, was after “Costs”]; added [], removed 0, gone []"},
		{"moved and changed", join(strings.Replace(risks, "full", "full or slow", 1), design, costs), "[L5 moved Moved here, was after “Costs”]; added [7], removed 1, gone []"},
		{"the first one moves", join(costs, risks, design), "[L13 moved Moved here, was first in “Plan”]; added [], removed 0, gone []"},
		{"text changes", strings.Replace(doc, "Three", "Five", 1), "[L9 changed]; added [11], removed 1, gone []"},
		{"two paragraphs of one section change places", strings.Replace(doc, "Intro.", "A.\n\nIntro.", 1), "[L1 changed]; added [3], removed 0, gone []"},
		{"a new one", join(design, "## Tests\n\nAll of them.\n", costs, risks), "[L13 new]; added [13 15], removed 0, gone []"},
		{"one removed, with what is under it", join(costs, risks), "[]; added [], removed 4, gone [Design]"},
		{"a new name", strings.Replace(doc, "## Costs", "## What it costs", 1), "[L13 changed Was called “Costs”]; added [13], removed 1, gone []"},
		{"under another heading", join("## Design\n\nThe queue holds it.\n", costs, risks, "### Retries\n\nThree tries.\n"), "[L17 moved Moved here from “Design”]; added [], removed 0, gone []"},
		{"only a blank line more", strings.Replace(doc, "\n\n## Costs", "\n\n\n## Costs", 1), "[]; added [], removed 0, gone []"},
		{"the heading above it is gone", "# Plan\n\nIntro.\n\n### Retries\n\nThree tries.\n\n" + costs + "\n" + risks, "[]; added [], removed 2, gone [Design]"},
		{"no headings left", "Text.\n", "no sections"},
	} {
		if got := sinceSummary(doc, tc.after); got != tc.want {
			t.Errorf("%s:\n got  %s\n want %s", tc.name, got, tc.want)
		}
	}
	// More than one thing at once, and names that repeat.
	for _, tc := range []struct{ name, before, after, want string }{
		{"a new title above equal names", "# Plan\n\n## Queue\n\n### Tests\n\nRun.\n\n## Worker\n\n### Tests\n\nRun.\n", "# Plan v2\n\n## Queue\n\n### Tests\n\nRun.\n\n## Worker\n\n### Tests\n\nRun.\n",
			"[L1 changed Was called “Plan”]; added [1], removed 1, gone []"},
		{"a heading put above all", "## A\n\na\n\n## B\n\nb\n", "# Plan\n\nIntro.\n\n## A\n\na\n\n## B\n\nb\n", "[L1 new]; added [1 3], removed 0, gone []"},
		{"a heading put above two of three", "# P\n\n## A\n\na\n\n## B\n\nb\n\n## C\n\nc\n", "# P\n\n## Part 1\n\n### A\n\na\n\n### B\n\nb\n\n## C\n\nc\n", "[L3 new L5 changed L9 changed]; added [3 5 9], removed 2, gone []"},
		{"its parent is removed and it goes elsewhere", "## A\n\n### Retries\n\nr\n\n## B\n\nb\n\n## C\n\nc\n", "## B\n\nb\n\n## C\n\nc\n\n### Retries\n\nr\n", "[L9 moved Moved here from “A”]; added [], removed 1, gone [A]"},
		{"moved with a new name", "## A\n\na\n\n## B\n\nb\n\n## D\n\nd one\n\nd two\n", "## Rollout\n\nd one\n\nd two\n\n## A\n\na\n\n## B\n\nb\n", "[L1 moved Moved here, was after “B” · Was called “D”]; added [1], removed 1, gone []"},
		{"two move together", "## A\n\na\n\n## B\n\nb\n\n## C\n\nc\n\n## D\n\nd\n\n## E\n\ne\n", "## D\n\nd\n\n## E\n\ne\n\n## A\n\na\n\n## B\n\nb\n\n## C\n\nc\n", "[L1 moved Moved here, was after “C” L5 moved Moved here, was after “C”]; added [], removed 0, gone []"},
		{"moved, and a paragraph of it is gone", "## A\n\na\n\n## B\n\none\n\ntwo\n\nthree\n\n## C\n\nc\n\n## D\n\nd\n", "## A\n\na\n\n## C\n\nc\n\n## D\n\nd\n\n## B\n\none\n\nthree\n", "[L13 moved Moved here, was after “A” · Lines were removed]; added [], removed 1, gone []"},
		{"into another one", "## A\n\na\n\n## B\n\nb\n", "## A\n\na\n\n### B\n\nb\n", "[L5 moved Moved into “A”]; added [5], removed 1, gone []"},
	} {
		if got := sinceSummary(tc.before, tc.after); got != tc.want {
			t.Errorf("%s:\n got  %s\n want %s", tc.name, got, tc.want)
		}
	}
	twins := "# P\n\n## A\n\n### Tests\n\nUnit.\n\n## B\n\n### Tests\n\nLoad.\n"
	if got, want := sinceSummary(twins, "# P\n\n## B\n\n### Tests\n\nLoad.\n\n## A\n\n### Tests\n\nUnit.\n"), "[L9 moved Moved here, was first in “P”]; added [], removed 0, gone []"; got != want {
		t.Errorf("equal names under two headings:\n got  %s\n want %s", got, want)
	}
}

// The page: the notice, the marks of the Preview and the words in the list.
func TestSinceSections_OnThePage(t *testing.T) {
	c, _ := diagramReview(t)
	vs, err := NewVersionStore(filepath.Join(c.RepoPath, ".handcar", "versions"))
	if err != nil {
		t.Fatal(err)
	}
	c.Versions = vs
	st := sectionEdit(t, c, HandcarState{}, sectionDoc)
	if st.SinceLookNotice() != nil || st.SinceNotes() != nil {
		t.Fatal("a first look has news")
	}
	st = sectionEdit(t, c, st, "# Plan\n\nIntro.\n\n## Risks\n\nOne.\n\nTwo and a half.\n\n## Design\n\nText.\n\n### Queue\n\nMore.\n")
	n := st.SinceLookNotice()
	if n == nil || !strings.HasPrefix(n.Label, "1 line changed, “Risks” moved since you last looked at ") {
		t.Fatalf("the notice says %+v", n)
	}
	if notes := st.SinceNotes(); len(notes) != 1 || notes["MB-5-5"] != "Moved here, was after “Design”" {
		t.Errorf("notes %v", notes)
	}
	if b := st.SinceBlocks(); len(b) != 1 || !b["MB-9-9"] {
		t.Errorf("marked blocks %v", b)
	}
	var list []string
	for _, e := range st.ContentsList() {
		list = append(list, e.Text+" "+e.Since)
	}
	if want := []string{"Plan ", "Risks moved", "Design ", "Queue "}; !slices.Equal(list, want) {
		t.Errorf("the list says %q", list)
	}
	if st, err = c.DismissSinceLook(st, nil); err != nil || st.SinceNotes() != nil || st.SinceBlocks() != nil || st.ContentsList()[1].Since != "" {
		t.Errorf("after Dismiss (%v): %v %v %+v", err, st.SinceNotes(), st.SinceBlocks(), st.ContentsList())
	}
}

// Every line of the new text is in one section, whatever the documents are.
func FuzzCompareSections(f *testing.F) {
	f.Add("# A\n\n## B\n\nx\n", "# A\n\n#\n\n## C\n\nx")
	f.Add("# 0\n# 0", "# 0\n# 0")
	f.Add(sectionDoc, strings.ReplaceAll(sectionDoc, "## ", "# "))
	f.Add("A\n===\n# B\r\n", "# B\n\nA\n---\n")
	f.Fuzz(func(t *testing.T, before, after string) {
		s := compareSections(before, after)
		if s == nil {
			return
		}
		lines := splitLines(after)
		for i, n := range s.added {
			if n < 1 || n > len(lines) || (i > 0 && n <= s.added[i-1]) {
				t.Errorf("%q → %q: added %v of %d lines", before, after, s.added, len(lines))
				break
			}
		}
		if before == after && (len(s.added)+s.removed+len(s.sections)+len(s.moved)+len(s.gone)) != 0 {
			t.Errorf("%q against itself: %+v", before, s)
		}
	})
}

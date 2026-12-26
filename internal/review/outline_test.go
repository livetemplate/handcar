package review

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/gitdiff"
)

const outlineDoc = `---
title: Not in the outline
---

Words before the first heading.

# Plan

We move email, e.g. receipts, to a **queue**. It is faster.

## Design

### Parts

| Part | Job |
|---|---|
| Queue | Holds work |

### Flow

~~~mermaid
graph TD
  A --> B
~~~

A box is a program.

## Costs

One "small" server. Two workers.

- one
- two

## Empty
`

func outlineReview(t *testing.T, doc string) (*HandcarController, HandcarState) {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".handcar"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "plan.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HANDCAR_UI_PREFS_PATH", filepath.Join(repo, "ui.json"))
	c := &HandcarController{RepoPath: repo, NoGit: true, SingleFile: "plan.md", CSVPath: filepath.Join(repo, ".handcar", CommentsFileName)}
	c.CSVWriter = csv.NewWriter(c.CSVPath)
	st, err := c.Mount(HandcarState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, st
}

func outlineText(st HandcarState) string {
	var out []string
	rows, folds := st.OutlineRows(), st.OutlineFolds()
	for _, b := range st.RenderedMarkdown() {
		key := markdownBlockKey(b.StartLine, b.EndLine)
		if r, ok := rows[key]; ok {
			out = append(out, fmt.Sprintf("%s | %s%s | %s", blockText(b), r.Lead, strings.ToUpper(r.Without), r.Size))
		} else if !folds[key] {
			out = append(out, "open: "+blockText(b))
		}
	}
	return strings.Join(out, "\n")
}

func TestOutline_Rows(t *testing.T) {
	c, st := outlineReview(t, outlineDoc)
	if st.ShowOutline() || !st.CanOutline() || st.OutlineRows() != nil || st.OutlineFolds() != nil {
		t.Fatal("a document opens as the Preview")
	}
	st, err := c.SetMarkdownView(st, regionCtx("setMarkdownView", map[string]any{"view": "outline"}))
	if err != nil {
		t.Fatal(err)
	}
	want := `Plan | We move email, e.g. receipts, to a queue. | 28 words · 84%
Design | NO TEXT BEFORE ITS FIRST PART | 10 words · 30%
Parts | STARTS WITH A TABLE | 5 words · 15%
Flow | STARTS WITH A DIAGRAM | 5 words · 15%
Costs | One "small" server. | 7 words · 21%
Empty | NO TEXT | 0 words`
	if got := outlineText(st); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// A tap on a heading comments on its section, a comment inside counts, and
// going to that comment opens the Preview.
func TestOutline_Comments(t *testing.T) {
	c, st := outlineReview(t, outlineDoc)
	costs := slices.IndexFunc(st.ContentsList(), func(e ContentsEntry) bool { return e.Text == "Costs" })
	line := st.ContentsList()[costs].Section
	pick := func(st HandcarState, from int) HandcarState {
		t.Helper()
		st, err := c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": from, "to": from}))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st = save(t, c, pick(st, line+2), "how small?")
	st, _ = c.ToggleOutline(st, nil)
	if got := st.OutlineRows()[markdownBlockKey(line, line)].Size; !st.ShowOutline() || got != "7 words · 21% · 1 comment" {
		t.Errorf("outline %v, %q", st.ShowOutline(), got)
	}

	st = pick(st, line)
	if st.CommentMode != commentModeSection || st.SelectionText != "Costs" || st.ScrollToReadKey != "" || !st.ShowOutline() {
		t.Errorf("a tap on a heading: mode %q on %q, scroll %q", st.CommentMode, st.SelectionText, st.ScrollToReadKey)
	}
	st = save(t, c, st, "move this up")
	if cm := st.Comments[1]; !cm.IsSection() || cm.FromLine != line {
		t.Errorf("saved %+v", cm)
	}

	jumped, err := c.JumpToComment(st, regionCtx("jumpToComment", map[string]any{"id": st.Comments[0].ID}))
	if err != nil || jumped.ShowOutline() || !jumped.ShowRenderedMarkdown() {
		t.Errorf("a jump to folded text leaves the outline %v (%v)", jumped.ShowOutline(), err)
	}
	read, err := c.ReadSection(st, regionCtx("readSection", map[string]any{"section": line}))
	if err != nil || read.ShowOutline() || read.ScrollToReadKey != markdownBlockKey(line, line) {
		t.Errorf("reading it: outline %v, scroll %q (%v)", read.ShowOutline(), read.ScrollToReadKey, err)
	}
	if _, err := c.ReadSection(st, regionCtx("readSection", map[string]any{"section": 2})); err == nil {
		t.Error("a line with no section was taken")
	}
}

// The end of the outline on screen does not mean that the document was read, and
// a box that was open on a paragraph stays on the page.
func TestOutline_KeepsReadingAndTyping(t *testing.T) {
	c, st := outlineReview(t, outlineDoc)
	report := func(st HandcarState, top, bottom string) HandcarState {
		st, err := c.ReportViewport(st, regionCtx("reportViewport", map[string]any{"topKey": top, "bottomKey": bottom}))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st = report(st, "MB-5-5", "MB-9-9")
	st, _ = c.SelectBlock(st, regionCtx("selectBlock", map[string]any{"from": 9, "to": 9}))
	st.DraftBody = "typed"
	st, _ = c.ToggleOutline(st, nil)
	if !strings.Contains(outlineText(st), "open: We move email") || st.DraftBody != "typed" {
		t.Errorf("the box is folded away:\n%s", outlineText(st))
	}
	st = report(st, "MB-7-7", "MB-40-40")
	if st.ReadThrough["plan.md"] != 9 || st.LastReadTopKey["plan.md"] != "MB-5-5" {
		t.Errorf("read through %v, top %v", st.ReadThrough, st.LastReadTopKey)
	}
	st, _ = c.ToggleOutline(st, nil)
	if st.ShowOutline() || st.ScrollToReadKey != "MB-5-5" {
		t.Errorf("back in the Preview at %q", st.ScrollToReadKey)
	}
	// Raw and back is the Preview.
	st, _ = c.ToggleOutline(st, nil)
	st, _ = c.ToggleRawView(st, nil)
	if !st.RawMarkdown || st.ShowOutline() {
		t.Error("v does not show the source")
	}
	if st, _ = c.ToggleRawView(st, nil); st.RawMarkdown || st.ShowOutline() {
		t.Error("v does not go back to the Preview")
	}
}

func TestOutline_NeedsHeadings(t *testing.T) {
	c, st := outlineReview(t, "# One\n\nText.\n")
	if st, _ = c.ToggleOutline(st, nil); st.CanOutline() || st.Outline || st.ShowOutline() {
		t.Error("one heading has no outline")
	}
}

func TestFirstSentence(t *testing.T) {
	for text, want := range map[string]string{
		"One. Two.":                       "One.",
		"No end":                          "No end",
		"Use v1.2 of it. Then stop.":      "Use v1.2 of it.",
		"See e.g. The Times. Next.":       "See e.g. The Times.",
		"Is it? Yes.":                     "Is it?",
		"He said \"stop.\" Then left.":    "He said \"stop.\"",
		"It costs approx. 5 euros. More.": "It costs approx. 5 euros.",
		"The file main.go. is odd. Yes.":  "The file main.go. is odd.",
		"":                                "",
		"队列保存工作。它很快。":                     "队列保存工作。它很快。",
		strings.Repeat("ä", 400):          strings.Repeat("ä", maxLead-1) + "…",
	} {
		if got := firstSentence(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func FuzzOutline(f *testing.F) {
	f.Add(outlineDoc)
	f.Add("<h1>A</h1><h2>B</h2>\n\n> # C\n\n- # D\n\n# E\n#\n")
	f.Fuzz(func(t *testing.T, doc string) {
		src := []byte(doc)
		diff := gitdiff.DiffContentsNoHighlight("plan.md", src, src)
		diff.MarkdownBlocks, diff.Headings = gitdiff.RenderMarkdownBlocks(src, ""), gitdiff.ExtractHeadings(src)
		st := HandcarState{CurrentDiff: diff, SelectedFile: "plan.md", Outline: true}
		if !st.ShowOutline() {
			return
		}
		rows, folds := st.OutlineRows(), st.OutlineFolds()
		for _, b := range diff.MarkdownBlocks {
			key := markdownBlockKey(b.StartLine, b.EndLine)
			if _, head := rows[key]; head == folds[key] {
				t.Errorf("%q: block %s is a heading %v and folded %v", doc, key, head, folds[key])
			}
		}
	})
}

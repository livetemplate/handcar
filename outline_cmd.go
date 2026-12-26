package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// runOutline implements `handcar outline`: the agent writes one line for each
// section of a document, what the section says, for the Outline view.
func runOutline(args []string) error {
	fs := flag.NewFlagSet("outline", flag.ContinueOnError)
	out := fs.String("out", "", "this review's store: the STORE path printed at launch (the reviewed file, or a directory whose .handcar/ holds the review, also work); defaults to the current directory")
	file := fs.String("file", "", "read the JSON payload from this file, or \"-\" for stdin (the default when omitted)")
	answers := fs.String("answers", "", "the file is the answer of a reader about this document: whether each section says the reviewer's line (an \"outline-check\" request)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(),
			"Usage: handcar outline [--out <dir>] [--file <outline.json>]\n"+
				"       handcar outline [--out <dir>] --file <answer> --answers <document>\n\n"+
				"  Say in one line what each section of a Markdown document says. The Outline\n"+
				"  view shows the lines, and the reviewer edits them to say what the document\n"+
				"  must say. Reads JSON from --file or stdin: one object, an array, or JSONL.\n\n"+
				"    {\n"+
				"      \"file\": \"docs/plan.md\",             // relative to REPO\n"+
				"      \"sections\": [\n"+
				"        {\"line\": 1, \"says\": \"We move email to a queue.\"},  // line: its heading's\n"+
				"        {\"line\": 9, \"says\": \"What can go wrong.\"}\n"+
				"      ]\n"+
				"    }\n\n"+
				"  Send only the sections that are new or changed: the other lines stay.\n\n"+
				"  With --answers, the file is what a new reader said of the reviewer's lines, word\n"+
				"  for word. The \"outline-check\" request says how to start the reader.\n")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	raw, err := readPayload(*file)
	if err != nil {
		return err
	}
	if *answers != "" {
		return saveOutlineAnswer(*out, *answers, string(raw))
	}
	docs, err := decodePayload[review.OutlinePayload](raw)
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		fs.Usage()
		return errors.New("no outline in the payload")
	}
	dir, err := storeDir(*out)
	if err != nil {
		return err
	}
	rec, ok := readServerRecord(filepath.Join(dir, serverPIDFileName))
	if !ok || !processAlive(rec.PID) {
		return fmt.Errorf("no review is open for %s", dir)
	}
	csvPath := filepath.Join(dir, review.CommentsFileName)
	var lines []any
	var pieces []agentPiece
	var files []string
	n := 0
	for _, d := range docs {
		name := filepath.ToSlash(filepath.Clean(d.File))
		if d.File == "" || !gitdiff.IsMarkdownPath(name) {
			return fmt.Errorf("%q is not a Markdown document", d.File)
		}
		if scope := review.ImportScope(csvPath, name); scope != "" && scope != name {
			return fmt.Errorf("%s is not in this review, which is of %s", name, scope)
		}
		full, err := gitdiff.ResolveWithin(rec.Repo, name)
		if err != nil {
			return err
		}
		text, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		o, err := review.NewOutlineLines(name, string(text), d.Sections)
		if err != nil {
			return err
		}
		lines, files = append(lines, o), append(files, name)
		n += len(o.Sections)
		says := make([]string, len(o.Sections))
		for i, s := range o.Sections {
			says[i] = s.Says
		}
		pieces = append(pieces, agentPiece{Label: "outline of " + name, Name: library.ExplainText.File, Lines: says})
	}
	kind := library.ExplainText
	kind.Noun = "outline"
	if err := holdWording(os.Stderr, dir, kind, []string{"outline"}, pieces); err != nil {
		return err
	}
	if err := review.AppendJSONL(review.OutlinePath(csvPath), lines...); err != nil {
		return fmt.Errorf("save the outline: %w", err)
	}
	fmt.Printf("saved %d line%s for %s\n", n, map[bool]string{true: "", false: "s"}[n == 1], strings.Join(files, ", "))
	return nil
}

// saveOutlineAnswer keeps what a reader that the agent started said of the
// reviewer's lines.
func saveOutlineAnswer(out, doc, answer string) error {
	dir, err := storeDir(out)
	if err != nil {
		return err
	}
	name := filepath.ToSlash(filepath.Clean(doc))
	n, err := review.AnswerOutline(filepath.Join(dir, review.CommentsFileName), name, answer)
	if err != nil {
		return fmt.Errorf("the answer cannot be used: %w", err)
	}
	fmt.Printf("saved what the reader said of %d line%s in %s\n", n, map[bool]string{true: "", false: "s"}[n == 1], name)
	return nil
}

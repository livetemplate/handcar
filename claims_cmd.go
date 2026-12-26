package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/review"
)

// runClaims implements `handcar claims`: the answer of a reader that the agent
// started, about the claims of a document (#431).
func runClaims(args []string) error {
	fs := flag.NewFlagSet("claims", flag.ContinueOnError)
	out := fs.String("out", "", "this review's store: the STORE path printed at launch (the reviewed file, or a directory whose .handcar/ holds the review, also work); defaults to the current directory")
	file := fs.String("file", "", "read the answer from this file, or \"-\" for stdin (the default when omitted)")
	doc := fs.String("answers", "", "the document that the answer is about, relative to REPO")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(),
			"Usage: handcar claims [--out <dir>] --file <answer> --answers <document>\n\n"+
				"  Send what a new reader said of a document's claims, word for word. handcar\n"+
				"  asks for this with a \"claims\" request when it can start no reader itself. The\n"+
				"  request says how to start the reader and what to give it.\n")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if *doc == "" {
		fs.Usage()
		return errors.New("name the document with --answers")
	}
	raw, err := readPayload(*file)
	if err != nil {
		return err
	}
	dir, err := storeDir(*out)
	if err != nil {
		return err
	}
	rec, ok := readServerRecord(filepath.Join(dir, serverPIDFileName))
	if !ok || !processAlive(rec.PID) {
		return fmt.Errorf("no review is open for %s", dir)
	}
	name := filepath.ToSlash(filepath.Clean(*doc))
	full, err := gitdiff.ResolveWithin(rec.Repo, name)
	if err != nil {
		return err
	}
	text, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	n, err := review.AnswerClaims(filepath.Join(dir, review.CommentsFileName), name, string(text), string(raw))
	if err != nil {
		return fmt.Errorf("the answer cannot be used: %w", err)
	}
	fmt.Printf("saved %d claim%s of %s\n", n, map[bool]string{true: "", false: "s"}[n == 1], name)
	return nil
}

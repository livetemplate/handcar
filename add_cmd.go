package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/names"
	"github.com/livetemplate/handcar/internal/review"
)

// maxAddTitle keeps a title readable on a button.
const maxAddTitle = 40

// runAdd implements `handcar add [--out <dir>] --title "…" <file>`: the agent
// adds a file to the review that is open, such as a diagram of the system beside
// its design document. A button with the title opens it, and the comments on it
// reach the agent in the same queue. The same file again gives it a new title.
func runAdd(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	out := fs.String("out", "", "this review's store: the STORE path printed at launch (the reviewed file, or a directory whose .handcar/ holds the review, also work); defaults to the current directory")
	title := fs.String("title", "", "what the button on the page says, in a few words (required)")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(),
			"Usage: handcar add [--out <dir>] --title \"System today\" <file>\n\n"+
				"  Add a file to the review that is open. A button with the title opens it, and\n"+
				"  comments on it arrive with the rest. The file must be in the folder of the\n"+
				"  review (the REPO line) or below it. Run it again to change the title.\n\n")
		fs.PrintDefaults()
	}
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("give one file to add")
	}
	name := strings.Join(strings.Fields(*title), " ")
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		return errors.New("--title is required: it is what the button on the page says")
	case n > maxAddTitle:
		return fmt.Errorf("the title has %d characters; a button holds %d", n, maxAddTitle)
	}
	dir, err := storeDir(*out)
	if err != nil {
		return err
	}
	rec, ok := readServerRecord(filepath.Join(dir, serverPIDFileName))
	if !ok || !processAlive(rec.PID) {
		return fmt.Errorf("no review is open for %s", dir)
	}
	file, err := fileToAdd(rec.Repo, fs.Arg(0))
	if err != nil {
		return err
	}
	csvPath := filepath.Join(dir, review.CommentsFileName)
	if file == review.SessionScope(csvPath) {
		return fmt.Errorf("%s is what this review is of", file)
	}
	if err := review.AppendJSONL(review.AddedPath(csvPath), review.AddedFile{File: file, Title: name, At: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		return err
	}
	fmt.Printf("added %s to the review as %q\n", file, name)
	return nil
}

// fileToAdd is arg as the review names it: relative to root. arg is a path from
// the current folder, or from root when nothing is there.
func fileToAdd(root, arg string) (string, error) {
	full, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(full); err != nil && !filepath.IsAbs(arg) {
		full = filepath.Join(root, arg)
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", arg)
	}
	// Both without links, so that a review opened through one still holds it.
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if full, err = filepath.EvalSymlinks(full); err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, full)
	if err == nil {
		_, err = gitdiff.ResolveWithin(root, rel)
	}
	if err != nil {
		return "", fmt.Errorf("%s is outside this review: put it in %s or a folder below it", arg, root)
	}
	rel = filepath.ToSlash(rel)
	for _, part := range strings.Split(rel, "/") {
		if part == ".git" || names.IsStoreDir(part) {
			return "", fmt.Errorf("%s is one of the tools' own files", arg)
		}
	}
	return rel, nil
}

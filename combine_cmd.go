package main

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/livetemplate/handcar/internal/combine"
	"github.com/livetemplate/handcar/internal/review"
)

// combinedDir is the folder in the store that holds the combined copies until
// they are written.
const combinedDir = "combined"

// runCombine implements `handcar combine [--out <dir>] [--in <dir>] [--write <id>]
// <part.json>...` (#416): an agent that shares the comments out to subagents puts
// their edits together with it.
//
// Without --write no reviewed file changes. The parts either do not fit, and each
// problem names the part to send back, or the combined files are written to a
// folder in the store, for the agent to read as a whole. --write takes the id
// that was printed for that result. The id covers the edits, what the comments ask
// for and the files on disk, so a result that differs from the one the agent read is refused.
// The same call marks the comments done, so none reads "done" before the check.
func runCombine(args []string) error {
	fs := flag.NewFlagSet("combine", flag.ContinueOnError)
	out := fs.String("out", "", "this review's store: the STORE path printed at launch; defaults to the current directory")
	in := fs.String("in", "", "the folder that the edits' files are under, when it is not the review's REPO (a review of a read-only copy)")
	write := fs.String("write", "", "write the result with this id, as printed by the call without --write, and mark its comments done")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(),
			"Usage: handcar combine [--out <dir>] [--in <dir>] [--write <id>] <part.json>...\n\n"+
				"  Put the edits of several subagents together. Each file is one part:\n\n"+
				"    {\n"+
				"      \"part\":     \"intro\",          // optional; the file's name otherwise\n"+
				"      \"comments\": [\"c1\", \"c2\"],     // the comments it answers\n"+
				"      \"edits\": [{\n"+
				"        \"file\":      \"docs/readme.md\",\n"+
				"        \"from_line\": 12,\n"+
				"        \"original\":  \"the exact current lines\",\n"+
				"        \"proposed\":  \"the new lines\"\n"+
				"      }]\n"+
				"    }\n\n"+
				"  Without --write it changes no reviewed file. It names each part that does\n"+
				"  not fit (exit 1), or prints where the combined files are and an id. Read\n"+
				"  those files as a whole. Then --write <id>, with the same parts, writes the\n"+
				"  files and marks the comments done. It refuses when an edit, a comment or a\n"+
				"  file on disk changed after that.\n")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return fmt.Errorf("no parts given")
	}
	parts, err := readParts(fs.Args())
	if err != nil {
		return err
	}
	dir, err := storeDir(*out)
	if err != nil {
		return err
	}
	open, err := openComments(filepath.Join(dir, review.CommentsFileName))
	if err != nil {
		return err
	}
	res, problems, err := combine.Combine(cmp.Or(*in, storeRepo(dir)), open, parts)
	if err != nil {
		return err
	}
	copies := filepath.Join(dir, combinedDir)
	if len(problems) > 0 {
		os.RemoveAll(copies) // an earlier result, which must not be read for this one
		for _, p := range problems {
			fmt.Printf("SEND BACK  %s: %s\n", p.Part, p.Text)
		}
		return fmt.Errorf("the parts do not fit together; no file changed")
	}

	if *write == "" {
		return writeCopies(copies, res)
	}
	if *write != res.ID {
		return fmt.Errorf("an edit, a file or a comment changed since the result %s; read the comments again, then run it without --write and read the new result", *write)
	}
	if err := res.Write(); err != nil {
		return err
	}
	if err := appendMarks(dir, review.ProcessedFileName, res.Comments); err != nil {
		return fmt.Errorf("the files are written, but marking the comments done failed: %w", err)
	}
	os.RemoveAll(copies) // a leftover copy does no harm: the next call clears it
	for _, f := range res.Files {
		fmt.Println("WROTE     ", f.Path)
	}
	fmt.Println(doneSummary(len(res.Comments), 0))
	fmt.Println("Now reply on each: " + strings.Join(res.Comments, " "))
	return nil
}

// openComments is what each comment that needs work asks for: its text and its
// thread, by id. It is the set that `handcar comments` lists.
func openComments(csvPath string) (map[string]string, error) {
	list, err := review.LoadComments(csvPath, false)
	if err != nil {
		return nil, fmt.Errorf("read comments: %w", err)
	}
	open := make(map[string]string, len(list))
	for _, c := range list {
		asks, err := json.Marshal([]any{c.Body, c.Text, c.Thread})
		if err != nil {
			return nil, err
		}
		open[c.ID] = string(asks)
	}
	return open, nil
}

// readParts reads one part from each file.
func readParts(paths []string) ([]combine.Part, error) {
	parts := make([]combine.Part, 0, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		got, err := decodePayload[combine.Part](raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if len(got) != 1 {
			return nil, fmt.Errorf("%s holds %d parts; put each part in its own file", path, len(got))
		}
		if got[0].Name == "" {
			got[0].Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		parts = append(parts, got[0])
	}
	return parts, nil
}

// writeCopies puts the combined files in the store and says what to do next.
func writeCopies(copies string, res combine.Result) error {
	if err := os.RemoveAll(copies); err != nil {
		return err
	}
	if len(res.Files) == 0 {
		return fmt.Errorf("the edits change nothing")
	}
	for _, f := range res.Files {
		path := filepath.Join(copies, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, f.After, 0o644); err != nil {
			return err
		}
		fmt.Printf("COMBINED   %s  (%s)\n", path, f.Path)
	}
	fmt.Println("CHECK     ", res.ID)
	fmt.Println("No reviewed file changed. Read each combined file as a whole. When the parts fit, run the same command with --write " + res.ID)
	return nil
}

// Package combine puts the edits of several subagents together (#416). Each part
// is one subagent's work: its edits, and the comments they answer. The parts are
// laid over the files as they are on disk, in memory, so an orchestrator can read
// the whole result before any of it is written.
//
// Nothing here writes a reviewed file except Write, and Write refuses a file that
// is no longer what the edits were made for.
package combine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/names"
)

// Part is what one subagent hands back.
type Part struct {
	Name     string   `json:"part"`
	Comments []string `json:"comments"`
	Edits    []Edit   `json:"edits"`
}

// Edit replaces whole lines: Original, which starts at FromLine, with Proposed.
// The fields are those of `handcar suggest`. Original decides: when it is not at
// FromLine but stands in the file exactly once, that place is used.
type Edit struct {
	File     string  `json:"file"`
	FromLine int     `json:"from_line"`
	Original string  `json:"original"`
	Proposed *string `json:"proposed"` // a pointer: "" deletes the lines, a missing one is a mistake
}

// Problem is a reason that the parts do not fit together, with the part that has
// to change.
type Problem struct {
	Part string
	Text string
}

// File is one file with every part's edits in it.
type File struct {
	Path   string // relative to the root, with forward slashes
	Before []byte
	After  []byte
	target string // where to write, with symbolic links resolved
}

// Result is the parts, combined. ID names exactly this result: the folder, the
// files as they were on disk, the edits, and what each comment asked for.
type Result struct {
	ID       string
	Files    []File
	Comments []string
}

// placed is an edit with the lines it takes up in its file, 0-based and half-open.
type placed struct {
	part     string
	from, to int
	proposed string
}

// Combine lays the parts over the files under root. open holds the comments that
// need work now, by id, each with what it asks for: a comment that is not in it
// cannot be answered, and one whose text changes gives the result another ID.
// The problems, when there are any, are all of them, so that each part goes back
// to its subagent once.
func Combine(root string, open map[string]string, parts []Part) (Result, []Problem, error) {
	var problems []Problem
	bad := func(part, format string, args ...any) {
		problems = append(problems, Problem{Part: part, Text: fmt.Sprintf(format, args...)})
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Result{}, nil, err
	}

	var res Result
	owner := map[string]string{} // comment id -> part
	files := map[string]*File{}  // by the resolved path, so two names of one file are one
	edits := map[string][]placed{}
	seen := map[string]bool{}
	for _, p := range parts {
		if seen[p.Name] {
			bad(p.Name, "another part has the same name; give each part its own")
		}
		seen[p.Name] = true
		if len(p.Edits) == 0 {
			bad(p.Name, "it has no edits; answer its comments with `handcar reply --answered` instead")
		}
		if len(p.Comments) == 0 {
			bad(p.Name, "\"comments\" is empty; name the comments it answers")
		}
		for _, id := range p.Comments {
			if _, ok := open[id]; !ok {
				bad(p.Name, "comment %s needs no work now: it is unknown, a draft, resolved or already done; take it out", id)
				continue
			}
			if other, taken := owner[id]; taken && other != p.Name {
				bad(p.Name, "comment %s is also in part %s; one part must own it", id, other)
				continue
			} else if !taken {
				res.Comments = append(res.Comments, id)
			}
			owner[id] = p.Name
		}
		changes := false
		for i, e := range p.Edits {
			if e.Proposed == nil {
				bad(p.Name, "edit %d (%s): \"proposed\" is missing; use \"\" to delete the lines", i+1, e.File)
				continue
			}
			target, err := resolve(realRoot, e.File)
			if err != nil {
				bad(p.Name, "edit %d: %v", i+1, err)
				continue
			}
			f := files[target]
			if f == nil {
				data, err := os.ReadFile(target)
				if err != nil {
					bad(p.Name, "edit %d: %v", i+1, err)
					continue
				}
				rel, err := filepath.Rel(realRoot, target)
				if err != nil {
					return Result{}, nil, err
				}
				f = &File{Path: filepath.ToSlash(rel), Before: data, target: target}
				files[target] = f
			}
			from, to, err := place(splitLines(f.Before), e)
			if err != nil {
				bad(p.Name, "edit %d (%s:%d): %v", i+1, e.File, e.FromLine, err)
				continue
			}
			one := placed{part: p.Name, from: from, to: to, proposed: *e.Proposed}
			edits[target] = append(edits[target], one)
			changes = changes || !bytes.Equal(f.Before, apply(f.Before, []placed{one}))
		}
		if len(p.Edits) > 0 && !changes && !slices.ContainsFunc(problems, func(q Problem) bool { return q.Part == p.Name }) {
			bad(p.Name, "its edits change nothing; answer its comments with `handcar reply --answered` instead")
		}
	}

	for _, target := range slices.Sorted(maps.Keys(edits)) {
		list := edits[target]
		slices.SortStableFunc(list, func(a, b placed) int { return a.from - b.from })
		f, last := files[target], 0
		for i := 1; i < len(list); i++ {
			// Against the edit that reaches furthest, not the one before: a long
			// edit can cover several that start after it.
			if list[i-1].to > list[last].to {
				last = i - 1
			}
			if a, b := list[last], list[i]; b.from < a.to {
				if a.part == b.part {
					bad(b.part, "two of its edits change %s line %d", f.Path, b.from+1)
				} else {
					bad(b.part, "%s line %d is also changed by part %s; one part must own it", f.Path, b.from+1, a.part)
				}
			}
		}
		f.After = apply(f.Before, list)
	}
	if len(problems) > 0 {
		return Result{}, problems, nil
	}

	for _, f := range files {
		if !bytes.Equal(f.Before, f.After) {
			res.Files = append(res.Files, *f)
		}
	}
	slices.SortFunc(res.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	asked := make([]string, len(res.Comments))
	for i, id := range res.Comments {
		asked[i] = open[id]
	}
	res.ID, err = id(realRoot, res, asked)
	return res, nil, err
}

// id is a hash of everything a write would do, and of what it answers.
func id(root string, r Result, asked []string) (string, error) {
	data, err := json.Marshal(struct {
		Root     string
		Files    []File
		Comments []string
		Asked    []string
	}{root, r.Files, r.Comments, asked})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:6]), nil
}

// resolve is the real path of a file named by an edit. It refuses one outside
// root, also through a symbolic link, and one in a review's store.
func resolve(realRoot, file string) (string, error) {
	if file == "" {
		return "", errors.New("\"file\" is missing")
	}
	local := filepath.FromSlash(file)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("%s is not a path inside the reviewed folder", file)
	}
	target, err := filepath.EvalSymlinks(filepath.Join(realRoot, local))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s does not exist; make a new file yourself, after the write", file)
	} else if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, target)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s leads outside the reviewed folder", file)
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if names.IsStoreDir(seg) || seg == ".git" {
			return "", fmt.Errorf("%s is not a reviewed file", file)
		}
	}
	if fi, err := os.Stat(target); err != nil {
		return "", err
	} else if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", file)
	} else if fi.Mode().Perm()&0o200 == 0 {
		// A write replaces the file, so its mode alone would not stop it. A
		// review of a run shows a read-only copy: an edit there would be lost.
		return "", fmt.Errorf("%s is read-only; if the review shows a copy, name the folder of the real files with --in", file)
	}
	return target, nil
}

// place finds the lines that an edit replaces.
func place(lines []string, e Edit) (from, to int, err error) {
	if strings.TrimRight(e.Original, "\r\n") == "" {
		return 0, 0, errors.New("\"original\" is empty; to add text, quote a line beside it and repeat that line in \"proposed\"")
	}
	want := textLines(e.Original)
	at := func(i int) bool {
		if i < 0 || i+len(want) > len(lines) {
			return false
		}
		for j, w := range want {
			if strings.TrimRight(lines[i+j], "\r\n") != w {
				return false
			}
		}
		return true
	}
	if at(e.FromLine - 1) {
		return e.FromLine - 1, e.FromLine - 1 + len(want), nil
	}
	found := -1
	for i := range lines {
		if !at(i) {
			continue
		}
		if found >= 0 {
			return 0, 0, errors.New("the lines there are not its \"original\", which stands in the file more than once; read the file again")
		}
		found = i
	}
	if found < 0 {
		return 0, 0, errors.New("its \"original\" is not in the file; read the file again, since the text may have changed")
	}
	return found, found + len(want), nil
}

// apply writes the edits, sorted by line, into before. New lines get the line
// ending of the lines around them, and a last line without one stays without.
func apply(before []byte, list []placed) []byte {
	lines := splitLines(before)
	var out strings.Builder
	next := 0
	for _, e := range list {
		if e.from < next {
			continue // an overlap: reported, and the result is not used
		}
		for _, l := range lines[next:e.from] {
			out.WriteString(l)
		}
		next = e.to
		if e.proposed == "" {
			continue
		}
		eol := "\n"
		if at := e.from; strings.HasSuffix(lines[at], "\r\n") || (at > 0 && !strings.HasSuffix(lines[at], "\n") && strings.HasSuffix(lines[at-1], "\r\n")) {
			eol = "\r\n"
		}
		fresh := textLines(e.proposed)
		for i, l := range fresh {
			out.WriteString(l)
			if i < len(fresh)-1 || strings.HasSuffix(lines[e.to-1], "\n") {
				out.WriteString(eol)
			}
		}
	}
	for _, l := range lines[next:] {
		out.WriteString(l)
	}
	return []byte(out.String())
}

// splitLines cuts data into lines that keep their line endings.
func splitLines(data []byte) []string {
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// textLines is an edit's text as lines without endings. One line break at the
// end closes the last line; it is not a line of its own.
func textLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// Write puts the result on disk. It looks at every file again before it writes
// the first, so text that someone typed since Combine is never lost to an edit
// that was made for the old text.
func (r Result) Write() error {
	for _, f := range r.Files {
		now, err := os.ReadFile(f.target)
		if err != nil {
			return err
		}
		if !bytes.Equal(now, f.Before) {
			return fmt.Errorf("%s changed just now; nothing was written", f.Path)
		}
	}
	for i, f := range r.Files {
		if err := library.WriteFileAtomic(f.target, f.After, 0o644); err != nil {
			var done []string
			for _, d := range r.Files[:i] {
				done = append(done, d.Path)
			}
			if len(done) > 0 {
				return fmt.Errorf("write %s: %w (already written: %s)", f.Path, err, strings.Join(done, ", "))
			}
			return fmt.Errorf("write %s: %w", f.Path, err)
		}
	}
	return nil
}

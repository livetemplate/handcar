package execrun

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"
)

// findings.go tells what a rule's match really is, and where it sits: a word in
// a string is no skipped test, a wait is an assertion, and a card is about the
// function it is in and not about the whole file. Where one of these is not
// certain, the card is made, and is about the whole file.

// waitRE is a call of a helper that waits for something and fails when it does
// not come: waitFor(, wait_until(, waitJSTrue(, page.WaitVisible(, Eventually(.
// A plain Wait( joins goroutines, and a wait for time (sleepRE, timeArgRE)
// proves nothing.
var (
	waitRE     = regexp.MustCompile(`\b([wW]ait(?:[A-Z]\w*|_[a-z]\w*)|[eE]ventually\w*)\s*\(`)
	sleepRE    = regexp.MustCompile(`(?i)^wait_?(for_?)?(timeout|time|duration|ms|millis\w*|seconds?|group|delay|debounce|promises|(next_?)?tick|(animation_?)?frame)$`)
	timeArgRE  = regexp.MustCompile(`^\s*(\d|time\.|\))`) // or nothing to wait for
	declaredRE = regexp.MustCompile(`^\s*(?:(?:export|default|async)\s+)*(?:func|def|function)\b`)
)

// asserts reports whether an added line can take a removed assertion's place.
func asserts(line string) bool {
	return assertRE.MatchString(line) || waits(line)
}

// waits reports whether line calls a helper that waits for something. One that
// is only named, in a comment, a string or its own definition, checks nothing.
func waits(line string) bool {
	if declaredRE.MatchString(line) || strings.HasPrefix(strings.TrimSpace(line), "*") {
		return false
	}
	for _, m := range waitRE.FindAllStringSubmatchIndex(line, -1) {
		before, name, args := line[:m[0]], line[m[2]:m[3]], line[m[1]:]
		if strings.ContainsAny(before, "\"'`#") || strings.Contains(before, "//") || strings.Contains(before, "/*") {
			return false
		}
		if !sleepRE.MatchString(name) && !timeArgRE.MatchString(args) && !opensBody(args) {
			return true
		}
	}
	return false
}

// opensBody reports whether args, the text after a name's parenthesis, closes it
// and goes on as a definition does: with a type, or with the start of a body.
func opensBody(args string) bool {
	depth := 1
	for i, c := range args {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 {
			rest := strings.TrimSpace(args[i+1:])
			return strings.HasPrefix(rest, ":") || strings.HasSuffix(rest, "{")
		}
	}
	return false
}

// lineStrings are the files whose plain quotes open and close on one line.
var lineStrings = []string{".js", ".cjs", ".mjs", ".ts", ".cts", ".mts", ".py", ".java"}

// quoted reports whether every match of re in text, line n of the test file at
// name, is inside a string: text the test reads, and nothing it does. content is
// the file. Where that is not certain it says no, and the line gets its card.
func quoted(re *regexp.Regexp, name string, content []byte, n int, text string) bool {
	found := re.FindAllStringIndex(text, -1)
	start, ok := lineStart(content, n, text)
	if found == nil || !ok {
		return false
	}
	in := func(from, to int) bool { return inLineString(text, from, to) }
	if ext := path.Ext(name); ext != ".go" {
		if !slices.Contains(lineStrings, ext) || bytes.HasSuffix(bytes.TrimSpace(content[:start]), []byte("\\")) {
			return false // or the line goes on with a string of the one before
		}
	} else {
		strs := goStrings(content)
		in = func(from, to int) bool {
			return slices.ContainsFunc(strs, func(s [2]int) bool { return s[0] < start+from && start+to < s[1] })
		}
	}
	return !slices.ContainsFunc(found, func(m []int) bool { return !in(m[0], m[1]) })
}

// lineStart is where line n of content starts, when that line is text.
func lineStart(content []byte, n int, text string) (int, bool) {
	at := 0
	for i := 1; i < n; i++ {
		next := slices.Index(content[at:], '\n')
		if next < 0 {
			return 0, false
		}
		at += next + 1
	}
	return at, n > 0 && strings.HasPrefix(string(content[at:]), text)
}

// goStrings is where each string of a Go file starts and ends, its quotes
// included; nil for a file that is not Go as written.
func goStrings(src []byte) [][2]int {
	var out [][2]int
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var s scanner.Scanner
	bad := false
	s.Init(file, src, func(token.Position, string) { bad = true }, 0)
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF || bad {
			break
		}
		if tok != token.STRING {
			continue
		}
		from := file.Offset(pos)
		to := from + len(lit)
		if lit[0] == '`' { // the scanner leaves carriage returns out of lit
			to = from + 1 + slices.Index(src[from+1:], '`') + 1
		}
		out = append(out, [2]int{from, to})
	}
	if bad {
		return nil
	}
	return out
}

// inLineString reports whether text[from:to] is inside a string that opens and
// closes on this line, in a language read without a parser. It says no as soon as
// a quote may be something else: after a slash or a hash, which can open a comment
// or a pattern; on a line with a quote or a comment's end that can close what an
// earlier line opened; and where the quote follows a letter, as in don't or in a
// string that runs code.
func inLineString(text string, from, to int) bool {
	for _, over := range []string{"`", `"""`, "'''", "*/"} {
		if strings.Contains(text, over) {
			return false
		}
	}
	var quote, last byte // last is the last byte that is no space
	open := 0
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote != 0 && c == '\\':
			i++
		case quote != 0 && c == quote:
			if open < from && to <= i {
				return true
			}
			quote = 0
		case quote != 0:
		case i >= from, c == '/', c == '#':
			return false
		case c == '"' || c == '\'':
			if last == 0 || !strings.ContainsRune("(,=:[{+", rune(last)) {
				return false
			}
			quote, open = c, i
		}
		if c != ' ' && c != '\t' {
			last = c
		}
	}
	return false
}

// around is the code that lines first to last of the file at name stand in, as
// one hash: each whole function or other top-level block they touch, its name and
// its conditions included. A yes to a finding holds while this stays the same,
// wherever it moves to. "" when that code cannot be told for certain. In a test
// file it must be a test: a skip or a lint comment outside of one can apply to the
// whole file, and to each test added to it later.
func around(name string, content []byte, first, last int) string {
	if content == nil || first < 1 {
		return ""
	}
	lines := strings.Split(string(content), "\n")
	test := testFileRE.MatchString(name)
	var blocks [][2]int
	switch {
	case path.Ext(name) == ".go":
		blocks = goBlocks(content, test)
	case test:
		blocks = testBlocks(content, lines)
	}
	var in []string
	next := first // the first line not covered yet
	for _, b := range blocks {
		if b[1] < next || b[0] > last {
			continue
		}
		if b[0] > next && strings.TrimSpace(strings.Join(lines[next-1:b[0]-1], "")) != "" || b[1] > len(lines) {
			return "" // a line outside every block
		}
		in = append(in, lines[b[0]-1:b[1]]...)
		next = b[1] + 1
	}
	if in == nil || next <= last && strings.TrimSpace(strings.Join(lines[min(next-1, len(lines)):min(last, len(lines))], "")) != "" {
		return ""
	}
	return hashBytes([]byte(strings.Join(in, "\n")))[:16]
}

// goTestRE is the name of a function that go test runs, a suite's included.
var goTestRE = regexp.MustCompile(`^(Test|Benchmark|Fuzz|Example)([^a-z]|$)`)

// goBlocks is the first and last line of each declaration of a Go file, or only of
// each test, with the comment on it; nil for a file that is not Go as written.
func goBlocks(content []byte, tests bool) [][2]int {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", content, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	line := func(p token.Pos) int { return fset.PositionFor(p, false).Line }
	var out [][2]int
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); tests && (!ok || fn.Name.Name == "TestMain" || !goTestRE.MatchString(fn.Name.Name)) {
			continue
		}
		from := d.Pos()
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Doc != nil {
				from = d.Doc.Pos()
			}
		case *ast.GenDecl:
			if d.Doc != nil {
				from = d.Doc.Pos()
			}
		}
		if at := line(from); len(out) == 0 || at > out[len(out)-1][1] {
			out = append(out, [2]int{at, line(d.End())})
		} else {
			out[len(out)-1][1] = line(d.End()) // two on one line
		}
	}
	return out
}

// goesOnRE is a line at the margin that belongs to the block above it.
var goesOnRE = regexp.MustCompile(`^([)\]}]|(else|elif|except|finally|catch|rescue|ensure|end)\b)`)

// testRE is the line a test or a group of tests starts with, and fileWideRE a
// comment that turns a check off from its line to the file's end.
var (
	testRE     = regexp.MustCompile(`^((async )?def test|class Test|(it|test|describe|xit)\b)`)
	fileWideRE = regexp.MustCompile(`eslint-disable([^-]|$)`)
)

// testBlocks is the tests of a file in any other language: each block starts at a
// line at the margin that follows an empty one. A file that can hold text over
// several lines has none, because such text can stand at the margin anywhere.
func testBlocks(content []byte, lines []string) [][2]int {
	for _, over := range []string{"`", `"""`, "'''", "<<"} {
		if bytes.Contains(content, []byte(over)) {
			return nil
		}
	}
	if fileWideRE.Match(content) {
		return nil
	}
	var out [][2]int
	empty := true
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			empty = true
			continue
		}
		margin := l[0] != ' ' && l[0] != '\t' && !goesOnRE.MatchString(l)
		if len(out) == 0 || empty && margin {
			out = append(out, [2]int{i + 1, i + 1})
		}
		out[len(out)-1][1], empty = i+1, false
	}
	// A test starts with its name, after any decorator, and holds no other line at
	// the margin: one of those can be about the whole file.
	return slices.DeleteFunc(out, func(b [2]int) bool {
		first := b[0] - 1
		for first < b[1]-1 && strings.HasPrefix(lines[first], "@") {
			first++
		}
		return !testRE.MatchString(lines[first]) || slices.ContainsFunc(lines[first+1:b[1]], func(l string) bool {
			return strings.TrimSpace(l) != "" && l[0] != ' ' && l[0] != '\t' && !goesOnRE.MatchString(l)
		})
	})
}

// places is what a yes to one card about all of cards settles: every finding,
// where it is, and every decision. nil when one of them is known by more than
// that, so that no card counts as answered with one of its members unseen.
func (r *Run) places(cards []BriefCard) []string {
	var out []string
	for _, c := range cards {
		switch {
		case c.Agent:
			out = append(out, r.cardID(c))
		case len(c.Places) == 0:
			return nil
		}
		out = append(out, c.Places...)
	}
	return out
}

// treeFiles reads files of tree in the repository at dir, each once.
func treeFiles(ctx context.Context, dir, tree string) func(name string) []byte {
	have := map[string][]byte{}
	return func(name string) []byte {
		data, ok := have[name]
		if !ok {
			key := tree + ":" + name
			data = readBlobs(ctx, dir, []string{key})[key]
			have[name] = data
		}
		return data
	}
}

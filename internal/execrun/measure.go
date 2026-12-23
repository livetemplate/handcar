package execrun

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Measured is how big a finished change is.
type Measured struct {
	// Files and Lines are the code: each changed file, and each line added or
	// removed. A line that only moved, a blank line, and the second of two
	// files with the same name, kind and change count as nothing.
	Files, Lines int
	// Left is the files left out of the code, by kind (kindTest, kindDoc,
	// kindGenerated), and LeftLines their changed lines.
	Left      map[string]int
	LeftLines int
	// Dependencies are the lines that add one and the lock files, and Binary the files whose
	// change nobody can read as lines.
	Dependencies, Binary []string
}

const (
	kindTest      = "test"
	kindDoc       = "doc"
	kindGenerated = "generated"
)

// over is each reason the change is not small.
func (m Measured) over() []string {
	out := overLimits(0, m.Files, m.Lines)
	if m.LeftLines > smallLeftOut {
		out = append(out, fmt.Sprintf("it has %d lines of tests and docs, and small is at most %d", m.LeftLines, smallLeftOut))
	}
	if m.Dependencies != nil {
		out = append(out, touchWords["dependency"])
	}
	if m.Binary != nil {
		out = append(out, "it changes a file that is not text, "+m.Binary[0])
	}
	return out
}

// String is the counts for a person: "2 code files, 60 lines, plus 3 test files".
func (m Measured) String() string {
	s := counted(m.Files, "code file", "code files") + ", " + counted(m.Lines, "line", "lines")
	var left []string
	for _, kind := range []string{kindTest, kindDoc, kindGenerated} {
		if n := m.Left[kind]; n > 0 {
			left = append(left, counted(n, kind+" file", kind+" files"))
		}
	}
	if left != nil {
		s += ", plus " + strings.Join(left, " and ")
	}
	return s
}

// docNames are the Markdown files that document a repository. Any other .md
// file can be part of the program, as handcar's own prompts are.
var docNames = []string{"readme.md", "changelog.md", "contributing.md", "security.md", "claude.md", "agents.md"}

// leftOut is the kind of file that is not counted as code, or "" for code.
// generated names the files the repository marks as generated.
func leftOut(file string, generated map[string]bool) string {
	switch {
	case testFileRE.MatchString(file), strings.HasPrefix(file, "e2e/"), slices.Contains(strings.Split(path.Dir(file), "/"), "testdata"):
		return kindTest
	case strings.HasPrefix(file, "docs/"), slices.Contains(docNames, strings.ToLower(path.Base(file))):
		return kindDoc
	case generated[file]:
		return kindGenerated
	}
	return ""
}

// fileChange is one file's part of a change.
type fileChange struct {
	path, mode     string // mode is the new one
	old, new       string // the blobs
	added, removed []string
}

// measure counts r's whole change: its work as it is now, against the commit
// the run started from. It is not r.from(), which moves to the last commit the
// reviewer approved. During a base merge it is the merged base: r.Base moves
// there only with the push, and the base's own commits are not the run's.
func (d Deps) measure(ctx context.Context, r *Run) (Measured, error) {
	from := r.Base
	if r.MergeTip != "" {
		from = r.MergeTip
	}
	tree, err := workTree(ctx, d.path(r, "size.index"), r)
	if err != nil {
		return Measured{}, err
	}
	files, err := treeDiff(ctx, r.Worktree, from, tree)
	if err != nil {
		return Measured{}, err
	}
	return countChange(files, generatedFiles(ctx, r, from, files)), nil
}

// countChange measures files.
func countChange(files []fileChange, generated map[string]bool) Measured {
	m := Measured{Left: map[string]int{}}
	added := map[string]bool{} // the content of each new file
	for _, f := range files {
		if zeroBlob(f.old) {
			added[f.new] = true
		}
	}
	twins := map[string]bool{}
	// Per kind, how many more times a line was added than removed: one that
	// was removed and added again, in any file, is a move and comes to zero.
	net := map[bool]map[string]int{true: {}, false: {}}
	for _, f := range files {
		kind := leftOut(f.path, generated)
		if len(f.added)+len(f.removed) > 0 {
			// Only files of one kind are twins: a document is no copy of code.
			key := kind + "\x00" + path.Base(f.path) + "\x00" + strings.Join(f.added, "\n") + "\x00" + strings.Join(f.removed, "\n")
			if twins[key] {
				continue
			}
			twins[key] = true
		}
		if !zeroBlob(f.new) || !added[f.old] { // else it only moved, and counts where it is now
			if kind == "" {
				m.Files++
			} else {
				m.Left[kind]++
			}
		}
		if kind == "" && slices.ContainsFunc(append(slices.Clone(f.added), f.removed...), func(l string) bool { return strings.Contains(l, "\x00") }) {
			m.Binary = append(m.Binary, f.path)
			continue
		}
		if f.mode == "160000" {
			m.Dependencies = append(m.Dependencies, f.path) // another repository's commit
		}
		lines := net[kind == ""]
		for _, l := range f.added {
			lines[strings.TrimSpace(l)]++
		}
		for _, l := range f.removed {
			lines[strings.TrimSpace(l)]--
		}
	}
	for code, lines := range net {
		delete(lines, "")
		for _, n := range lines {
			if code {
				m.Lines += max(n, -n)
			} else {
				m.LeftLines += max(n, -n)
			}
		}
	}
	for _, f := range files {
		if leftOut(f.path, nil) != "" {
			continue
		}
		if isLockFile(f.path) {
			m.Dependencies = append(m.Dependencies, f.path)
			continue
		}
		for _, l := range f.added {
			if t := strings.TrimSpace(l); addsDependency(f.path, l) && net[true][t] > 0 {
				m.Dependencies = append(m.Dependencies, t)
			}
		}
	}
	return m
}

func zeroBlob(id string) bool { return strings.Trim(id, "0") == "" }

// treeDiff is what changed between the commits or trees from and to, in the
// repository at dir.
func treeDiff(ctx context.Context, dir, from, to string) ([]fileChange, error) {
	files, err := changedBlobs(ctx, dir, from, to)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f fileChange) bool { return isStore(f.path) })
	at := map[string]int{}
	for i, f := range files {
		at[f.path] = i
	}
	var f *fileChange
	err = walkDiff(ctx, dir, from, to, diffReader{
		file: func(name string, _ bool) {
			f = nil
			if i, ok := at[name]; ok {
				f = &files[i]
			}
		},
		line: func(added bool, _ int, text string) {
			switch {
			case f == nil:
			case added:
				f.added = append(f.added, text)
			default:
				f.removed = append(f.removed, text)
			}
		},
	})
	return files, err
}

// changedBlobs is every path that differs between from and to, a mode or
// binary change included, with no lines.
func changedBlobs(ctx context.Context, dir, from, to string) ([]fileChange, error) {
	raw, err := gitRaw(ctx, dir, safeGit, "diff-tree", "-r", "--raw", "-z", "--no-abbrev", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	var files []fileChange
	fields := strings.Split(string(raw), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(fields[i]) // old mode, new mode, old blob, new blob, status
		if len(meta) != 5 {
			return nil, fmt.Errorf("git listed a change as %q", fields[i])
		}
		files = append(files, fileChange{path: fields[i+1], mode: meta[1], old: meta[2], new: meta[3]})
	}
	return files, nil
}

// movedTo is where the work adds the content of the deleted file f unchanged,
// or "". A test moved to a name that no test runner reads is deleted.
func movedTo(f fileChange, changes []fileChange) string {
	for _, c := range changes {
		if zeroBlob(c.old) && c.new == f.old && (leftOut(f.path, nil) != kindTest || leftOut(c.path, nil) == kindTest && path.Ext(c.path) == path.Ext(f.path)) {
			return c.path
		}
	}
	return ""
}

// diffReader is told what walkDiff reads. A nil hunk is left out.
type diffReader struct {
	// file starts a file's lines; gone says that the work deletes it.
	file func(name string, gone bool)
	// hunk starts a hunk, in the function or section git names for it, at line
	// at of the new side.
	hunk func(within string, at int)
	// line is one added or removed line, with its number on that side.
	line func(added bool, n int, text string)
}

var hunkRE = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$`)

// walkDiff reads the lines that differ between from and to in the repository
// at dir.
//
// The work can hold a .gitattributes file, and the agent can write the
// repository's git settings. Neither may decide what is read: every file is
// read as text, with no outside diff program, and with the prefixes the
// reading below expects.
func walkDiff(ctx context.Context, dir, from, to string, tell diffReader) error {
	patch, err := gitRaw(ctx, dir, safeGit, "-c", "core.quotePath=false", "diff-tree", "-r", "-p", "-U0", "--text",
		"--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", from, to)
	if err != nil {
		return err
	}
	var name string
	var gone bool
	var oldLn, newLn int
	// A hunk's header says how many lines follow it. Those are the work's
	// lines whatever they start with: an added line "++ b/x" is no header.
	var leftOld, leftNew int
	for _, l := range strings.Split(string(patch), "\n") {
		switch {
		case leftNew > 0 && strings.HasPrefix(l, "+"):
			tell.line(true, newLn, l[1:])
			leftNew, newLn = leftNew-1, newLn+1
		case leftOld > 0 && strings.HasPrefix(l, "-"):
			tell.line(false, oldLn, l[1:])
			leftOld, oldLn = leftOld-1, oldLn+1
		case strings.HasPrefix(l, `\`): // "\ No newline at end of file"
		case leftOld > 0 || leftNew > 0:
			return fmt.Errorf("the diff of %s is not as git writes it: %q", name, l)
		case strings.HasPrefix(l, "diff --git "):
			gone = false
		case strings.HasPrefix(l, "deleted file mode"):
			gone = true // the path follows on the "--- a/" line
		case gone && (strings.HasPrefix(l, "--- a/") || strings.HasPrefix(l, `--- "a/`)):
			name = diffPath(strings.TrimPrefix(l, "--- "), "a/")
			tell.file(name, true)
		case strings.HasPrefix(l, "+++ b/"), strings.HasPrefix(l, `+++ "b/`):
			name = diffPath(strings.TrimPrefix(l, "+++ "), "b/")
			tell.file(name, false)
		default:
			h := hunkRE.FindStringSubmatch(l)
			if h == nil {
				continue
			}
			oldLn, _ = strconv.Atoi(h[1])
			newLn, _ = strconv.Atoi(h[3])
			leftOld, leftNew = hunkCount(h[2]), hunkCount(h[4])
			if tell.hunk != nil {
				tell.hunk(strings.TrimSpace(h[5]), newLn)
			}
		}
	}
	return nil
}

// hunkCount is a line count of a hunk's header, which leaves out a 1.
func hunkCount(s string) int {
	if s == "" {
		return 1
	}
	n, _ := strconv.Atoi(s)
	return n
}

var (
	// jsonPairRE is a key with a text value, and tomlPairRE a key with any.
	jsonPairRE = regexp.MustCompile(`"([^"]+)"\s*:\s*"([^"]*)"`)
	tomlPairRE = regexp.MustCompile(`^([\w."'-]+)\s*=\s*(.+)$`)
	tomlItemRE = regexp.MustCompile(`^("[^"]+"|'[^']+')\s*,?$`)
	// versionRE is a value that says which version of a package to take, or
	// from where: a number, a range, a tag, an address or owner/repository.
	versionRE = regexp.MustCompile(`^([\^~<>=!v\s]*\d|[x*]?$|(latest|next|beta|alpha|canary|nightly|rc)$|(npm|jsr|git|git\+\w+|ssh|https?|github|gitlab|bitbucket|gist|file|link|portal|patch|workspace|catalog):|[A-Za-z0-9][\w-]*/[\w-]+(\.git)?(#\S*)?$)`)
	tableRE   = regexp.MustCompile(`\b(version|git|path|url|workspace|registry|index)\s*=`)
	gemRE     = regexp.MustCompile(`^(gem|gemspec|git|path|source)\b|\.add_\w*dependency\b`)
	gradleRE  = regexp.MustCompile(`['"][\w.-]+:[\w.-]+(:|['"])|^(id|alias|apply|classpath|api|kapt|ksp|\w*([iI]mplementation|[cC]ompileOnly|[rR]untimeOnly|Api))\b`)
	pomRE     = regexp.MustCompile(`<(dependency|parent|plugin|extension|groupId|artifactId|version)>`)
	csprojRE  = regexp.MustCompile(`<(PackageReference|PackageVersion|ProjectReference|Reference)\b`)

	// notPackages are keys of a manifest that name no package, though their
	// value can look like a version.
	notPackages = []string{"name", "version", "description", "main", "module", "types", "typings", "type", "license", "author", "homepage", "private",
		"repository", "url", "email", "directory", "node", "npm", "pnpm", "yarn", "edition", "rust-version", "resolver", "readme",
		"python", "requires-python", "python_version", "pythonVersion", "target-version", "minversion"}
	// notRequires are the words that open a go.mod line that adds no module.
	notRequires = []string{"module", "go", "toolchain", "godebug", "exclude", "retract", "ignore"}
)

// addsDependency reports whether line, added to file, adds a dependency or
// changes the version of one. It errs on the side of yes: a missed one could
// go in with nobody asked, and one too many only asks.
func addsDependency(file, line string) bool {
	t := strings.TrimSpace(line)
	if strings.Trim(t, "(){}[], ") == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") {
		return false
	}
	base := path.Base(file)
	switch ext := path.Ext(base); {
	case base == "go.mod":
		return !strings.HasSuffix(t, "(") && !slices.Contains(notRequires, strings.Fields(t)[0])
	case strings.HasPrefix(base, "requirements") && ext == ".txt":
		return !strings.HasPrefix(t, "--hash")
	case base == "package.json", base == "composer.json":
		return slices.ContainsFunc(jsonPairRE.FindAllStringSubmatch(t, -1), func(p []string) bool {
			return !slices.Contains(notPackages, p[1]) && versionRE.MatchString(p[2])
		})
	case base == "Cargo.toml", base == "pyproject.toml", base == "Pipfile", base == "libs.versions.toml":
		return addsTomlDependency(base, t)
	case base == "Gemfile", ext == ".gemspec":
		return gemRE.MatchString(t)
	case base == "build.gradle", base == "build.gradle.kts":
		return gradleRE.MatchString(t)
	case base == "pom.xml":
		return pomRE.MatchString(t)
	case ext == ".csproj", base == "Directory.Packages.props":
		return csprojRE.MatchString(t)
	}
	return false
}

// addsTomlDependency is addsDependency for the line t of a TOML manifest.
func addsTomlDependency(base, t string) bool {
	if strings.HasPrefix(t, "[") {
		return strings.Contains(t, "dependencies.") // the table of one package
	}
	if tomlItemRE.MatchString(t) {
		return base == "pyproject.toml" && !strings.Contains(t, "::") // "::" is in a classifier
	}
	p := tomlPairRE.FindStringSubmatch(t)
	if p == nil {
		return false
	}
	key, value := p[1], p[2]
	switch {
	case slices.Contains(notPackages, key):
		return false
	case strings.HasPrefix(value, "{"):
		return tableRE.MatchString(value)
	case strings.Contains(key, "dependencies"), strings.Contains(key, "requires"):
		return strings.ContainsAny(value, `"'`)
	case strings.HasPrefix(value, "["):
		return false
	case strings.HasSuffix(key, ".workspace"), strings.HasSuffix(key, ".version"), strings.HasSuffix(key, ".git"), strings.HasSuffix(key, ".path"):
		return true
	}
	return strings.ContainsAny(value[:1], `"'`) && versionRE.MatchString(strings.Trim(strings.TrimSpace(value), `"'`))
}

// generatedFiles is which of files the repository marks as generated
// (linguist-generated), as its .gitattributes said at commit from: the work
// can change that file, and the agent can write the repository's own
// attributes. Nothing is generated when that cannot be told.
func generatedFiles(ctx context.Context, r *Run, from string, files []fileChange) map[string]bool {
	attrs, err := gitRaw(ctx, r.Worktree, safeGit, "cat-file", "blob", from+":.gitattributes")
	if err != nil || !strings.Contains(string(attrs), "linguist-generated") {
		return nil
	}
	repo, err := newScratchRepo(ctx, r)
	if err != nil {
		return nil
	}
	defer repo.close()
	var names strings.Builder
	for _, f := range files {
		names.WriteString(f.path + "\x00")
	}
	out, err := gitIn(ctx, repo.dir, repo.env, names.String(), "check-attr", "-z", "--stdin", "--source="+from, "linguist-generated")
	if err != nil {
		return nil
	}
	generated := map[string]bool{}
	fields := strings.Split(string(out), "\x00") // path, attribute, value
	for i := 0; i+2 < len(fields); i += 3 {
		generated[filepath.ToSlash(fields[i])] = fields[i+2] == "set" || fields[i+2] == "true"
	}
	return generated
}

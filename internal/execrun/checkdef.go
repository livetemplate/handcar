package execrun

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A check command is known by its name, and what it does is in files the work
// can change: `make test` does what the Makefile says. The work also decides
// which packages an install brings. A change to either is a card.

// checkDefRule is a change to a file that says what a check command does.
const checkDefRule = "changed check"

var (
	// lockFiles hold the exact packages an install takes. Their lines name no
	// dependency in a form worth reading, so any change is one.
	lockFiles = []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "deno.lock",
		"composer.lock", "cargo.lock", "gemfile.lock", "poetry.lock", "uv.lock", "pdm.lock", "pipfile.lock", "packages.lock.json",
		"gradle.lockfile", "mix.lock", "pubspec.lock", "flake.lock", "go.sum", "go.work", "go.work.sum"}
	// checkFiles set what a build tool or a test runner does, whole files at a
	// time, and checkConfigs are the names of those that come with any
	// extension.
	checkFiles = []string{"makefile", "gnumakefile", "pytest.ini", "tox.ini", "setup.cfg", "setup.py", "noxfile.py", "build.rs",
		"mypy.ini", ".flake8", "ruff.toml", ".ruff.toml", ".rubocop.yml", "phpunit.xml", "biome.json",
		".npmrc", ".yarnrc", ".yarnrc.yml", ".pnpmfile.cjs", "pnpm-workspace.yaml"}
	checkConfigs = []string{"jest.config", "vitest.config", "vitest.workspace", "playwright.config", "cypress.config", "karma.conf", ".mocharc", ".golangci",
		"vite.config", "eslint.config", ".eslintrc", "tsconfig"}
	// checkKeys are the parts of a package.json or composer.json that run
	// something: the scripts, those of an install included, and the settings
	// of a test runner.
	checkKeys = []string{"scripts", "jest", "vitest", "mocha", "ava", "eslintConfig", "packageManager"}
	// quietTableRE is the header of a pyproject.toml's table that only lists
	// packages, which have a rule of their own (addsDependency), or addresses.
	// In a table of mixedTableRE only the quietKeys are such.
	quietTableRE = regexp.MustCompile(`^\[(project\.(urls|optional-dependencies)|dependency-groups|tool\.poetry\.(dependencies|dev-dependencies|urls|extras|group\.[\w-]+\.dependencies))\]\s*(#.*)?$`)
	mixedTableRE = regexp.MustCompile(`^\[(project|tool\.poetry)\]\s*(#.*)?$`)
	quietKeys    = []string{"name", "version", "description", "readme", "license", "authors", "maintainers", "keywords", "classifiers",
		"homepage", "repository", "documentation", "requires-python", "dependencies"}
)

func isLockFile(file string) bool {
	return !inTestdata(file) && slices.Contains(lockFiles, strings.ToLower(path.Base(file)))
}

func inTestdata(file string) bool {
	return slices.Contains(strings.Split(path.Dir(file), "/"), "testdata")
}

// changesCheck reports whether the change c, to the file at the path in inside
// its repository, can change what a check command does. runs is
// what the checks name.
func changesCheck(ctx context.Context, dir string, c fileChange, in string, runs checkRuns) bool {
	base := strings.ToLower(path.Base(in))
	switch {
	case inTestdata(in):
		return false
	case slices.Contains(checkFiles, base), path.Ext(base) == ".mk",
		strings.HasSuffix("/"+in, "/.cargo/config"), strings.HasSuffix("/"+in, "/.cargo/config.toml"),
		slices.ContainsFunc(checkConfigs, func(name string) bool { return base == name || strings.HasPrefix(base, name+".") }):
		return true
	case base == "package.json", base == "composer.json":
		return !sameParts(ctx, dir, c, jsonParts)
	case base == "pyproject.toml":
		return !sameParts(ctx, dir, c, tomlParts)
	}
	return runs.name(c.path)
}

// sameParts reports whether both sides of c have the same parts. A side that
// cannot be read is not the same as anything.
func sameParts(ctx context.Context, dir string, c fileChange, parts func([]byte) (string, bool)) bool {
	side := func(blob string) (string, bool) {
		if zeroBlob(blob) {
			return "", true
		}
		data, err := gitRaw(ctx, dir, safeGit, "cat-file", "blob", blob)
		if err != nil {
			return "", false
		}
		return parts(data)
	}
	was, ok := side(c.old)
	now, ok2 := side(c.new)
	return ok && ok2 && was == now
}

// jsonParts is the checkKeys of a JSON manifest, and false when it is not one.
func jsonParts(data []byte) (string, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", false
	}
	var out bytes.Buffer
	for _, key := range checkKeys {
		if v, ok := doc[key]; ok {
			out.WriteString("\n" + key + " ")
			if err := json.Compact(&out, v); err != nil {
				return "", false
			}
		}
	}
	return out.String(), true
}

// tomlParts is a TOML manifest without the lines known to set nothing that a
// check runs: a setting can be written in too many ways to look for it by name.
// It is false for text over several lines, which can hold what reads as a
// header.
func tomlParts(data []byte) (string, bool) {
	text := string(data)
	if strings.Contains(text, `"""`) || strings.Contains(text, "'''") {
		return "", false
	}
	var out []string
	mixed, quiet := false, false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") { // a header of any form, or an array's line
			mixed, quiet = mixedTableRE.MatchString(l), quietTableRE.MatchString(l)
		} else if p := tomlPairRE.FindStringSubmatch(l); mixed && p != nil {
			quiet = slices.Contains(quietKeys, p[1]) // for the lines its value goes on for too
		}
		if !quiet && l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n"), true
}

// checkRuns is what the checks name, by the folder of the file that says so:
// the words of each command a check runs.
type checkRuns map[string][]string

var (
	// textExts are the endings of documents, which a check reads and does not
	// run, and shellExts those of
	// files that a pattern in a command runs.
	textExts  = []string{".md", ".rst", ".adoc"}
	shellExts = []string{".sh", ".bash", ".zsh", ".bats"}

	// installHooks are the scripts an install runs by itself.
	installHooks = []string{"preinstall", "install", "postinstall", "prepare", "prepublish"}

	makeVarRE = regexp.MustCompile(`^\s*(?:(?:export|override)\s+)*([\w.-]+)\s*[:?+!]*=(.*)$`)
	// callRE is a call of targets or scripts by name, and lookRE a command that
	// runs no file it names.
	callRE = regexp.MustCompile(`(?:\bmake|\$\(MAKE\)|\$\{MAKE\}|\b(?:npm|yarn|pnpm|bun|composer)(?:\s+run(?:-script)?)?|\bnpm-run-all|\brun-[sp])((?:[ \t]+[\w:./=-]+)+)`)
	lookRE = regexp.MustCompile(`(^|[\n;&|(])[\s@!-]*(?:test|\[|grep|diff|cmp|ls)[ \t][^\n;&|)]*`)
	// runDirRE is a program given to what runs it, a folder perhaps, and intoRE
	// a command that goes into a folder.
	runDirRE  = regexp.MustCompile(`\b(?:go run|node|deno run|bun|tsx|python3?|ruby)(?:[ \t]+-[\w=./-]+)*[ \t]+([\w./-]*\w)`)
	intoRE    = regexp.MustCompile(`(?:\bcd|\s-C)[ \t]+([\w./-]*\w)`)
	makeRefRE = regexp.MustCompile(`\$[({]([\w.-]+)[)}]`)
)

// readChecks is what the checks name, as each of trees holds it: the words of
// commands, the goal's own, and of what a Makefile or a package.json runs for a
// target or a script that is one of them or is named like a check. Only the
// folders above a changed file are read.
func readChecks(ctx context.Context, dir string, trees []string, changes []fileChange, commands []string) checkRuns {
	runs := checkRuns{}
	asked := strings.Join(commands, "\n")
	runs["."] = commandWords(asked)
	folders := map[string]bool{".": true}
	for _, c := range changes {
		for f := path.Dir(c.path); !folders[f]; f = path.Dir(f) {
			folders[f] = true
		}
	}
	var names []string
	for f := range folders {
		for _, file := range []string{"Makefile", "makefile", "GNUmakefile", "package.json", "composer.json"} {
			for _, tree := range trees {
				names = append(names, tree+":"+path.Join(f, file))
			}
		}
	}
	for name, data := range readBlobs(ctx, dir, names) {
		_, file, _ := strings.Cut(name, ":")
		p := parts{text: map[string]string{}, needs: map[string][]string{}}
		if path.Ext(file) == ".json" {
			var pkg struct {
				Scripts map[string]json.RawMessage `json:"scripts"`
			}
			_ = json.Unmarshal(data, &pkg)
			for script, text := range pkg.Scripts {
				p.text[script] = string(text)
			}
		} else {
			p.readMakefile(string(data))
		}
		runs[path.Dir(file)] = append(runs[path.Dir(file)], p.words(calledNames(asked))...)
	}
	return runs
}

// parts is a file's targets or scripts, and a Makefile's variables: the text of
// each, and the targets it needs first. The part "" always counts.
type parts struct {
	text  map[string]string
	needs map[string][]string
}

func (p parts) readMakefile(text string) {
	var targets []string // whose recipe the lines are
	for _, line := range wholeLines(text) {
		first, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch {
		case strings.HasPrefix(line, "\t"):
			for _, t := range targets {
				p.text[t] += line + "\n"
			}
			continue
		case first == "" || strings.HasPrefix(first, "#"):
			continue
		case first == "include", first == "-include", first == "sinclude":
			p.text[""] += rest + "\n"
			continue
		}
		if m := makeVarRE.FindStringSubmatch(line); m != nil {
			p.text[m[1]] += m[2] + "\n"
			continue
		}
		names, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue // "ifdef" and the like: a recipe goes on after one
		}
		needs, recipe, _ := strings.Cut(strings.TrimLeft(rest, ":"), ";")
		targets = strings.Fields(names)
		for _, t := range targets {
			p.text[t] += recipe + "\n"
			p.needs[t] = append(p.needs[t], strings.Fields(needs)...)
		}
	}
}

// words is the words of every part that a check runs: the parts asked names,
// those named like a check or an install's own, and what each of them needs,
// calls or takes a value from.
func (p parts) words(asked []string) []string {
	var next, out []string
	for name := range p.text {
		like := func(w string) bool { return strings.Contains(strings.ToLower(name), w) }
		if name == "" || slices.Contains(asked, name) || slices.Contains(installHooks, name) || slices.ContainsFunc(checkWords, like) {
			next = append(next, name)
		}
	}
	seen := map[string]bool{}
	for len(next) > 0 {
		name := next[0]
		next = next[1:]
		text, ok := p.text[name]
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, commandWords(text)...)
		next = append(append(next, p.needs[name]...), calledNames(text)...)
		for _, m := range makeRefRE.FindAllStringSubmatch(text, -1) {
			next = append(next, m[1])
		}
	}
	return out
}

// calledNames is the targets and scripts that the commands in text call.
func calledNames(text string) []string {
	var out []string
	for _, m := range callRE.FindAllStringSubmatch(text, -1) {
		out = append(out, strings.Fields(m[1])...)
	}
	return out
}

// commandWords is the words of the commands in text, without the commands that
// only look at a file, and with a Makefile's variables cut out:
// "$(CURDIR)/a.sh" is "/a.sh". A folder that a command runs ends in a "/".
func commandWords(text string) []string {
	text = makeRefRE.ReplaceAllString(text, "")
	for _, m := range runDirRE.FindAllStringSubmatch(text, -1) {
		text += "\n" + m[1] + "/"
	}
	text = lookRE.ReplaceAllStringFunc(text, func(look string) string {
		if strings.ContainsAny(strings.TrimLeft(look, "(\n;&| \t@!-"), "(`") {
			return look // it runs another command for its words
		}
		return "\n"
	})
	words := strings.FieldsFunc(text, func(c rune) bool { return strings.ContainsRune(" \t\r\n`'\"\\,;()[]{}&|<>=@", c) })
	for _, m := range intoRE.FindAllStringSubmatch(text, -1) {
		for _, w := range slices.Clone(words) {
			if !strings.Contains(w, "/") && path.Ext(w) != "" {
				words = append(words, path.Join(m[1], w)) // "cd web && sh t.sh"
			}
		}
	}
	return words
}

// name reports whether a check names file. A word with a folder in it can be
// from another folder than the command's, as in "cd web && ./t.sh", and can
// leave out the ending, as in "node scripts/run".
func (runs checkRuns) name(file string) bool {
	if slices.Contains(textExts, strings.ToLower(path.Ext(file))) {
		return false
	}
	for folder, words := range runs {
		rel := file
		if folder != "." {
			var ok bool
			if rel, ok = strings.CutPrefix(file, folder+"/"); !ok {
				continue
			}
		}
		for _, w := range words {
			bare := strings.TrimPrefix(path.Clean("/"+w), "/") // also without a leading ../
			if bare == "" || strings.HasPrefix(w, "-") {
				continue
			}
			if rel == bare {
				return true
			}
			if strings.HasSuffix(w, "/") && strings.Contains("/"+rel, "/"+bare+"/") {
				return true
			}
			if ok, _ := path.Match(bare, rel); ok && slices.Contains(shellExts, path.Ext(bare)) {
				return true // "scripts/*.sh"
			}
			if !strings.Contains(w, "/") {
				continue
			}
			if strings.HasSuffix("/"+rel, "/"+bare) || path.Ext(bare) == "" && strings.HasSuffix("/"+strings.TrimSuffix(rel, path.Ext(rel)), "/"+bare) {
				return true
			}
		}
	}
	return false
}

// readBlobs is the content of each of names, "<commit or tree>:<path>", that
// is a file in the repository at dir.
func readBlobs(ctx context.Context, dir string, names []string) map[string][]byte {
	names = slices.DeleteFunc(names, func(n string) bool { return strings.Contains(n, "\n") })
	out, err := gitIn(ctx, dir, safeGit, strings.Join(names, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return nil
	}
	blobs := map[string][]byte{}
	for _, name := range names {
		head, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			break
		}
		out = rest
		f := strings.Fields(string(head)) // id, type, size; or "<name> missing"
		if len(f) != 3 || f[1] != "blob" && f[1] != "tree" {
			continue
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size+1 > len(out) {
			break
		}
		if f[1] == "blob" {
			blobs[name] = out[:size]
		}
		out = out[size+1:]
	}
	return blobs
}

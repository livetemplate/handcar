package execrun

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// scopeRule is the rule of the card that says the work left the plan's files.
const scopeRule = "outside the plan"

// scopeAlt is the card's other choice.
const scopeAlt = "split the rest into a follow-up"

// scopeShare is how much of the change may sit in files the plan does not
// name before the reviewer is asked: a check often forces a small fix
// elsewhere, so any one such file is not a reason to stop.
const scopeShare = 5 // one fifth of the changed lines

// scopeFloor is the fewest lines outside the plan that are worth a question:
// a fifth of a ten-line change is two lines.
const scopeFloor = 10

// planPathRE finds what a plan names as a file or a folder: a word with a
// slash or a dot in it, with no spaces. The plan's prose has such words too
// (a version, a URL); they match no changed file, so they cost nothing.
var planPathRE = regexp.MustCompile("[A-Za-z0-9_.@~+-]*(?:/[A-Za-z0-9_./@~+*-]*|\\.[A-Za-z0-9_./@~+*-]*[A-Za-z0-9_/*])")

// testOfRE takes the test marker off a file name, so a named file's test
// counts as named: login_test.go, login.test.ts, login.spec.ts, test_login.py.
var testOfRE = regexp.MustCompile(`(_test|\.test|\.spec)(\.[A-Za-z0-9]+)$`)

// planNames reports whether plan names file: by its path, by a folder above
// it, by a pattern, or as the file its test is for.
func planNames(names []string, file string) bool {
	subject := testOfRE.ReplaceAllString(file, "$2")
	if b := path.Base(subject); strings.HasPrefix(b, "test_") {
		subject = path.Join(path.Dir(subject), strings.TrimPrefix(b, "test_"))
	}
	for _, n := range names {
		n = strings.TrimPrefix(n, "./")
		dir := strings.TrimSuffix(strings.TrimSuffix(n, "*"), "/")
		switch {
		case n == file || n == subject:
			return true
		case dir != "" && dir != n && strings.HasPrefix(file, dir+"/"):
			return true // a folder, written with a slash or a star at its end
		case strings.Contains(n, "/") && (strings.HasSuffix(file, "/"+n) || strings.HasSuffix(subject, "/"+n)):
			return true // named from a folder inside the repository
		case strings.Contains(n, "*"):
			if ok, _ := path.Match(n, file); ok {
				return true
			}
		}
	}
	return false
}

// planPaths is what plan names as files and folders. It is taken from the
// plan as the reviewer approved it and kept in the run: the plan's file can
// change later, and the agent can write it.
func planPaths(plan string) []string {
	names := planPathRE.FindAllString(plan, -1)
	slices.Sort(names)
	return slices.Compact(names)
}

// outsidePlan is the card that asks, once, whether work outside the plan's
// files stays in this change. It is made when more than a fifth of the
// changed lines, and at least scopeFloor of them, are in files the approved
// plan does not name; when a binary file is; or when the plan names files and
// the work changes none of them. New files and tests do not stop the run on
// their own, since a plan seldom names each: when only they make the card, it
// is listed.
// Nil otherwise, and when the approved plan names no file or folder that
// exists in the work.
func (d Deps) outsidePlan(ctx context.Context, r *Run, tree string) []BriefCard {
	// Only what is a path here counts as named: prose has words with a dot too.
	var names []string
	for _, n := range r.PlanPaths {
		if strings.Contains(n, "*") {
			names = append(names, n)
		} else if _, err := os.Stat(filepath.Join(r.Worktree, filepath.FromSlash(n))); err == nil {
			names = append(names, n)
		}
	}
	if names == nil {
		return nil
	}
	out, err := gitRaw(ctx, r.Worktree, nil, "-c", "core.quotePath=false", "diff", "--numstat", "-z", "--no-renames", r.from(), tree)
	if err != nil {
		return nil
	}
	changes, err := changedBlobs(ctx, r.Worktree, r.from(), tree)
	if err != nil {
		return nil
	}
	added := map[string]bool{}
	for _, c := range changes {
		added[c.path] = zeroBlob(c.old)
	}
	type outside struct {
		file  string
		lines int
	}
	var left []outside
	total, named := 0, 0
	var all, old struct { // old: in files that were there, and are no tests
		lines  int
		binary bool
	}
	for _, rec := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			continue
		}
		plus, _ := strconv.Atoi(f[0])
		minus, _ := strconv.Atoi(f[1])
		n := plus + minus
		total += n
		if planNames(names, f[2]) {
			named++
			continue
		}
		// git counts no lines for a binary file, so its size cannot be weighed.
		binary := f[0] == "-"
		all.lines, all.binary = all.lines+n, all.binary || binary
		if !added[f[2]] && leftOut(r.repoPath(f[2]), nil) != kindTest {
			old.lines, old.binary = old.lines+n, old.binary || binary
		}
		left = append(left, outside{f[2], n})
	}
	much := func(lines int, binary bool) bool {
		return binary || (lines >= scopeFloor && (named == 0 || lines*scopeShare > total))
	}
	if !much(all.lines, all.binary) {
		return nil
	}
	level, of := review.LevelHigh, scopeRule
	if !much(old.lines, old.binary) {
		// Another card, about these files: a yes to it is none to the high one,
		// nor to a file that comes later.
		level, of = review.LevelMedium, scopeRule+" (new files)"
		for _, o := range left {
			of += "\x00" + o.file
		}
	}
	sort.SliceStable(left, func(i, j int) bool { return left[i].lines > left[j].lines })
	lines := make([]string, 0, len(left))
	for i, o := range left {
		if i == 8 {
			lines = append(lines, fmt.Sprintf("• and %d more", len(left)-i))
			break
		}
		lines = append(lines, fmt.Sprintf("• %s (%d)", o.file, o.lines))
	}
	// It is about no one file: briefCards shows it on a changed one.
	return []BriefCard{{Rule: scopeRule, Level: level, Alt: scopeAlt, Of: of,
		Text: fmt.Sprintf("%d of the %d changed lines are in files the plan does not name.\n%s", all.lines, total, strings.Join(lines, "\n"))}}
}

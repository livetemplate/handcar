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
// the work changes none of them.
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
	type outside struct {
		file  string
		lines int
	}
	var left []outside
	total, away, named, binary := 0, 0, 0, false
	for _, rec := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			continue
		}
		added, _ := strconv.Atoi(f[0])
		removed, _ := strconv.Atoi(f[1])
		n := added + removed
		total += n
		if planNames(names, f[2]) {
			named++
			continue
		}
		// git counts no lines for a binary file, so its size cannot be weighed.
		binary = binary || f[0] == "-"
		away += n
		left = append(left, outside{f[2], n})
	}
	if len(left) == 0 || (!binary && away < scopeFloor) || (named > 0 && !binary && away*scopeShare <= total) {
		return nil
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
	return []BriefCard{{Rule: scopeRule, Level: review.LevelHigh, Alt: scopeAlt, Of: scopeRule,
		Text: fmt.Sprintf("%d of the %d changed lines are in files the plan does not name.\n%s", away, total, strings.Join(lines, "\n"))}}
}

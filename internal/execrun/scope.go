package execrun

import (
	"context"
	"fmt"
	"os"
	"path"
	"regexp"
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

// planPathRE finds what a plan names as a file or a folder: a word with a
// slash or a dot in it, with no spaces. The plan's prose has such words too
// (a version, a URL); they match no changed file, so they cost nothing.
var planPathRE = regexp.MustCompile("[A-Za-z0-9_.@~+-]*[/.](?:[A-Za-z0-9_./@~+*-]*[A-Za-z0-9_/*])?")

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

// outsidePlan is the card that asks, once, whether work outside the plan's
// files stays in this change. It is made when more than a fifth of the
// changed lines are in files the plan does not name; nil otherwise, and for a
// run with no plan or a plan that names no file of the change.
func (d Deps) outsidePlan(ctx context.Context, r *Run, tree string) []BriefCard {
	plan, err := os.ReadFile(d.path(r, planFile))
	if err != nil || len(plan) == 0 {
		return nil
	}
	out, err := gitRaw(ctx, r.Worktree, nil, "-c", "core.quotePath=false", "diff", "--numstat", "-z", "--no-renames", r.from(), tree)
	if err != nil {
		return nil
	}
	names := planPathRE.FindAllString(string(plan), -1)
	type outside struct {
		file  string
		lines int
	}
	var left []outside
	total, away, named := 0, 0, 0
	for _, rec := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			continue
		}
		added, _ := strconv.Atoi(f[0]) // "-" for a binary file: counted as none
		removed, _ := strconv.Atoi(f[1])
		n := added + removed
		total += n
		if planNames(names, f[2]) {
			named++
			continue
		}
		away += n
		left = append(left, outside{f[2], n})
	}
	if named == 0 || away*scopeShare <= total {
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
	return []BriefCard{{Rule: scopeRule, Level: review.LevelHigh, File: left[0].file, Alt: scopeAlt, Of: scopeRule,
		Text: fmt.Sprintf("%d of the %d changed lines are in files the plan does not name.\n%s", away, total, strings.Join(lines, "\n"))}}
}

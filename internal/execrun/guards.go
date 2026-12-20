package execrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/review"
)

// A plan's "## Guards" section says, for each promise the plan makes about
// safety, what enforces it: a test, a file, a command, exec itself, or the
// agent. exec checks the section, so a promise that rests on the agent's good
// behaviour is shown as that, and a test the plan names is one that exists, or
// one the work adds.

// Guard is one row of the section.
type Guard struct{ Promise, By string }

var (
	backticked = regexp.MustCompile("`([^`]+)`")
	byExec     = regexp.MustCompile(`\b(exec|handcar)\b`)
)

// planGuards reads the section's table rows, under their header.
func planGuards(plan string) []Guard {
	var out []Guard
	for _, c := range planTable(plan, "Guards") {
		if len(c) >= 2 {
			out = append(out, Guard{Promise: c[0], By: c[1]})
		}
	}
	return out
}

// toAgent reports whether the row leaves its promise to the agent.
func (g Guard) toAgent() bool { return strings.Contains(strings.ToLower(g.By), "the agent") }

// adds reports whether the row names something the work adds.
func (g Guard) adds() bool { return strings.HasPrefix(strings.ToLower(g.By), "new ") }

// names is the tests and files that enforce the row, commands left out: the
// reviewer reads a command, and the goal's checks run commands.
func (g Guard) names() []string {
	var out []string
	for _, m := range backticked.FindAllStringSubmatch(g.By, -1) {
		if !g.toAgent() && !strings.Contains(m[1], " ") {
			out = append(out, m[1])
		}
	}
	return out
}

// guardsCheck sorts the rows: the problems to send the plan back with, and the
// promises left to the agent. have is the names that are in the code.
func guardsCheck(rows []Guard, have map[string]bool) (problems, agent []string) {
	for _, g := range rows {
		switch {
		case g.toAgent():
			agent = append(agent, g.Promise)
		case !backticked.MatchString(g.By) && !byExec.MatchString(strings.ToLower(g.By)):
			problems = append(problems, "Say what enforces \""+g.Promise+"\" in the Guards table: a test or a file in backticks (with \"new\" before one the work adds), a command in backticks, exec, or the agent.")
		case !g.adds():
			for _, name := range g.names() {
				if !have[name] {
					problems = append(problems, "`"+name+"` in the Guards table is not in the code. If the work adds it, write \"new\" before it.")
				}
			}
		}
	}
	return problems, agent
}

// inCode is which of names are in the code in dirs: a path that exists, or
// a word git finds in a file it does not ignore, committed or not (the work is
// not committed until after the code review). One git grep per folder.
func inCode(ctx context.Context, dirs, names []string) map[string]bool {
	found := map[string]bool{}
	if len(names) == 0 {
		return found
	}
	args := []string{"grep", "-o", "-h", "-I", "--untracked", "-w", "-F"}
	for _, n := range names {
		args = append(args, "-e", n)
	}
	for _, dir := range dirs {
		for _, n := range names {
			if strings.ContainsAny(n, "/.") {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(n))); err == nil {
					found[n] = true
				}
			}
		}
		out, _ := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
		for _, line := range strings.Split(string(out), "\n") {
			found[line] = true
		}
	}
	return found
}

// guardDirs is where a plan's names are looked up: the run's worktrees, or
// before it has them, the checkouts the plan lists.
func guardDirs(r *Run, plan string) []string {
	if r.Workspace != "" && r.Dir() == "" {
		var dirs []string
		for _, n := range planRepositories(plan) {
			dirs = append(dirs, filepath.Join(r.Workspace, n))
		}
		return dirs
	}
	return worktrees(r)
}

func worktrees(r *Run) []string {
	var dirs []string
	for _, st := range r.Repos() {
		if st.Worktree != "" {
			dirs = append(dirs, st.Worktree)
		}
	}
	return dirs
}

// planProblems is what sends a drafted plan back: what the reviewer's checks
// find, then its Guards section. The promises left to the agent are kept for
// the review.
func (d Deps) planProblems(ctx context.Context, r *Run, plan string) []string {
	if found := d.checkDraft(r, planFile, planFile, plan); found != nil {
		return found
	}
	if _, problems := planChoices(plan); problems != nil {
		return problems
	}
	rows := planGuards(plan)
	problems, agent := guardsCheck(rows, namedInCode(ctx, guardDirs(r, plan), rows))
	r.AgentGuards = agent
	return r.sendBackOnce("plan.md: Guards", problems)
}

// keepGuards keeps plan's table as the one the reviewer approved.
func (r *Run) keepGuards(plan string) { r.Guards, r.PlannedGuards = planGuards(plan), nil }

// promised is the approved plan's rows that a test or a file enforces.
func (r *Run) promised() []Guard {
	out := slices.DeleteFunc(slices.Clone(r.Guards), func(g Guard) bool { return g.names() == nil })
	for _, n := range r.PlannedGuards { // it has only the names
		out = append(out, Guard{By: "new `" + n + "`"})
	}
	return out
}

// namedInCode is which names of rows are in the code in dirs.
func namedInCode(ctx context.Context, dirs []string, rows ...[]Guard) map[string]bool {
	var names []string
	for _, g := range slices.Concat(rows...) {
		names = append(names, g.names()...)
	}
	slices.Sort(names)
	return inCode(ctx, dirs, slices.Compact(names))
}

// missing is the row's names that are not in have.
func (g Guard) missing(have map[string]bool) []string {
	return slices.DeleteFunc(g.names(), func(n string) bool { return have[n] })
}

// missingPlanned is each name in the table of plan, as it is now, that is not
// in the code. The agent can correct a wrong name there: droppedPromises
// compares the table with the approved one, and shows what changed. A run from
// before the cards has nothing to show that, so it is held to the names the
// reviewer approved.
func missingPlanned(ctx context.Context, r *Run, plan string) []string {
	rows := planGuards(plan)
	if !r.M4 {
		rows = r.promised()
	}
	have := namedInCode(ctx, worktrees(r), rows)
	var out []string
	for _, g := range rows {
		out = append(out, g.missing(have)...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

const (
	droppedRule   = "Promise dropped"
	correctedRule = "Promise checked another way"

	promiseOf = "promise:" // opens the Of of a card about a promise
)

// promise names the promise c is about, whatever it has lost, or "".
func (c BriefCard) promise() string {
	if !strings.HasPrefix(c.Of, promiseOf) {
		return ""
	}
	return c.Of[:strings.LastIndex(c.Of, ":")]
}

// droppedPromises is a card for each promise of the approved plan whose test
// or file is not in the code. If plan gives another for it that is in the
// code, the card is an entry in the list of what was decided. If not, the
// promise has lost what enforced it, and the reviewer is asked.
func droppedPromises(ctx context.Context, r *Run, plan string) []BriefCard {
	promised := r.promised()
	if len(promised) == 0 {
		return nil
	}
	rows := planGuards(plan)
	have := namedInCode(ctx, worktrees(r), promised, rows)
	quoted := func(names []string) string { return "`" + strings.Join(names, "`, `") + "`" }
	var cards []BriefCard
	for _, p := range promised {
		gone := p.missing(have)
		if len(gone) == 0 {
			continue
		}
		i := slices.IndexFunc(rows, func(g Guard) bool { return p.Promise != "" && g.Promise == p.Promise })
		now := ""
		if i >= 0 {
			now = rows[i].By
		}
		// Of: its id is the promise's, whatever file the card is shown on, and
		// what it has lost: an answer covers that loss, not a later one.
		c := BriefCard{Rule: droppedRule, Level: review.LevelHigh,
			Of: promiseOf + hashBytes([]byte(p.Promise+"\x00"+p.By)) + ":" + hashBytes([]byte(strings.Join(gone, "\x00")+"\x00\x00"+now))}
		switch {
		case p.Promise == "":
			c.Text = "The plan you approved names " + quoted(gone) + ". It is not in the code."
		case i >= 0 && rows[i].names() != nil && len(rows[i].missing(have)) == 0:
			c.Rule, c.Level = correctedRule, review.LevelMedium
			c.Text = p.Promise + ": " + quoted(rows[i].names()) + " checks it, not " + quoted(gone) + "."
		case i >= 0:
			c.Text = "The plan you approved promised: " + p.Promise + ". " + quoted(gone) + " was to check it and is not in the code. The plan now says: " + rows[i].By + "."
		default:
			c.Text = "The plan you approved promised: " + p.Promise + ". " + quoted(gone) + " was to check it and is not in the code. The plan no longer holds that promise."
		}
		cards = append(cards, c)
	}
	return cards
}

// upToAgent is the promises the plan leaves to the agent, for the banner:
// empty when there are none.
func (r *Run) upToAgent() string {
	if len(r.AgentGuards) == 0 {
		return ""
	}
	var spans []string
	for _, g := range r.AgentGuards {
		spans = append(spans, inertSpan(g)) // the agent wrote these
	}
	return " **Up to the agent**, with nothing to enforce it: " + strings.Join(spans, "; ") + "."
}

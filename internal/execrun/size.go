package execrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/livetemplate/handcar/internal/library"
)

// The size of a run. A small change gets its own branch, checks and pull
// request like any other, with no goal or plan page: handcar writes the goal
// from the task. Whether a task is small is settled twice. Before the work,
// the agent reads the task and the code and states facts, and handcar holds
// them against the limits below. After it, handcar counts the finished change
// against the same limits (measure.go).

const (
	// SizeSmall and SizeLarge are Run.Size; an empty size is large.
	SizeSmall = "small"
	SizeLarge = "large"
	// sizeByHandcar and sizeByUser are Run.SizeBy. handcar never changes a
	// size the user set.
	sizeByHandcar = "handcar"
	sizeByUser    = "user"

	// The most that counts as small, for the agent's estimate and for the
	// finished change alike.
	smallFixes = 2
	smallFiles = 5
	smallLines = 300
	// smallLeftOut is the most changed lines of tests and docs, which are left
	// out of the count of code.
	smallLeftOut = 1000

	sizeFile = "size.json"
	// sizeCommands is the SentBack key of the command rule; sizeFile is the
	// one of a file that cannot be used.
	sizeCommands = sizeFile + ": commands"

	// noMust is the goal's "Must stay true" line when the task names none.
	noMust = "Nothing outside this task changes."
)

// ValidSize says whether v is a size the user can set.
func ValidSize(v string) bool { return v == SizeSmall || v == SizeLarge }

// small reports whether r is a small change.
func (r *Run) small() bool { return r.Size == SizeSmall }

// SizeText says how big the change of r is, who set that and why, for the
// run's page. It is "" for a run that nobody sized.
func (r *Run) SizeText() string {
	if r.Size == "" {
		return ""
	}
	who, why := "sized by handcar", r.SizeWhy
	if r.SizeBy == sizeByUser {
		who = "as you said"
		if !r.small() {
			why = "" // their word is the whole reason
		}
	}
	text := upperFirst(r.Size) + " change, " + who
	if why = strings.TrimRight(why, "."); why != "" {
		text += ": " + why
	}
	text += "."
	if r.small() {
		if over := r.overText(); over != "" {
			text += " " + over
		}
		if r.AskNothing {
			text += " You asked for no question before the merge."
		}
	}
	return text
}

// touchWords is what each value of the size file's "touches" says about the
// task. Any of them makes it large.
var touchWords = map[string]string{
	"user":       "it changes what a user can do",
	"api":        "it changes a public API",
	"data":       "it changes stored data",
	"security":   "it touches security",
	"dependency": "it adds or changes a dependency",
}

// sizeFacts is the size file as the agent writes it. A fact it left out is
// nil, which is not the same as zero or false.
type sizeFacts struct {
	Repository string    `json:"repository"`
	Fixes      *int      `json:"fixes"`
	CodeFiles  *int      `json:"code_files"`
	CodeLines  *int      `json:"code_lines"`
	Touches    *[]string `json:"touches"`
	DesignOpen *bool     `json:"design_open"`
	Unsure     *bool     `json:"unsure"`
	Why        string    `json:"why"`
	Done       []string  `json:"done"`
	Must       []string  `json:"must"`
}

// missing is what is wrong with the facts themselves: one left out, or one
// that says nothing.
func (f sizeFacts) missing() []string {
	var out []string
	for _, n := range []struct {
		name  string
		value *int
		least int
	}{{"fixes", f.Fixes, 1}, {"code_files", f.CodeFiles, 0}, {"code_lines", f.CodeLines, 0}} {
		if n.value == nil || *n.value < n.least {
			out = append(out, fmt.Sprintf("%q must be a number, and at least %d.", n.name, n.least))
		}
	}
	if f.Touches == nil {
		out = append(out, `"touches" is missing. Write [] when the task touches none of them.`)
	} else {
		for _, v := range *f.Touches {
			if touchWords[v] == "" {
				out = append(out, fmt.Sprintf("%q is not one of the values of \"touches\".", v))
			}
		}
	}
	if f.DesignOpen == nil {
		out = append(out, `"design_open" must be true or false.`)
	}
	if f.Unsure == nil {
		out = append(out, `"unsure" must be true or false.`)
	}
	return out
}

// tooBig is each reason the facts make the task large. Call it on facts with
// nothing missing.
func (f sizeFacts) tooBig() []string {
	var out []string
	if *f.Unsure {
		out = append(out, "the agent is not sure that it is small")
	}
	if *f.DesignOpen {
		out = append(out, "its design is still open")
	}
	for _, v := range *f.Touches {
		out = append(out, touchWords[v])
	}
	return append(out, overLimits(*f.Fixes, *f.CodeFiles, *f.CodeLines)...)
}

// overLimits is each limit a change is past. fixes is 0 for a finished
// change, where nothing counts them.
func overLimits(fixes, files, lines int) []string {
	var out []string
	for _, n := range []struct {
		have, most int
		what       string
	}{{fixes, smallFixes, "fixes"}, {files, smallFiles, "code files"}, {lines, smallLines, "lines of code"}} {
		if n.have > n.most {
			out = append(out, fmt.Sprintf("it has %d %s, and small is at most %d", n.have, n.what, n.most))
		}
	}
	return out
}

// counted is "1 fix" or "2 fixes".
func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// estimate is the agent's own numbers, for the user; "" when one is missing,
// as it can be when the user set the size.
func (f sizeFacts) estimate() string {
	if f.Fixes == nil || f.CodeFiles == nil || f.CodeLines == nil {
		return ""
	}
	return fmt.Sprintf("%s, about %s in %s", counted(*f.Fixes, "fix", "fixes"), counted(*f.CodeLines, "line", "lines"), counted(*f.CodeFiles, "code file", "code files"))
}

// goal is the goal handcar writes from the facts. Each item is one line of
// it: a line break in one would let the task's own text start a part.
func (f sizeFacts) goal() Goal {
	var b strings.Builder
	part := func(head string, items []string) {
		b.WriteString("## " + head + "\n")
		for _, it := range items {
			b.WriteString("- " + it + "\n")
		}
	}
	part(headDone, oneLiners(f.Done))
	must := oneLiners(f.Must)
	if must == nil {
		must = []string{noMust}
	}
	b.WriteString("\n")
	part(headMust, must)
	return ParseGoal(b.String()).WithStop(DefaultTurns)
}

// oneLiners is items each on one line, with the empty ones left out.
func oneLiners(items []string) []string {
	var out []string
	for _, it := range items {
		if it = strings.Join(strings.Fields(it), " "); it != "" {
			out = append(out, it)
		}
	}
	return out
}

// needsSize reports whether the run is sized before anything is drafted. A
// run the user called large, or started with its own plan, with none, or with
// work of its own, keeps the route it always had.
func (r *Run) needsSize() bool {
	if r.Size == SizeSmall {
		return true
	}
	return r.Size == "" && !r.NoPlan && r.SeedPlan == "" && r.Adopt == ""
}

// firstDraft is the first stage of a large run.
func (r *Run) firstDraft() Stage {
	if r.PlanFirst {
		return StagePlanDraft
	}
	return StageGoalDraft
}

// notSmall is why r cannot be a small change whatever the task is, or "". A
// small change is one pull request that handcar opens, watches and merges.
func (d Deps) notSmall(ctx context.Context, r *Run) (string, error) {
	switch {
	case r.multi():
		return "it changes more than one repository", nil
	case r.NoWatch:
		return "the run ends at the open pull request, so it has no merge to ask about", nil
	case !r.goesOn():
		return "the work is reviewed before each push", nil
	}
	if r.Repo != "" && (r.Workspace == "" || r.Dir() != "") {
		if why := d.notSent(ctx, r); why != "" {
			return why, nil
		}
	}
	if r.Adopt != "" && !r.committed() { // else the commits are the run's
		a, err := FindAdoptable(ctx, r.Adopt)
		if err != nil {
			return "", err
		}
		own, err := a.HasCommits(ctx)
		if err != nil {
			return "", err
		}
		if own {
			return "the branch it takes over already has commits of its own", nil
		}
	}
	return "", nil
}

// notSent is why the repository r is on cannot have a small change, or "".
func (d Deps) notSent(ctx context.Context, r *Run) string {
	if d.sendWay(ctx, r) != sendGitHub {
		return "handcar does not open the pull request in this repository"
	}
	return ""
}

// size settles whether the run is small. The agent states the facts, and
// handcar decides from them; when the user set the size, only the goal is
// taken from the file.
func (d Deps) size(ctx context.Context, r *Run) (Stage, error) {
	if r.Size == SizeLarge {
		return r.firstDraft(), nil
	}
	why, err := d.notSmall(ctx, r)
	if err != nil {
		return "", err
	}
	if why != "" {
		return d.cannotBeSmall(r, why)
	}
	file := d.path(r, sizeFile)
	names := []string{filepath.Base(r.Repo)}
	if r.Workspace != "" && r.Dir() == "" {
		names = Repositories(r.Workspace)
	}
	if !r.Handed && r.Redos == 0 {
		_ = os.Remove(file) // from an earlier sizing: it is not an answer to this one
	}
	t := Task{Kind: TaskDraft, Output: file, Text: prompt("size", map[string]any{
		"InputPath": d.path(r, inputFile), "Dir": r.readDir(), "Output": file, "Repos": strings.Join(names, ", "),
		"Forced": r.SizeBy == sizeByUser, "Fixes": smallFixes, "Files": smallFiles, "Lines": smallLines})}
	if err := d.do(ctx, r, t); err != nil {
		return "", err
	}
	facts, bad := readSize(file)
	if r.SizeBy != sizeByUser && bad == nil {
		bad = facts.missing()
	}
	var repo string
	if bad == nil {
		var two bool
		repo, two, bad = r.sizeRepo(facts.Repository, names)
		big := []string(nil)
		if r.SizeBy != sizeByUser {
			big = facts.tooBig()
		}
		switch {
		case two:
			return d.cannotBeSmall(r, "it changes more than one repository")
		case repo == "" && bad == nil:
			return d.cannotBeSmall(r, "the agent names no repository for it")
		case bad == nil && big != nil:
			return d.cannotBeSmall(r, strings.Join(big, "; "))
		}
	}
	var g Goal
	if bad == nil {
		if g = facts.goal(); len(g.Done) == 0 {
			bad = []string{`"done" has no line. Say what is true when the work is finished.`}
		} else {
			bad = goalProblems(g.Text)
		}
	}
	if bad != nil {
		if back := r.sendBackOnce(sizeFile, bad); back != nil {
			return again(r, back...)
		}
		delete(r.Findings, sizeFile) // no page shows this file
		if r.SizeBy == sizeByUser {
			// The change can be small: only the file is wrong. A resume starts
			// the sizing anew.
			r.sizeSettled()
			r.Redos, r.Handed = 0, false
			return "", &StopError{Reason: fmt.Sprintf("The agent could not write the size of this task: %s To try again, run `%s`. %s", strings.Join(bad, " "), r.resume, d.planFirst(r))}
		}
		return d.cannotBeSmall(r, "the agent did not size it: "+strings.Join(bad, " "))
	}
	return d.startSmall(ctx, r, repo, facts, g)
}

// readSize is the size file at path, or what is wrong with it.
func readSize(path string) (sizeFacts, []string) {
	var f sizeFacts
	data, err := os.ReadFile(path)
	if err != nil {
		return f, []string{"There is no size file at " + path + "."}
	}
	if err := json.Unmarshal([]byte(unfence(string(data))), &f); err != nil {
		return f, []string{fmt.Sprintf("%s is not the JSON object the task asks for: %v.", path, err)}
	}
	return f, nil
}

// sizeRepo is the folder of the repository the agent named, one of names.
// two says that it named more than one. It is "" with nothing bad when the
// agent named none.
func (r *Run) sizeRepo(name string, names []string) (dir string, two bool, bad []string) {
	name = strings.TrimSuffix(strings.TrimSpace(name), "/")
	one := r.Workspace == "" || r.Dir() != ""
	switch {
	case slices.Contains(names, name):
		if one {
			return r.Repo, false, nil
		}
		return filepath.Join(r.Workspace, name), false, nil
	case strings.ContainsAny(name, ", "):
		return "", true, nil
	case name == "":
		if one && r.SizeBy == sizeByUser {
			return r.Repo, false, nil // there is only one it can be
		}
		return "", false, nil
	}
	return "", false, []string{fmt.Sprintf("%q is not one of the repositories here: %s.", name, strings.Join(names, ", "))}
}

// cannotBeSmall is the way on for a task that is not small. A size handcar
// settles becomes large. One the user set is not changed for them: the run
// stops and says why.
func (d Deps) cannotBeSmall(r *Run, why string) (Stage, error) {
	if r.SizeBy == sizeByUser {
		return "", &StopError{Reason: fmt.Sprintf("You said that this change is small, and it cannot be: %s. %s", strings.TrimRight(why, "."), d.planFirst(r))}
	}
	r.Size, r.SizeBy, r.SizeWhy = SizeLarge, sizeByHandcar, why
	r.sizeSettled()
	fmt.Fprintf(d.Out, "SIZE   large: %s. You approve a goal and plan page first.\n", why)
	d.Store.record(r.ID, Entry{Note: "handcar sized this task as large: " + why + "."})
	return r.firstDraft(), nil
}

// planFirst says how the user gets a plan for a run that stopped while it was
// sized. In a session `exec size` takes the run on; headless it only records.
func (d Deps) planFirst(r *Run) string {
	cmd := fmt.Sprintf("To plan it first, run `%s exec size %s large`", Command, r.ID)
	if !d.session() {
		cmd += ", then `" + r.resume + "`"
	}
	return cmd + "."
}

// sizeSettled forgets what the size file was sent back for, so a later sizing
// of the same run gets its own second try.
func (r *Run) sizeSettled() {
	r.SentBack = slices.DeleteFunc(r.SentBack, func(k string) bool { return k == sizeFile || k == sizeCommands })
}

// startSmall starts the work of a small change in the repository at repo: its
// worktree, and g as its goal, which no person approved.
func (d Deps) startSmall(ctx context.Context, r *Run, repo string, facts sizeFacts, g Goal) (Stage, error) {
	at := *r // looked at first, and taken only when nothing goes back
	at.Repo = repo
	if why := d.notSent(ctx, &at); why != "" {
		return d.cannotBeSmall(r, why)
	}
	base, err := r.baseIn(ctx, repo)
	if err != nil {
		return "", err
	}
	if base == "" {
		return d.cannotBeSmall(r, "the work it takes over is in another repository")
	}
	var s RepoSettings
	if d.Library != "" {
		s = loadRepoSettings(d.Library)[repoKey(ctx, repo)]
	}
	skip, cannot := s.NoChecks, "" // cannot is why the goal's commands do not run
	if checks := g.Checks(); !skip && len(checks) > 0 {
		known := commandsAt(ctx, repo, base)
		var refused []string
		for _, c := range checks {
			if why := known.refuses(c, s.Checks); why != "" {
				cannot += fmt.Sprintf(" It cannot run `%s`: %s.", c, why)
				refused = append(refused, fmt.Sprintf("No person approves this goal, so handcar cannot run `%s`: %s. Copy a check command from the repository's own files, or open the line with no command.", c, why))
			}
		}
		if back := r.sendBackOnce(sizeCommands, refused); back != nil {
			return again(r, back...)
		}
		delete(r.Findings, sizeCommands) // no page shows this file
		skip = refused != nil
	}

	if r.Dir() == "" {
		r.Repo = repo
		take := EnsureWorktree
		if r.Adopt != "" {
			take = adopt
		}
		if err := take(ctx, r); err != nil {
			return "", err
		}
		fmt.Fprintf(d.Out, "REPO   %s   worktree %s\n", filepath.Base(repo), r.Worktree)
	}
	r.Workspace = ""
	r.NoPlan, r.PlanFirst = true, false
	r.Size = SizeSmall
	if r.SizeBy == "" {
		r.SizeBy = sizeByHandcar
	}
	r.SizeWhy = OneLine(facts.Why, 300)
	r.sizeSettled()
	r.freshDrafts()

	// What the goal and plan page would ask stands as it was answered on an
	// earlier run here, and as "no" where nobody has answered: a dev stack is
	// a command, and a ticket's note is read by other people.
	r.SkipChecks, r.Stack, r.Rules = skip, "", s.Rules
	if s.Stack != keptNoStack {
		r.Stack = s.Stack
	}
	d.ticketAsKept(r)
	if err := library.WriteFileAtomic(d.path(r, goalFile), []byte(g.Text), 0o600); err != nil {
		return "", err
	}
	d.saySmall(r, facts, g, cannot)
	if err := d.acceptGoal(ctx, r, g, nil); err != nil {
		return "", err
	}
	d.ticketStep(ctx, r, "", stepStarted, nil)
	return StageBuild, nil
}

// ticketAsKept has the run's ticket kept up to date only as the user said on
// an earlier run here. A small change asks nothing about it: a question there
// would open the merge page.
func (d Deps) ticketAsKept(r *Run) {
	if _, key, ok := d.tracker(r); ok {
		r.KeptTicket = keptSkip
		if d.Library != "" && loadTicketMaps(d.Library)[key][ticketSendKey] == keptSend {
			r.KeptTicket = keptSend
		}
	}
}

// saySmall tells the user what a small run does. In a session the agent passes
// it on. cannot is why the goal's commands do not run, or "".
func (d Deps) saySmall(r *Run, facts sizeFacts, g Goal, cannot string) {
	var parts []string
	if r.SizeBy == sizeByUser {
		parts = append(parts, "as you said")
	}
	if est := facts.estimate(); est != "" {
		parts = append(parts, est)
	}
	head := "small: " + strings.Join(parts, ". ")
	if parts == nil {
		head = "small"
	}
	runs := "no command, so you are asked before the push." + cannot
	if checks := g.Checks(); len(checks) > 0 && !r.SkipChecks {
		runs = strings.Join(checks, "  and  ")
	}
	asks, large := "You are asked here before the merge.", `say "make it large"`
	if !d.session() {
		asks, large = "You are asked on the run's page before the merge.", fmt.Sprintf("run `%s exec size %s large`", Command, r.ID)
	}
	if r.AskNothing {
		asks = "You asked for no question. handcar still asks about a risky change, or one that is over the limits."
	}
	fmt.Fprintf(d.Out, "SIZE   %s. No goal or plan page.\n", head)
	fmt.Fprintf(d.Out, "       Done when: %s\n", strings.Join(g.Done, " "))
	fmt.Fprintf(d.Out, "       handcar runs: %s\n", runs)
	fmt.Fprintf(d.Out, "       %s For a plan first, %s.\n", asks, large)
	who := "handcar sized this task as small: "
	if r.SizeBy == sizeByUser {
		who = "You set this task as small: "
	}
	d.Store.record(r.ID, Entry{Note: who + strings.TrimPrefix(head, "small: ") + ". No goal or plan page."})
}

// baseIn is the commit a run in the repository at repo starts from: what the
// run's worktree was cut from, or will be. It is "" when the run takes over
// work in another repository.
func (r *Run) baseIn(ctx context.Context, repo string) (string, error) {
	if r.Base != "" {
		return r.Base, nil
	}
	if r.Adopt != "" {
		a, err := FindAdoptable(ctx, r.Adopt)
		if err != nil {
			return "", err
		}
		if a.Repo != realPath(repo) {
			return "", nil
		}
		repo = a.Dir
	}
	base, err := git(ctx, repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", &StopError{Reason: fmt.Sprintf("%s has no commit yet, and a run starts from one. Commit the files, then run `%s`.", repo, r.resume), Err: err}
	}
	return base, nil
}

// The command rule. Approving the goal is what lets its commands run, and
// nobody approves the goal of a small change: its text can come from an issue
// that a stranger wrote. So handcar runs a command only when the user let it
// run here before, or when the repository's own files hold it, as committed,
// and it has the form of a check. That form does not prove what a script does.

// checkForms are the forms of a check. A form that ends in a space takes the
// name of a script or a target, which must exist and be named like a check.
var checkForms = []string{
	"go test", "go vet", "go build", "golangci-lint run",
	"cargo test", "cargo check", "cargo clippy", "cargo build",
	"npm test", "npm run ", "pytest", "make ",
}

var (
	// checkWords are what a script or a target of a check is named for, and
	// actWords what no command from a file may hold: it changes a machine or
	// something others use.
	checkWords = []string{"test", "check", "lint", "vet", "build", "e2e"}
	actWords   = []string{"install", "release", "deploy", "publish", "push", "clean"}

	// freeEnv are the variables that may stand before any known command, with
	// a value the repository's files hold.
	freeEnv = []string{"GOWORK", "CGO_ENABLED"}

	shellOperators = ";&|<>$`\n\r"
	// envWordRE is a plain NAME=value word: nothing in it for a shell to read.
	envWordRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=[A-Za-z0-9_./,:@%+=-]*$`)
	nameSepRE = regexp.MustCompile(`[^a-z0-9]+`)
	// lineNoteRE is a comment at the end of a command's line.
	lineNoteRE = regexp.MustCompile(`(^|\s+)#.*$`)
	fenceRE    = regexp.MustCompile("^\\s*(```|~~~)")
)

// knownCommands is what the repository's files hold at the run's base commit.
type knownCommands struct {
	commands map[string]bool // whole commands, with and without their NAME=value words
	words    map[string]bool // every word, to find a NAME=value one
	targets  map[string]bool // the Makefile's
	scripts  map[string]bool // package.json's
}

// commandsAt reads the commands in the repository at repo as of commit base:
// the Makefile's recipe lines, the workflows' run lines, and the code in the
// documents an agent or a person reads first. Never a worktree's files, which
// the agent can write.
func commandsAt(ctx context.Context, repo, base string) knownCommands {
	k := knownCommands{commands: map[string]bool{}, words: map[string]bool{}, targets: map[string]bool{}, scripts: map[string]bool{}}
	read := func(file string) string {
		out, err := gitRaw(ctx, repo, safeGit, "cat-file", "blob", base+":"+file)
		if err != nil {
			return ""
		}
		for _, w := range strings.FieldsFunc(string(out), func(c rune) bool { return strings.ContainsRune(" \t\r\n`'\",;()", c) }) {
			k.words[w] = true
		}
		return string(out)
	}
	add := func(line string) {
		line = strings.TrimSpace(lineNoteRE.ReplaceAllString(line, ""))
		if env, cmd := splitEnv(strings.TrimPrefix(line, "$ ")); cmd != "" {
			k.commands[cmd] = true
			k.commands[withEnv(env, cmd)] = true
		}
	}
	for _, line := range wholeLines(read("Makefile")) {
		if recipe, ok := strings.CutPrefix(line, "\t"); ok {
			add(strings.TrimLeft(strings.TrimSpace(recipe), "@-+"))
			continue
		}
		if names, rest, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(rest, "=") && !strings.ContainsAny(names, "=#") {
			for _, n := range strings.Fields(names) {
				k.targets[n] = true
			}
		}
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if data, err := gitRaw(ctx, repo, safeGit, "cat-file", "blob", base+":package.json"); err == nil {
		_ = json.Unmarshal(data, &pkg)
	}
	for name := range pkg.Scripts {
		k.scripts[name] = true
	}
	list, _ := gitRaw(ctx, repo, safeGit, "ls-tree", "-z", "--name-only", base, ".github/workflows/")
	for _, file := range strings.Split(string(list), "\x00") {
		if ext := path.Ext(file); ext != ".yml" && ext != ".yaml" {
			continue
		}
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(read(file)), &doc); err == nil {
			runLines(&doc, add)
		}
	}
	for _, file := range []string{"CLAUDE.md", "AGENTS.md", "README.md"} {
		fenced := false
		for _, line := range wholeLines(read(file)) {
			switch {
			case fenceRE.MatchString(line):
				fenced = !fenced
			case fenced:
				add(line)
			default:
				for _, m := range backtickRE.FindAllStringSubmatch(line, -1) {
					add(m[1])
				}
			}
		}
	}
	return k
}

// wholeLines is text's lines, with one that a backslash continues joined to
// the next: a part of a command is not a command.
func wholeLines(text string) []string {
	return strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\\\n", " "), "\n")
}

// runLines calls add with each line of every "run" text under n.
func runLines(n *yaml.Node, add func(string)) {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if v := n.Content[i+1]; n.Content[i].Value == "run" && v.Kind == yaml.ScalarNode {
				for _, line := range wholeLines(v.Value) {
					add(line)
				}
			}
		}
	}
	for _, c := range n.Content {
		runLines(c, add)
	}
}

// splitEnv is cmd's leading NAME=value words, and the command after them.
func splitEnv(cmd string) (env []string, rest string) {
	rest = strings.TrimSpace(cmd)
	for {
		word, after, more := strings.Cut(rest, " ")
		if !more || !envWordRE.MatchString(word) {
			return env, rest
		}
		env, rest = append(env, word), strings.TrimSpace(after)
	}
}

// withEnv is splitEnv's opposite, with one space between the words.
func withEnv(env []string, cmd string) string {
	return strings.Join(append(slices.Clone(env), cmd), " ")
}

// refuses is why cmd cannot run for a goal no person approved, or "". kept is
// the commands the user let run in this repository before.
func (k knownCommands) refuses(cmd string, kept []string) string {
	if strings.ContainsAny(cmd, shellOperators) {
		return "it joins commands, or has another shell operator"
	}
	if slices.Contains(kept, cmd) {
		return ""
	}
	env, rest := splitEnv(cmd)
	// A NAME=value word can change what a command runs, as PATH does. So it
	// goes with the command the files have it on, and a harmless one with any.
	if !k.commands[withEnv(env, rest)] {
		for _, w := range env {
			if name, _, _ := strings.Cut(w, "="); !k.words[w] || !slices.Contains(freeEnv, name) {
				return w + " is not on this command in the repository's files"
			}
		}
	}
	if slices.Contains(kept, rest) {
		return ""
	}
	if !k.commands[rest] {
		return "it is not a whole command in the Makefile, the workflows, CLAUDE.md, AGENTS.md or README.md"
	}
	words := strings.Fields(rest)
	for _, w := range words {
		if slices.Contains(actWords, strings.ToLower(strings.TrimLeft(w, "-"))) {
			return "it has the word " + w
		}
	}
	for _, form := range checkForms {
		start := strings.Fields(form)
		if len(words) < len(start) || !slices.Equal(words[:len(start)], start) {
			continue
		}
		args := words[len(start):]
		switch form {
		case "make ":
			// Each word is a target: a flag or a variable can change what runs.
			return namedChecks(args, k.targets, "target")
		case "npm run ":
			return namedChecks(args[:min(len(args), 1)], k.scripts, "script")
		case "npm test":
			return namedChecks([]string{"test"}, k.scripts, "script")
		}
		return ""
	}
	return "it is not one of the check commands handcar knows"
}

// namedChecks is why the scripts or targets called names are not checks the
// repository has, or "".
func namedChecks(names []string, have map[string]bool, what string) string {
	if len(names) == 0 {
		return "it names no " + what
	}
	for _, n := range names {
		if !have[n] {
			return fmt.Sprintf("the repository has no %s %q", what, n)
		}
		words := nameSepRE.Split(strings.ToLower(n), -1)
		has := func(list []string) bool {
			return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(list, w) })
		}
		if has(actWords) || !has(checkWords) {
			return fmt.Sprintf("the %s %q is not named like a check", what, n)
		}
	}
	return ""
}

// recount holds a small run's finished change against the limits. A change
// that is past one becomes large, and the reviewer then sees the code. When
// the user set the size it stays small, and r.SizeGrew says what it became.
// m is that change; it is empty for a run that was not small.
func (d Deps) recount(ctx context.Context, r *Run) (m Measured, err error) {
	if !r.small() {
		return m, nil
	}
	// The cards of the work as it is now: a bot's fix is pushed without them.
	if _, err := d.briefQuestions(ctx, r); err != nil {
		return m, err
	}
	if m, err = d.measure(ctx, r); err != nil {
		return m, err
	}
	over := m.over()
	decisions, err := os.ReadFile(d.path(r, decisionsFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return m, err
	}
	for _, c := range briefDecisions(r, string(decisions)) {
		if why := touchWords[c.Kind]; c.high() && why != "" && !slices.Contains(over, why) {
			over = append(over, why)
		}
	}
	grew := strings.Join(over, "; ")
	note := ""
	switch {
	case grew == "" || grew == r.SizeGrew:
	case r.SizeBy == sizeByUser:
		note = "The finished change is over the limits for small: " + grew + ". It stays small, as you said."
	default:
		note = "The finished change is large: " + grew + ". You review the code."
	}
	r.SizeGrew = grew
	if grew != "" && r.SizeBy != sizeByUser {
		r.Size, r.SizeBy, r.SizeWhy, r.MergeTree = SizeLarge, sizeByHandcar, grew, ""
	}
	if note != "" {
		fmt.Fprintf(d.Out, "SIZE   %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
	}
	return m, nil
}

// grownUnseen is why the code of a run that became large is still to be
// reviewed, or "".
func (r *Run) grownUnseen() string {
	if r.small() {
		return ""
	}
	return r.SizeGrew
}

// codeSeen records that the reviewer approved the code on a page: a change
// that became large is no longer unseen, and a small one's risks are settled.
func (r *Run) codeSeen() {
	if !r.small() {
		r.SizeGrew = ""
		return
	}
	r.settleRisks()
}

// openRisks is each card of a small change that its user must rule on before
// the push: one that stops any run, and a new dependency, a changed check or a
// deleted test, which are otherwise only listed. Call briefQuestions first.
func (r *Run) openRisks() []BriefCard {
	var out []BriefCard
	for _, c := range r.Brief {
		if c.File != "" && !c.informs() && !r.BriefSettled[c.settled()] {
			out = append(out, c)
		}
		for _, e := range c.Entries {
			if (e.Rule == dependencyRule || e.Rule == checkDefRule || e.deletedTest()) && !r.BriefSettled[e.settled()] {
				out = append(out, e)
			}
		}
	}
	return out
}

// settleRisks lets every open risk stand, for the content it was found in.
func (r *Run) settleRisks() {
	for _, c := range r.openRisks() {
		if r.BriefSettled == nil {
			r.BriefSettled = map[string]bool{}
		}
		r.BriefSettled[c.settled()] = true
	}
}

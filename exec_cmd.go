package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/names"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/review"
)

const execUsage = `Usage:
  handcar exec [--agent] [--repo <dir>] [--host <ip>] [--notify <webhook>] [--no-plan] [--no-open] [--no-watch] [--check-timeout <d>] [--max-rounds <n>] [--ask high|medium|all] [--review before-merge|before-push] [--size small|large] [--ask-nothing] <prompt or issue URL>
  handcar exec [--agent] --adopt <dir> [--plan <file>] <prompt or issue URL>   (take over work in progress)
  handcar exec next <run-id>            (an agent: the task it was given is done)
  handcar exec pause <run-id> --reason "…"   (an agent: it cannot go on; the reviewer decides)
  handcar exec ask <run-id> --file <questions.json>   (an agent: it needs the reviewer's choice)
  handcar exec goal <run-id> --file <f> --reason "…"   (an agent: propose a new goal)
  handcar exec answer <run-id> --question <id> --pick "…" --words "…"   (an agent: what the user answered in the chat)
  handcar exec size <run-id> small|large [--ask-nothing]   (change the size while the run works)
  handcar exec stack <run-id> [--for 30m]   (an agent: start the dev or test stack the reviewer chose)
  handcar exec resume [--agent] <run-id>   (also: --resume <run-id>)
  handcar exec list [--json]
  handcar exec abandon <run-id>
  handcar exec detach <run-id>          (go back to one-off work; the worktree, branch and approvals stay)

Takes a task, a prompt or an issue link, to a change sent for review the way
your team sends changes: a GitHub pull request, a pushed branch, or commands
you confirm. The agent works in a worktree of its own, and the run stops where
your judgment is needed. In a folder that is not a git repository, the agent
first asks you whether to make it one.

handcar sizes each task first. A small change (one repository, at most 2 fixes,
5 code files and 300 lines, with nothing new for users) opens no goal or plan
page. --size large plans the task first, and --size small skips the pages.
--ask-nothing, with --size small, also leaves out the question before the
merge. A risky change, or one over the limits, still asks.

With --agent the agent that runs the command does the work: each call prints
one task (a DO line) and the agent runs "handcar exec next <run-id>" when it
is done.

Without it, exec starts Claude Code itself for each task ("claude -p") and
keeps running until the change is sent or the run needs you. It uses the
account Claude Code is signed in with, and has no time or spend limit.
HANDCAR_EXEC_CLAUDE names another claude binary.

One of the goal's check commands may run for an hour; --check-timeout changes
that, also on next and resume.

Each review's link is printed. When the review's address is this machine, exec
also opens it in your browser; --no-open turns that off.

A small change is committed and pushed once its checks pass. You are asked first
only if it is risky, and always before the merge, unless you said --ask-nothing.

A large change is committed and pushed by itself too, once its checks pass, and
opens a ready pull request. The code review opens first only for a decision
marked high, or work no command checked. You see it all at the review before the
merge. With --review before-push, nothing is committed until you allow it at the
code review, and nothing is pushed until you approve a last review of the
commits and the pull request text. A person can merge a ready pull request on
GitHub before you answer.
`

// execSubcommands are the words that name a subcommand of exec.
var execSubcommands = []string{"next", "pause", "ask", "answer", "size", "goal", "stack", "resume", "list", "abandon", "detach", "serve"}

// execAskUsage is the format of the file `exec ask --file` reads. An agent
// in a run looks for it under `exec ask --help`.
const execAskUsage = `
The questions file for "exec ask" is JSON, one to four questions:
  {"steps": [
    {"id": "on-fail", "header": "Failed refresh",
     "prompt": "When a token refresh fails, what should happen?",
     "options": [{"label": "Retry twice", "detail": "Covers brief network drops."},
                 {"label": "Sign out at once", "detail": "Any blip sends the user to sign-in."}],
     "recommended": 0, "multi": false}
  ]}
"recommended" is the index of the option you would pick. "multi" lets the
reviewer pick several. "--file -" reads the file from stdin.
`

// execRuns is where runs are kept: in the per-user library folder, beside the
// running reviews' records (links.go). Package execrun says why.
func execRuns() (execrun.Store, error) {
	lib := library.Dir()
	if lib == "" {
		return execrun.Store{}, errors.New("no per-user folder to keep runs in (set HANDCAR_LIBRARY_DIR)")
	}
	return execrun.Store{Root: filepath.Join(lib, "runs")}, nil
}

// selfCommand is how to call this binary again: its full path. A name alone
// is looked up on PATH at each call, and a run lasts many calls: a dev build
// or another install under that name would then take the run over part way.
func selfCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return names.Command
	}
	return exe
}

// runExec is `handcar exec`.
func runExec(args []string, stdout io.Writer) error {
	// Asked for before the flags are parsed: the prompt is free text, so an
	// unknown dash-word such as -h would otherwise be read as part of it.
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, execUsage)
		return nil
	}
	// The same after a subcommand's word (#375): "ask --help" is a question
	// about ask, never a task called "ask --help".
	if len(args) > 1 && slices.Contains(execSubcommands, args[0]) && onlyFlagsOrOneID(args[1:]) &&
		(slices.Contains(args[1:], "-h") || slices.Contains(args[1:], "--help")) {
		fmt.Fprint(stdout, execUsage)
		if args[0] == "ask" {
			fmt.Fprint(stdout, execAskUsage)
		}
		return nil
	}
	store, err := execRuns()
	if err != nil {
		return err
	}
	// A subcommand is its word followed by nothing a prompt would have, so a
	// prompt may still start with "list" or "abandon".
	if len(args) > 0 && onlyFlagsOrOneID(args[1:]) {
		switch args[0] {
		case "list":
			return execList(store, args[1:], stdout)
		case "abandon":
			return execAbandon(store, args[1:], stdout)
		case "detach":
			return execDetach(store, args[1:], stdout)
		case "resume", "next":
			return execContinue(store, args[0], args[1:], stdout)
		}
	}
	// pause carries free text (its reason), so it is matched on the word alone.
	if len(args) > 1 && args[0] == "pause" && execrun.IsRunID(args[1]) {
		return execPause(store, args[1:], stdout)
	}
	if len(args) > 1 && args[0] == "ask" && execrun.IsRunID(args[1]) {
		return execAsk(store, args[1:], stdout)
	}
	// answer carries free text too: the user's words.
	if len(args) > 1 && args[0] == "answer" && execrun.IsRunID(args[1]) {
		return execAnswer(store, args[1:], stdout)
	}
	if len(args) > 1 && args[0] == "size" && execrun.IsRunID(args[1]) {
		return execSize(store, args[1:], stdout)
	}
	if len(args) == 2 && args[0] == "serve" && execrun.IsRunID(args[1]) {
		return execServe(store, args[1])
	}
	if len(args) > 1 && args[0] == "goal" && execrun.IsRunID(args[1]) {
		return execGoal(store, args[1:], stdout)
	}
	if len(args) > 1 && args[0] == "stack" && execrun.IsRunID(args[1]) {
		return execStack(store, args[1:], stdout)
	}
	// A subcommand's word alone, or followed only by dash-words, is a
	// mistyped subcommand and never a task: it starts no run.
	if len(args) > 0 && slices.Contains(execSubcommands, args[0]) && !slices.ContainsFunc(args[1:], func(a string) bool { return !strings.HasPrefix(a, "-") }) {
		fmt.Fprint(stdout, execUsage)
		return fmt.Errorf("exec %s needs a run id; no run was started", args[0])
	}

	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), execUsage) }
	agent := fs.Bool("agent", false, "run in an agent session: print each task for the calling agent instead of starting one")
	repo := fs.String("repo", "", "the repository to work on (default: the current directory's)")
	resume := fs.String("resume", "", "continue the stopped run with this id (same as `exec resume <id>`)")
	notify := fs.String("notify", "", "webhook to POST to at each stop")
	noPlan := fs.Bool("no-plan", false, "skip the plan review")
	checkLimit := fs.String("check-timeout", "", "how long one of the goal's check commands may run, e.g. 90m or 3h; 0 for no limit (default 1h)")
	maxRounds := fs.String("max-rounds", "", "rounds of fixes on the pull request before the run asks you; 0 for no limit (default 5)")
	noWatch := fs.Bool("no-watch", false, "end the run at the open pull request")
	ask := fs.String("ask", "", "which decisions stop the run for you: high (default: only what changes the product, its data or its design), medium (design choices inside the code too), or all")
	reviewAt := fs.String("review", "", "when you review the work: before-merge (default: the run opens a ready pull request and works its rounds without you, and you review once before the merge) or before-push (also before each push)")
	noOpen := fs.Bool("no-open", false, "do not open a review in this machine's browser")
	host := fs.String("host", "", "address the run's reviews bind on, as for `handcar --host` (default: handcar chooses)")
	adoptDir := fs.String("adopt", "", "take over the work in progress in this folder: a git worktree is used as the run's own, and a checkout's uncommitted changes are copied into the run's worktree")
	size := fs.String("size", "", "how big the change is: large (a goal and plan page first) or small (no page unless something goes wrong); handcar decides when it is not set")
	askNothing := fs.Bool("ask-nothing", false, "with --size small: ask nothing before the merge, unless the change is risky or over the limits")
	planFile := fs.String("plan", "", "start from this plan file instead of drafting one; a handcar review's approval of it is shown")
	if err := parseInterspersedText(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if err := validCheckLimit(*checkLimit); err != nil {
		return err
	}
	if *ask != "" && !execrun.ValidAsk(*ask) {
		return fmt.Errorf("--ask takes high, medium or all, not %q", *ask)
	}
	if *reviewAt != "" && !execrun.ValidReview(*reviewAt) {
		return fmt.Errorf("--review takes before-merge or before-push, not %q", *reviewAt)
	}
	if err := validMaxRounds(*maxRounds); err != nil {
		return err
	}
	if err := validSize(*size, *askNothing, map[string]bool{"--no-plan": *noPlan, "--plan": *planFile != "", "--no-watch": *noWatch, "--review before-push": *reviewAt == execrun.ReviewBeforePush, "--resume": *resume != ""}); err != nil {
		return err
	}
	input := strings.TrimSpace(strings.Join(fs.Args(), " "))
	// One word and a run id is a mistyped subcommand, not a task (#397):
	// "exec status r-76fd" starts no run, wherever the flags are. A prompt such
	// as "status page is slow" has more words, and still starts one.
	if words := strings.Fields(input); len(words) == 2 && execrun.IsRunID(words[1]) && !strings.HasPrefix(words[0], "-") {
		fmt.Fprint(stdout, execUsage)
		return fmt.Errorf("exec %s is not a subcommand; no run was started", words[0])
	}
	switch {
	case *resume != "" && input != "":
		return errors.New("--resume continues an existing run; it takes no prompt")
	case *resume != "":
		return execDrive(store, *resume, stdout, driveMode{agent: *agent, checkLimit: *checkLimit, maxRounds: *maxRounds})
	case input == "":
		fmt.Fprint(os.Stderr, execUsage)
		return errors.New("give a prompt or an issue URL")
	case strings.HasPrefix(input, "-"):
		// A mistyped flag, not a task: do not start a run for it.
		return fmt.Errorf("%q is not a flag of exec; a prompt cannot start with a dash", fs.Arg(0))
	}
	dir := *repo
	if dir == "" {
		dir = "."
	}
	var adopted string
	if *adoptDir != "" {
		a, aerr := execrun.FindAdoptable(context.Background(), *adoptDir)
		if aerr != nil {
			return aerr
		}
		if *size == execrun.SizeSmall {
			if own, herr := a.HasCommits(context.Background()); herr != nil {
				return herr
			} else if own {
				return fmt.Errorf("the branch in %s already has commits of its own, so its work cannot be a small change; no run was started. Leave out --size small", a.Dir)
			}
		}
		adopted, dir = a.Dir, a.Repo
	}
	if *planFile != "" {
		abs, perr := filepath.Abs(*planFile)
		if perr != nil {
			return perr
		}
		if _, perr := os.Stat(abs); perr != nil {
			return fmt.Errorf("--plan: %w", perr)
		}
		*planFile = abs
	}
	// A task can span the repositories beside this one. Which of them it needs
	// is the plan's to say, so a run without a plan stays in one.
	workspace, root, err := execrun.FindWorkspace(context.Background(), dir)
	var none *execrun.NoRepository
	if errors.As(err, &none) {
		// Not a stop: the user decides whether the folder becomes a repository.
		// In a session the agent asks them; headless, nobody can.
		again := shellCommand(append([]string{execrun.Command, "exec"}, args...))
		if !*agent {
			return fmt.Errorf("%s is not a git repository, and a run needs one. Make it one (git init, a .gitignore, a first commit), then run %s. From an agent session, exec asks you first", none.Dir, again)
		}
		fmt.Fprintf(stdout, "NOREPO %s is not a git repository\nDO     make-repository\n", none.Dir)
		for _, line := range strings.Split(execrun.NoRepositoryTask(none.Dir, again), "\n") {
			fmt.Fprintln(stdout, strings.TrimRight("       "+line, " "))
		}
		return nil
	}
	if err != nil {
		return err
	}
	if root != "" {
		if _, herr := exec.Command("git", "-C", root, "rev-parse", "--verify", "-q", "HEAD").Output(); herr != nil {
			return fmt.Errorf("%s has no commit yet; a run starts from one. Commit the files, then run exec again", root)
		}
	}
	if *noPlan || (root != "" && len(execrun.Repositories(workspace)) < 2) {
		if root == "" {
			return fmt.Errorf("%s is not a git repository, and --no-plan has nothing to name one", dir)
		}
		workspace = ""
	}
	r, err := store.Create(root, input, execrun.Options{Workspace: workspace, NoPlan: *noPlan, Notify: *notify, Host: *host, NoOpen: *noOpen, NoWatch: *noWatch, CheckLimit: *checkLimit, MaxRounds: *maxRounds, Adopt: adopted, Plan: *planFile, Ask: *ask, Review: *reviewAt, Size: *size, AskNothing: *askNothing})
	if err != nil {
		return err
	}
	return execDrive(store, r.ID, stdout, driveMode{agent: *agent})
}

// validSize accepts --size and --ask-nothing with the other flags in given,
// or says why they do not go together. Nothing is started then.
func validSize(size string, askNothing bool, given map[string]bool) error {
	if size == "" && !askNothing {
		return nil
	}
	if size != "" && !execrun.ValidSize(size) {
		return fmt.Errorf("--size takes small or large, not %q", size)
	}
	if askNothing && size != execrun.SizeSmall {
		return errors.New("--ask-nothing needs --size small; no run was started")
	}
	clash := []string{"--no-plan", "--resume"}
	if size == execrun.SizeSmall {
		clash = append(clash, "--plan", "--no-watch", "--review before-push")
	}
	for _, f := range clash {
		if given[f] {
			return fmt.Errorf("--size %s does not go with %s; no run was started", size, f)
		}
	}
	return nil
}

// onlyFlagsOrOneID reports whether rest is what follows a subcommand word:
// flags, and at most one run id.
func onlyFlagsOrOneID(rest []string) bool {
	ids := 0
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case valueFlags[strings.TrimLeft(a, "-")]:
			i++ // its value, in the next word
		case strings.HasPrefix(a, "-"):
		case execrun.IsRunID(a):
			ids++
		default:
			return false
		}
	}
	return ids <= 1
}

// valueFlags are the subcommands' flags that take a value, which may come as
// the next word: `exec next <id> --max-rounds 10`.
var valueFlags = map[string]bool{"check-timeout": true, "max-rounds": true}

// execContinue is `exec resume <id>` and `exec next <id>`.
func execContinue(store execrun.Store, verb string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec "+verb, flag.ContinueOnError)
	mode := driveMode{next: verb == "next"}
	if mode.next {
		mode.agent = true // only an agent calls next
	} else {
		fs.BoolVar(&mode.agent, "agent", false, "print the run's current task for the calling agent")
	}
	fs.StringVar(&mode.checkLimit, "check-timeout", "", "how long one check command may run from now on; 0 for no limit")
	fs.StringVar(&mode.maxRounds, "max-rounds", "", "rounds of fixes on the pull request before the run asks you, from now on; 0 for no limit")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%s takes exactly one run id (see `handcar exec list`)", verb)
	}
	return execDrive(store, fs.Arg(0), stdout, mode)
}

// execPause is `exec pause <id> --reason "…"`: the agent doing the build says
// it cannot go on. The run pauses, and the review where the reviewer rules on
// it opens at once.
func execPause(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec pause", flag.ContinueOnError)
	reason := fs.String("reason", "", "why the work stopped: which condition was reached, and what was tried")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 || strings.TrimSpace(*reason) == "" {
		return errors.New(`pause takes one run id and --reason "<why the work stopped>"`)
	}
	if err := store.RequestPause(fs.Arg(0), strings.TrimSpace(*reason)); err != nil {
		return err
	}
	// In a session the agent's turn at the build ends here, as `next` ends it:
	// the build reads the request and pauses. A headless exec is already
	// waiting on its agent and reads it when the agent returns.
	err := execDrive(store, fs.Arg(0), stdout, driveMode{agent: true, next: true})
	if errors.Is(err, execrun.ErrActive) {
		fmt.Fprintln(stdout, "PAUSE  recorded. Stop working now: the run pauses when you stop, and the reviewer decides.")
		return nil
	}
	return err
}

// execAsk implements `exec ask <run-id> [--file <f>|-]`: the agent cannot go
// on without the reviewer's choice. The run pauses as with `exec pause`, and
// the paused question asks the agent's questions first.
func execAsk(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec ask", flag.ContinueOnError)
	file := fs.String("file", "-", `the questions as JSON: {"steps": [{"prompt", "header", "options": [{"label", "detail"}], "recommended", "multi"}]}; "-" for stdin`)
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("ask takes one run id and --file <questions.json>")
	}
	raw, err := readPayload(*file)
	if err != nil {
		return err
	}
	var in struct {
		Steps []review.QuestionStep `json:"steps"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("reading the questions: %w", err)
	}
	if err := store.CheckAsk(fs.Arg(0), in.Steps); err != nil {
		return err
	}
	if err := holdWording(os.Stderr, store.Dir(fs.Arg(0)), library.QuestionText, []string{"exec ask"}, questionPieces("", in.Steps)); err != nil {
		return err
	}
	if err := store.RequestAsk(fs.Arg(0), in.Steps); err != nil {
		return err
	}
	err = execDrive(store, fs.Arg(0), stdout, driveMode{agent: true, next: true})
	if errors.Is(err, execrun.ErrActive) {
		fmt.Fprintln(stdout, "ASK    recorded. Stop working now: the run pauses when you stop, the reviewer answers, and the answer comes with your next task.")
		return nil
	}
	return err
}

// execAnswer is `exec answer <id> --question <q> --pick "…" --words "…"`: the
// agent reports what the user answered in the chat. The `exec next` that waits
// for the answer holds the run's lock, so this takes none and drives nothing.
func execAnswer(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec answer", flag.ContinueOnError)
	question := fs.String("question", "", "the question's id, from the task that gave it")
	pick := fs.String("pick", "", "the option the user picked, as the question words it")
	words := fs.String("words", "", "what the user wrote, in their own words")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *question == "" || *pick == "" || strings.TrimSpace(*words) == "" {
		return errors.New(`answer takes one run id, --question <id>, --pick "<option>" and --words "<what the user wrote>"`)
	}
	id := fs.Arg(0)
	if err := store.AnswerInChat(id, *question, *pick, *words); errors.Is(err, execrun.ErrStaleQuestion) {
		return fmt.Errorf("%w, so nothing was recorded. If the run asked a new one, ask the user that; `%s exec resume --agent %s` prints it", err, execrun.Command, id)
	} else if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "ANSWER %s. The `exec next` that waits goes on now. If none is running, start it:  %s exec next %s\n", *pick, execrun.Command, id)
	return nil
}

// execSize is `exec size <id> small|large`: the user changes how the run
// treats the change. At a stop of a run in a session, this call also takes the
// run on to what comes next. While an agent has work in hand, and for a
// headless run, it only records the size.
func execSize(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec size", flag.ContinueOnError)
	askNothing := fs.Bool("ask-nothing", false, "with small: ask nothing before the merge, unless the change is risky or over the limits")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("size takes one run id, then small or large")
	}
	id, size := fs.Arg(0), fs.Arg(1)
	saved, err := store.Load(id)
	if err != nil {
		return err
	}
	deps, _, err := execDeps(store, saved, stdout, driveMode{agent: saved.InSession})
	if err != nil {
		return err
	}
	drive, err := deps.RequestSize(context.Background(), id, size, *askNothing)
	if err != nil {
		return err
	}
	if !saved.InSession {
		// Whoever types this is at a terminal, not an agent that takes a task.
		fmt.Fprintf(stdout, "SIZE   recorded: %s. The `exec` that works on this run takes it up at its next step. If none is running, continue it:  %s\n", size, deps.ResumeCommand(id))
		return nil
	}
	if !drive {
		fmt.Fprintf(stdout, "SIZE   recorded: %s. The run takes it up at its next step. Go on with what you were doing.\n", size)
		return nil
	}
	err = execDrive(store, id, stdout, driveMode{agent: true})
	if errors.Is(err, execrun.ErrActive) {
		fmt.Fprintf(stdout, "SIZE   recorded: %s. The `exec` that waits on this run takes it up now, and prints what comes next.\n", size)
		return nil
	}
	if err == nil {
		fmt.Fprintf(stdout, "NOTE   What is above replaces the task you had for run %s. Do not run `exec next` for the old one, also when its review ends.\n", id)
	}
	return err
}

// driveMode is how one call works on a run: agent picks the session path, and
// next means the calling agent says the task it was handed is done.
type driveMode struct {
	agent, next bool
	// checkLimit and maxRounds, when set, replace the run's limits before it
	// is driven.
	checkLimit, maxRounds string
}

// validMaxRounds accepts a whole number, 0 for no limit, or nothing.
func validMaxRounds(s string) error {
	if s == "" {
		return nil
	}
	if n, err := strconv.Atoi(s); err != nil || n < 0 {
		return fmt.Errorf("--max-rounds %q is not a whole number (0 for no limit)", s)
	}
	return nil
}

// validCheckLimit accepts a duration, "0", or nothing.
func validCheckLimit(s string) error {
	if s == "" {
		return nil
	}
	if d, err := time.ParseDuration(s); err != nil || d < 0 {
		return fmt.Errorf("--check-timeout %q is not a duration such as 90m or 3h (0 for no limit)", s)
	}
	return nil
}

// execDrive works on run id until it closes, hands a task to the calling
// agent, stops for someone to act, or is interrupted. Every stop says how to
// continue.
func execDrive(store execrun.Store, id string, stdout io.Writer, mode driveMode) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if mode.checkLimit != "" {
		if err := validCheckLimit(mode.checkLimit); err != nil {
			return err
		}
		if err := store.SetCheckLimit(id, mode.checkLimit); err != nil {
			return err
		}
	}
	if mode.maxRounds != "" {
		if err := validMaxRounds(mode.maxRounds); err != nil {
			return err
		}
		if err := store.SetMaxRounds(id, mode.maxRounds); err != nil {
			return err
		}
	}
	saved, err := store.Load(id)
	if err != nil {
		return err
	}
	if saved.Stage.Closed() {
		fmt.Fprintf(stdout, "RUN    %s   %s; nothing to continue\n", saved.ID, saved.Stage)
		if saved.Stage == execrun.StageDetached {
			fmt.Fprintf(stdout, "       To make it a run again: %s\n", saved.ReadoptHint())
		}
		return nil
	}
	if session := review.AgentSession(); mode.agent && session != "" {
		_ = store.SetSession(id, session) // without it the page goes by the folder (waiting_hook.go)
	}
	copyOldRules(stdout)
	deps, m, err := execDeps(store, saved, stdout, mode)
	if err != nil {
		return err
	}
	m.Actions, m.Resume = execrun.Actions(deps), deps.ResumeCommand
	r, err := m.Drive(ctx, id)
	var stopped *execrun.StopError
	switch {
	case errors.Is(err, execrun.ErrHandedOff):
		return nil // the DO lines are printed; the agent has the task
	case errors.As(err, &stopped):
		fmt.Fprintf(stdout, "STOP   %s\n", stopped.Reason)
		if !mode.agent && r != nil {
			// Nobody is at the terminal of a headless run: tell them.
			deps.NotifyStop(ctx, r)
		}
		return nil
	case errors.Is(err, context.Canceled) && r != nil:
		fmt.Fprintf(stdout, "STOP   interrupted at %s. Continue:  %s\n", r.Stage, deps.ResumeCommand(r.ID))
		return nil
	case errors.Is(err, execrun.ErrActive):
		return fmt.Errorf("%w; it is already running in another terminal", err)
	}
	return err
}

// execDeps is what the stages of run saved work with in this call, and the
// machine that drives them.
func execDeps(store execrun.Store, saved *execrun.Run, stdout io.Writer, mode driveMode) (execrun.Deps, execrun.Machine, error) {
	bin, err := os.Executable()
	if err != nil {
		return execrun.Deps{}, execrun.Machine{}, err
	}
	deps := execrun.Deps{Store: store, Out: stdout, Forge: execrun.GH{}, Reviews: execrun.BinReviews{Bin: bin}, Next: mode.next}
	deps.StopReview = stopReviewServer
	deps.Library, deps.AutoAccept = library.Dir(), review.AutoAccept(uiPrefsPath())
	deps.Check, deps.Judges, deps.Reader = draftFindings, judgeQuestions, claudeReader()
	deps.Past, deps.Sync = pastReviewStores, syncLearnedSkills
	deps.QuizBlock = review.QuizBlock(uiPrefsPath())
	deps.Trackers = trackers()
	if d, err := time.ParseDuration(names.Env("EXEC_POLL")); err == nil && d > 0 {
		deps.Poll = d
	}
	if names.Env("EXEC_NO_PAGE") == "" {
		deps.Page = func(r *execrun.Run) (execrun.Review, error) { return ensureRunPage(store, bin, r) }
	}
	if names.Env("EXEC_NO_OPEN") == "" {
		deps.Browser = openBrowser
	}
	if saved.Notify != "" {
		deps.Notifier = execrun.Webhook{URL: saved.Notify}
	}
	m := execrun.Machine{Store: store, Out: stdout}
	if mode.agent {
		deps.Agent = execrun.Session{Out: stdout}
	} else {
		// Headless: handcar starts the agent, and nobody is at the terminal.
		// A stage is not asked for again without end, and every stop is told.
		claude := names.Env("EXEC_CLAUDE")
		if claude == "" {
			claude = "claude"
		}
		if _, err := exec.LookPath(claude); err == nil {
			deps.Agent = execrun.Claude{Bin: claude, Out: stdout, Reviews: deps.Reviews}
		}
		m.MaxRedos = 2
	}
	return deps, m, nil
}

func execList(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the runs as a JSON array")
	if err := fs.Parse(args); err != nil {
		return err
	}
	runs, err := store.List()
	if err != nil {
		return err
	}
	if *asJSON {
		if runs == nil {
			runs = []*execrun.Run{}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(runs)
	}
	for _, r := range runs {
		stage := string(r.Stage)
		if r.Stage == execrun.StagePaused {
			stage = "paused at " + string(r.PausedAt)
		}
		fmt.Fprintf(stdout, "%s  %-22s  %s  %s\n", r.ID, stage, r.UpdatedAt.Local().Format("2006-01-02 15:04"), execrun.OneLine(r.Input, 60))
		if r.PR != "" {
			fmt.Fprintf(stdout, "        %s\n", r.PR)
		}
	}
	return nil
}

func execAbandon(store execrun.Store, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("abandon takes exactly one run id (see `handcar exec list`)")
	}
	r, err := store.Abandon(args[0])
	if errors.Is(err, execrun.ErrActive) {
		if ok, cerr := closeWaiting(store, args[0], execrun.StageAbandoned, stdout); ok || cerr != nil {
			return cerr
		}
		return fmt.Errorf("%w; stop it there first (Ctrl-C), then abandon", err)
	}
	if err != nil {
		return err
	}
	if r.Stage == execrun.StageDone {
		fmt.Fprintf(stdout, "RUN    %s   already done; nothing to abandon\n", r.ID)
		return nil
	}
	// A run abandoned at a review leaves that review's server behind; stop it.
	stopReviewServer(r.ReviewStore)
	stopRunPage(store, r.ID, os.Stderr)
	fmt.Fprintf(stdout, "RUN    %s   abandoned\n", r.ID)
	if r.Worktree != "" {
		fmt.Fprintf(stdout, "       Kept for you to look at: worktree %s, branch %s\n", r.Worktree, r.Branch)
	}
	// The ticket is left as the run last moved it: abandoning is often the
	// agent's call, not the reviewer's yes. Say how to put it back.
	if undo := (execrun.Deps{Trackers: trackers()}).RestoreTicket(r); undo != "" {
		fmt.Fprintf(stdout, "TICKET left as the run moved it. To put it back:\n         %s\n", undo)
	}
	return nil
}

// closeWaiting asks the process that waits on run id to close it at stage. A
// run that watches its pull request, or waits for an answer, holds its lock for
// hours. ok is false when the run is at work instead.
func closeWaiting(store execrun.Store, id string, stage execrun.Stage, stdout io.Writer) (ok bool, err error) {
	if ok, err = store.RequestClose(id, stage); ok && err == nil {
		fmt.Fprintf(stdout, "RUN    %s   the `exec` that waits on it closes it in a moment, as %s\n", id, stage)
	}
	return ok, err
}

// execDetach turns a run back into one-off work. Like abandon, it leaves the
// ticket as the run last moved it, and says how to put it back.
func execDetach(store execrun.Store, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("detach takes exactly one run id (see `handcar exec list`)")
	}
	r, err := store.Detach(args[0])
	if errors.Is(err, execrun.ErrActive) {
		if ok, cerr := closeWaiting(store, args[0], execrun.StageDetached, stdout); ok || cerr != nil {
			return cerr
		}
		return fmt.Errorf("%w; stop it there first (Ctrl-C), then detach", err)
	}
	if err != nil {
		return err
	}
	if r.Stage != execrun.StageDetached {
		fmt.Fprintf(stdout, "RUN    %s   already %s; nothing to detach\n", r.ID, r.Stage)
		return nil
	}
	stopReviewServer(r.ReviewStore)
	stopRunPage(store, r.ID, os.Stderr)
	fmt.Fprintf(stdout, "RUN    %s   detached: the work goes on one-off\n", r.ID)
	if r.Worktree != "" {
		fmt.Fprintf(stdout, "       worktree %s, branch %s\n", r.Worktree, r.Branch)
		fmt.Fprintf(stdout, "       To make it a run again: %s\n", r.ReadoptHint())
	}
	if undo := (execrun.Deps{Trackers: trackers()}).RestoreTicket(r); undo != "" {
		fmt.Fprintf(stdout, "TICKET left as the run moved it. To put it back:\n         %s\n", undo)
	}
	return nil
}

// trackers are the ticket trackers a run keeps up to date: GitHub issues, and
// any the user set up by command in their library.
func trackers() []execrun.Tracker {
	return []execrun.Tracker{execrun.GitHubIssues{}, execrun.CommandTracker{Library: library.Dir()}}
}

// stopReviewServer stops the review server running for store, if one is. It
// confirms the process is that server first, as --replace does, so a recycled
// pid is never signalled.
func stopReviewServer(store string) {
	if store == "" {
		return
	}
	if rec, ok := readServerRecord(filepath.Join(store, serverPIDFileName)); ok && confirmServer(rec) {
		if err := stopServer(rec.PID); err != nil {
			fmt.Fprintln(os.Stderr, "handcar exec: the run's review is still running:", err)
		}
	}
}

// pastReviewStores is the stores of every past review on this computer, the ones
// with the most of the reviewer's own words first.
func pastReviewStores() []string {
	var out []string
	for _, s := range library.PastReviews(library.Dir(), library.ScanRoot(), library.ScanMaxDepth) {
		out = append(out, s.Store)
	}
	return out
}

// execGoal is `exec goal <id> --file <f> --reason "…"`: the agent proposes a
// new goal. Nothing changes until the reviewer approves it.
func execGoal(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec goal", flag.ContinueOnError)
	file := fs.String("file", "", "the whole new goal, as a Markdown file")
	reason := fs.String("reason", "", "why the goal must change")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *file == "" {
		return errors.New("usage: handcar exec goal <run-id> --file <new goal> --reason \"why\"")
	}
	text, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	id, why := fs.Arg(0), *reason
	if err := store.CheckGoalChange(id, string(text), why); err != nil {
		return err
	}
	r, err := store.Load(id)
	if err != nil {
		return err
	}
	gate := documentGate{Kind: plain.Goal, Name: "goal.md", Text: string(text), Old: r.GoalText,
		Store: store.Dir(id), State: goalStateFile, Reader: claudeReader(), Out: stdout}
	open, err := gate.check(context.Background())
	if errors.Is(err, errHeld) {
		return nil // what to do is printed
	}
	if err != nil {
		return err
	}
	if open != nil {
		why = "The checks still find: " + strings.Join(open, " ") + "\n\n" + why
	}
	if err := store.RequestGoalChange(id, string(text), why); err != nil {
		return err
	}
	if err := gate.shown(open); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "GOAL   change proposed; the reviewer rules on it. The goal stands until they approve.")
	return nil
}

// execStack runs a run's dev or test stack until it is stopped or its limit
// passes, recording what it prints in the run's evidence folder.
func execStack(store execrun.Store, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("exec stack", flag.ContinueOnError)
	limit := fs.Duration("for", execrun.StackLimit, "how long to keep the stack running")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "Usage: handcar exec stack <run> [--for 30m]\n\n  Start the run's dev or test stack, the one the reviewer chose, and record\n  what it prints in the run's evidence folder. It runs until you stop it or\n  --for passes. Run it as a background command.\n\n")
		fs.PrintDefaults()
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return execrun.RunStack(ctx, store, args[0], stdout, *limit)
}

// shellCommand is args as one command a POSIX shell runs as given.
func shellCommand(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = execrun.ShellQuote(a)
	}
	return strings.Join(out, " ")
}

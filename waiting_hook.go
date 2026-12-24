package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/livetemplate/handcar/internal/names"
	"github.com/livetemplate/handcar/internal/review"
)

// An agent that asks something in its chat does nothing until you answer it
// there, and a reviewer on the page cannot see that. `handcar check
// --waiting-hook` is a Claude Code hook that tells the page:
//
//   - PermissionRequest: a permission, a question with options or a plan opens.
//     The hook follows it until it is answered.
//   - Elicitation and ElicitationResult: a connected tool's form opens, and is
//     answered.
//   - UserPromptSubmit: the agent goes on, by your message or by a background
//     task that finished.
//
// The Stop hook (stop_hook.go) adds the turn that ended.
//
// It only watches. Claude Code runs it as an async hook, whose output it
// ignores, and it prints nothing: it cannot answer for you. It keeps nothing
// of what the agent asked (agentwaits.go). HANDCAR_WAITS=off turns it off.

// waitingHookInput is the part of Claude Code's input the hook reads.
type waitingHookInput struct {
	Event      string          `json:"hook_event_name"`
	Session    string          `json:"session_id"`
	Cwd        string          `json:"cwd"`
	Transcript string          `json:"transcript_path"`
	Tool       string          `json:"tool_name"`
	Input      json.RawMessage `json:"tool_input"`
	// AgentID is set when a sub-agent asks.
	AgentID string `json:"agent_id"`
}

// transcript is the file the call is written to: a sub-agent has its own,
// beside the session's.
func (in waitingHookInput) transcript() string {
	if in.AgentID == "" {
		return in.Transcript
	}
	return filepath.Join(strings.TrimSuffix(in.Transcript, ".jsonl"), "subagents", "agent-"+in.AgentID+".jsonl")
}

// promptPoll is how often an open prompt is looked at.
const promptPoll = time.Second

// runWaitingHook implements `handcar check --waiting-hook`.
func runWaitingHook(stdin io.Reader) error {
	var in waitingHookInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return fmt.Errorf("reading the hook input: %w", err)
	}
	if in.Session == "" || waitsOff() {
		return nil
	}
	switch in.Event {
	case "UserPromptSubmit":
		endWaits(in.Session, review.WaitTurn, review.WaitForm, review.WaitPrompt)
	case "ElicitationResult":
		endWaits(in.Session, review.WaitForm)
	case "Elicitation":
		addWaits(waitPlaces(in.Session, in.Cwd), review.WaitForm, in.Session, "", agentPID())
	case "PermissionRequest":
		places := waitPlaces(in.Session, in.Cwd)
		if len(places) == 0 {
			return nil
		}
		prompt := newPromptWatch(in, agentPID()) // before the file: an answer from here on counts
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		kind := review.WaitPrompt
		if in.AgentID != "" {
			kind = review.WaitSubagent
		}
		// The wait ends with this process, so a hook that is killed leaves no notice.
		files := addWaits(places, kind, in.Session, strconv.Itoa(os.Getpid()), os.Getpid())
		defer func() {
			for _, f := range files {
				_ = os.Remove(f)
			}
		}()
		prompt.follow(ctx, promptPoll, func() bool { return !slices.ContainsFunc(files, pathExists) })
	}
	return nil
}

// waitsOff reports whether you turned the notice off.
func waitsOff() bool { return names.Env("WAITS") == "off" }

// agentPID is the process of the Claude Code session that runs this hook, 0
// when it does not say.
func agentPID() int {
	pid, _ := strconv.Atoi(os.Getenv("CLAUDE_PID"))
	return pid
}

// addWaits records the wait in each of places and returns its files. A place
// that cannot be written shows no notice, which is all that is lost.
func addWaits(places []string, kind, session, key string, pid int) []string {
	var files []string
	for _, dir := range places {
		if f, err := review.AddWait(dir, kind, session, key, pid); err == nil {
			files = append(files, f)
		}
	}
	return files
}

// endWaits ends session's waits of kinds everywhere. It runs at each message
// you send in any project, so it asks no server whether it is alive. A wait of
// this process counts too: /clear gives the same agent a new session id.
func endWaits(session string, kinds ...string) {
	for _, rec := range runningRecords(runningDir()) {
		review.EndWaits(rec.Store, session, agentPID(), kinds...)
	}
	if store, err := execRuns(); err == nil {
		folders, _ := filepath.Glob(filepath.Join(store.Root, "*", review.WaitingDirName))
		for _, f := range folders {
			review.EndWaits(filepath.Dir(f), session, agentPID(), kinds...)
		}
	}
}

// agentActs ends the notice of a turn that ended when the agent then runs a
// handcar command: another Stop hook can send it back to work, and no message
// of yours says so. The hooks run by themselves, and so does the learner, so
// their commands say nothing about the agent.
func agentActs(command string) {
	if s := review.AgentSession(); s != "" && command != "check" && command != "learn" {
		endWaits(s, review.WaitTurn)
	}
}

// waitPlaces is where the page of each review and run that session works on
// looks for its waits: the review's store, the run's folder.
//
// Another agent can work in the same folder, and its waits are not this
// review's. So the session that reads the queue, or else the one that opened
// the review, decides. Only a review that no session is known for goes by the
// folder, the deepest one that holds cwd.
func waitPlaces(session, cwd string) []string {
	var places []string
	byFolder := false
	for _, rec := range reviewsByDepth(runningRecords(runningDir())) {
		owner := review.QueueSession(rec.Store)
		if owner == "" {
			owner = rec.Session
		}
		mine := owner == session
		if owner == "" && !byFolder && rec.Repo != "" && cwd != "" && within(rec.Repo, cwd) {
			mine = true
		}
		if !mine || !reviewIsLive(rec) {
			continue
		}
		byFolder = byFolder || owner == ""
		places = append(places, rec.Store)
	}
	store, err := execRuns()
	if err != nil {
		return places
	}
	runs, _ := store.List()
	for _, r := range runs {
		if r.Stage.Closed() {
			continue
		}
		owner := store.Session(r.ID)
		if owner == session || (owner == "" && cwd != "" && within(r.Dir(), cwd)) {
			places = append(places, store.Dir(r.ID))
		}
	}
	return places
}

// promptWatch tells when an open prompt is answered. The hook gets no word of
// it, so it looks where an answer shows, the transcript: a yes writes that the
// call started, and any other answer writes that it was declined, or its
// result. For a command it also looks for the shell that runs it: a sub-agent's
// transcript has no line for the start, and the line that ties a call to what
// another hook made of it can come late.
type promptWatch struct {
	transcript string
	offset     int64
	rest       []byte // a line not written to its end yet
	tool       string
	input      any
	open       []string        // the calls the prompt can be about, oldest first
	done       map[string]bool // the calls that started or have a result

	agent   int
	command string       // the command that waits for a yes, bared
	known   map[int]bool // the agent's processes when the prompt opened; nil when they do not matter
}

// transcriptTail is how much of a transcript is read to find the call that
// just opened a prompt. Its line is among the last.
const transcriptTail = 4 << 20

func newPromptWatch(in waitingHookInput, agent int) *promptWatch {
	w := &promptWatch{transcript: in.transcript(), tool: in.Tool, done: map[string]bool{}, agent: agent}
	_ = json.Unmarshal(in.Input, &w.input)
	if fi, err := os.Stat(w.transcript); err == nil && fi.Size() > transcriptTail {
		w.offset = fi.Size() - transcriptTail
	}
	var sh struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(in.Input, &sh) == nil {
		w.command = bare(sh.Command)
	}
	if w.command != "" && agent > 0 {
		w.known = map[int]bool{}
		for pid := range children(agent) {
			w.known[pid] = true
		}
	}
	w.read()
	// The calls that were over when the prompt opened are not what it is about.
	w.open = slices.DeleteFunc(w.open, func(id string) bool { return w.done[id] })
	return w
}

// follow returns when the prompt is answered, the agent is gone, or ctx ends.
// It also returns when dropped: your next message to the agent ends every wait
// of its session, should an answer have left no trace.
func (w *promptWatch) follow(ctx context.Context, every time.Duration, dropped func() bool) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if w.answered() || dropped() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w *promptWatch) answered() bool {
	if review.ProcessGone(w.agent) {
		return true
	}
	w.read()
	if len(w.open) > 0 && w.done[w.open[len(w.open)-1]] {
		return true
	}
	if w.known == nil {
		return false
	}
	// Hooks and tools start under the agent too, so a new process counts only
	// when it runs this command.
	for pid, line := range children(w.agent) {
		if !w.known[pid] && strings.Contains(bare(line), w.command) {
			return true
		}
	}
	return false
}

// read takes in what the transcript gained: the calls of the prompt's tool
// with the prompt's input, and which calls are answered. The line of a call can
// come as late as its answer.
func (w *promptWatch) read() {
	f, err := os.Open(w.transcript)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(w.offset, io.SeekStart); err != nil {
		return
	}
	data, _ := io.ReadAll(f)
	w.offset += int64(len(data))
	data = append(w.rest, data...)
	end := bytes.LastIndexByte(data, '\n') + 1
	w.rest = slices.Clone(data[end:])
	asked := func(tool string, input any) bool { return tool == w.tool && sameJSON(input, w.input) }
	for line := range bytes.Lines(data[:end]) {
		var entry struct {
			Type     string `json:"type"`
			Started  string `json:"toolUseId"` // of a call-started line
			Declined struct {
				ID string `json:"id"`
			} `json:"call"` // of a declined-call line
			Attachment struct {
				Hook   string `json:"hookName"`
				Call   string `json:"toolUseID"`
				Stdout string `json:"stdout"`
			} `json:"attachment"` // of a hook that ran
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		switch entry.Type {
		case "call-started":
			w.done[entry.Started] = true
		case "declined-call":
			w.done[entry.Declined.ID] = true
		}
		// Another hook can change a call before its prompt opens. The call's own
		// line keeps what the agent wrote; what is asked is in that hook's answer.
		if tool, ok := strings.CutPrefix(entry.Attachment.Hook, "PreToolUse:"); ok {
			var out struct {
				Hook struct {
					Input any `json:"updatedInput"`
				} `json:"hookSpecificOutput"`
			}
			if json.Unmarshal([]byte(entry.Attachment.Stdout), &out) == nil && out.Hook.Input != nil && asked(tool, out.Hook.Input) {
				w.open = append(w.open, entry.Attachment.Call)
			}
		}
		var parts []struct {
			Type   string `json:"type"`
			ID     string `json:"id"`
			Name   string `json:"name"`
			Input  any    `json:"input"`
			Result string `json:"tool_use_id"`
		}
		if json.Unmarshal(entry.Message.Content, &parts) != nil {
			continue // another kind of line, or a plain message
		}
		for _, p := range parts {
			switch {
			case p.Type == "tool_result":
				w.done[p.Result] = true
			case p.Type == "tool_use" && asked(p.Name, p.Input):
				w.open = append(w.open, p.ID)
			}
		}
	}
}

// sameJSON compares two decoded JSON values.
func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a) // object keys come out sorted
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

// bare is a command without its quotes and spaces: a shell that runs it holds
// it quoted again.
func bare(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\r\n\x00'\"\\", r) {
			return -1
		}
		return r
	}, s)
}

// children is the command line of each process that pid started, by its pid.
// Empty on Windows, which has no cheap way to ask.
func children(pid int) map[int]string {
	out := map[int]string{}
	if runtime.GOOS == "windows" {
		return out
	}
	if runtime.GOOS == "linux" { // no ps in a small container
		procs, _ := filepath.Glob("/proc/[0-9]*")
		for _, dir := range procs {
			stat, err := os.ReadFile(filepath.Join(dir, "stat"))
			if err != nil {
				continue
			}
			// "pid (name) state ppid …": the name can hold anything.
			fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
			if len(fields) < 2 || fields[1] != strconv.Itoa(pid) {
				continue
			}
			line, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
			if child, err := strconv.Atoi(filepath.Base(dir)); err == nil {
				out[child] = string(line)
			}
		}
		return out
	}
	// Two calls: the command lines of other programs are not handcar's to read.
	lines, _ := exec.Command("ps", "-ax", "-o", "pid=,ppid=").Output()
	for line := range strings.Lines(string(lines)) {
		f := strings.Fields(line)
		if len(f) != 2 || f[1] != strconv.Itoa(pid) {
			continue
		}
		if child, err := strconv.Atoi(f[0]); err == nil {
			command, _ := exec.Command("ps", "-ww", "-o", "command=", "-p", f[0]).Output()
			out[child] = string(command)
		}
	}
	return out
}

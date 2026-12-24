package review

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

// agentwaits.go is how the page knows that the agent waits in its chat: for a
// permission, an answer, or your next message. Claude Code tells handcar's
// hooks (waiting_hook.go), and they keep one file for each wait in the store's
// waiting folder. The page shows that the agent waits, never for what: a file
// holds no question, no command and no path, and nothing here answers.

// WaitingDirName is the folder of wait files, in a review's store or a run's
// folder. Cleared at each launch.
const WaitingDirName = "waiting"

// The kinds of wait. A wait's kind leads its file's name.
const (
	WaitPrompt = "prompt" // a prompt is open: a permission, a picker, a plan
	// WaitSubagent is a prompt of a sub-agent. The main agent can go on beside
	// it, so nothing but its own answer ends it.
	WaitSubagent = "subagent"
	WaitForm     = "form" // a connected tool's form is open
	WaitTurn     = "turn" // the turn ended, and nothing wakes the agent but you
)

// AgentWait is the content of a wait file.
type AgentWait struct {
	// At is when the wait began.
	At time.Time `json:"at"`
	// PID is the process the wait ends with, 0 for unknown: the hook that
	// follows an open prompt, else the agent.
	PID int `json:"pid,omitempty"`
}

// AgentSession is the id of the Claude Code session that runs this process, or
// "". Its hooks carry the same id, which ties a wait to the reviews and the
// runs that session works on.
func AgentSession() string { return os.Getenv("CLAUDE_CODE_SESSION_ID") }

// waitName is the start of the file names of session's waits of kind. The id
// comes from outside, so it is hashed: a name can never leave the folder.
func waitName(kind, session string) string {
	sum := sha256.Sum256([]byte(session))
	return kind + "-" + hex.EncodeToString(sum[:8])
}

// AddWait records in dir (a store, or a run's folder) that session's agent
// waits, and returns the file to remove when the wait ends. key tells apart
// waits of one kind that can be open together.
func AddWait(dir, kind, session, key string, pid int) (string, error) {
	folder := filepath.Join(dir, WaitingDirName)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	name := waitName(kind, session)
	if key != "" {
		name += "-" + key
	}
	data, err := json.Marshal(AgentWait{At: time.Now(), PID: pid})
	if err != nil {
		return "", err
	}
	path := filepath.Join(folder, name+".json")
	return path, writeFileAtomicVersions(path, data) // 0600, as every temp file is
}

// EndWaits removes the waits of kinds from dir that are session's, or that the
// agent's process pid (0 for unknown) began under another session id.
func EndWaits(dir, session string, pid int, kinds ...string) {
	folder := filepath.Join(dir, WaitingDirName)
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		path := filepath.Join(folder, e.Name())
		if slices.ContainsFunc(kinds, func(kind string) bool {
			if strings.HasPrefix(e.Name(), waitName(kind, session)) {
				return true
			}
			w, ok := readWait(path)
			return ok && pid > 0 && w.PID == pid && strings.HasPrefix(e.Name(), kind+"-")
		}) {
			_ = os.Remove(path)
		}
	}
}

func readWait(path string) (w AgentWait, ok bool) {
	data, err := os.ReadFile(path)
	ok = err == nil && json.Unmarshal(data, &w) == nil && !w.At.IsZero()
	return w, ok
}

// AgentWaits reports since when the agent of the store or run in dir waits in
// its chat, the longest wait first. A wait whose process is gone does not
// count, and nor does a turn that ended while listening: then the next comment
// wakes the agent.
func AgentWaits(dir string, listening bool) (since time.Time, waits bool) {
	folder := filepath.Join(dir, WaitingDirName)
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" || (listening && strings.HasPrefix(e.Name(), WaitTurn+"-")) {
			continue
		}
		w, ok := readWait(filepath.Join(folder, e.Name()))
		if !ok || ProcessGone(w.PID) {
			continue
		}
		if !waits || w.At.Before(since) {
			since, waits = w.At, true
		}
	}
	return since, waits
}

// ProcessGone reports whether pid is known to have ended; 0 is not known.
func ProcessGone(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return true // Windows: there is no such process
	}
	defer p.Release()
	if runtime.GOOS == "windows" {
		return false // it has no signal 0
	}
	err = p.Signal(syscall.Signal(0))
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}

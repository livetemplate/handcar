package execrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
)

// Reader answers the question a fresh reader is asked (plain.ReaderTask). It is
// given the question's text and nothing else: no folder and no tool. An error
// means it could not read, and the calling agent is asked to find one.
type Reader interface {
	Read(ctx context.Context, task string) (string, error)
}

// The files a reader's question and answer pass through when the calling agent
// starts the reader.
const (
	readerTaskFile   = "reader-task.md"
	readerAnswerFile = "reader-answer.md"
	// noReaderWord opens the answer of an agent that could start no reader.
	noReaderWord = "NO READER"
)

// ReaderState is what must be remembered between two commands while a text is
// read. Reading is true while the calling agent has been asked to start the
// reader, and ReaderTries counts its answers that could not be used.
type ReaderState struct {
	Reading     bool `json:"reading,omitempty"`
	ReaderTries int  `json:"reader_tries,omitempty"`
}

// ReaderDesk gets texts read: by Reader, or when that cannot start, by a reader
// the calling agent starts (Agent), through two files in Dir.
type ReaderDesk struct {
	Dir    string
	Reader Reader
	Out    io.Writer
	Agent  bool
}

// Answer is what a reader said about texts. why is set instead when no reader
// could read them, and ask when the calling agent must start one first: it is
// the task to hand it.
func (k ReaderDesk) Answer(ctx context.Context, st *ReaderState, texts []plain.Text, also []string, lines string) (a plain.Answer, why, ask string, err error) {
	if st.Reading && !k.Agent {
		*st = ReaderState{} // the session that was asked is gone: start one here
	}
	if st.Reading {
		return k.agentAnswer(st, texts, also, lines)
	}
	fmt.Fprintln(k.Out, "READER a new reader reads the text before the reviewer does; this takes about a minute")
	task := plain.ReaderTask(texts, also, lines)
	for range 2 {
		var text string
		if text, err = k.Reader.Read(ctx, task); err != nil {
			break
		}
		if a, err = plain.ReadAnswer(text, texts); err == nil {
			return a, "", "", nil
		}
	}
	if ctx.Err() != nil {
		return a, "", "", ctx.Err()
	}
	why = OneLine(err.Error(), 200)
	fmt.Fprintf(k.Out, "READER handcar could not get an answer: %s\n", why)
	if !k.Agent {
		return a, why, "", nil
	}
	ask, err = k.ask(st, task, "")
	return a, "", ask, err
}

// agentAnswer reads what the reader the calling agent started said.
func (k ReaderDesk) agentAnswer(st *ReaderState, texts []plain.Text, also []string, lines string) (a plain.Answer, why, ask string, err error) {
	path := filepath.Join(k.Dir, readerAnswerFile)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return a, "", "", err
	}
	// An answer counts once, for the text it was asked about.
	_ = os.Remove(path)
	text, problem := strings.TrimSpace(string(data)), ""
	if rest, ok := strings.CutPrefix(text, noReaderWord); ok {
		why = cmp.Or(OneLine(strings.TrimLeft(rest, ": "), 200), "the agent could not start one")
	} else if a, err = plain.ReadAnswer(text, texts); err != nil && text != "" {
		problem = "The last answer cannot be used: " + err.Error() + "."
		if st.ReaderTries++; st.ReaderTries >= plain.MaxTries {
			why = "no answer could be used"
		}
	}
	if why != "" || err == nil && text != "" {
		*st = ReaderState{}
		_ = os.Remove(filepath.Join(k.Dir, readerTaskFile))
		return a, why, "", nil
	}
	ask, err = k.ask(st, plain.ReaderTask(texts, also, lines), problem)
	return plain.Answer{}, "", ask, err
}

// ask writes the question for the calling agent's reader, and returns the task
// that says what to do with it.
func (k ReaderDesk) ask(st *ReaderState, task, problem string) (string, error) {
	in := filepath.Join(k.Dir, readerTaskFile)
	if err := library.WriteFileAtomic(in, []byte(task), 0o600); err != nil {
		return "", err
	}
	// An answer to an earlier question is not one to this.
	_ = os.Remove(filepath.Join(k.Dir, readerAnswerFile))
	st.Reading = true
	return prompt("reader", map[string]string{"Task": in, "Answer": filepath.Join(k.Dir, readerAnswerFile), "Problem": problem}), nil
}

// readerModel reads: good enough to find what is not clear, and named so that a
// limit on the user's default model does not stop every draft.
const readerModel = "sonnet"

// readerLimit is how long a reader may take. A text the reviewer can read in
// some minutes takes a reader about one.
const readerLimit = 5 * time.Minute

// ClaudeReader starts a new Claude Code that has not seen the work, on the
// account Claude Code is signed in with. It gets no tools, no MCP servers and
// an empty folder, so it can read only the question and can change nothing.
type ClaudeReader struct {
	Bin   string        // the claude binary; "claude" when empty
	Limit time.Duration // readerLimit when 0
}

// args is how the reader is started. --safe-mode leaves out the user's own
// CLAUDE.md, skills and hooks: they would tell the reader about the work, or
// change the shape of its answer. Their rules reach it as questions. The question goes to its input, because a
// long document does not fit in an argument.
func (ClaudeReader) args() []string {
	return []string{"-p", "--model", readerModel, "--safe-mode", "--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence", "--output-format", "json"}
}

func (c ClaudeReader) Read(ctx context.Context, task string) (string, error) {
	bin := cmp.Or(c.Bin, "claude")
	limit := c.Limit
	if limit == 0 {
		limit = readerLimit
	}
	dir, err := os.MkdirTemp("", "handcar-reader-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	rctx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	cmd := exec.CommandContext(rctx, bin, c.args()...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, agentEnv(), strings.NewReader(task)
	var stdout bytes.Buffer
	stderr := &tailWriter{max: checkOutputTail}
	cmd.Stdout, cmd.Stderr = &stdout, stderr
	cmd.WaitDelay = 10 * time.Second
	runErr := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case rctx.Err() != nil:
		return "", fmt.Errorf("Claude Code did not answer in %s", limit)
	case errors.Is(runErr, exec.ErrNotFound), errors.Is(runErr, os.ErrNotExist):
		return "", fmt.Errorf("Claude Code (%s) was not found", bin)
	}
	var res claudeResult
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &res); err != nil {
		return "", fmt.Errorf("Claude Code gave no answer: %s", OneLine(cmp.Or(strings.TrimSpace(stderr.String()), fmt.Sprint(runErr)), 200))
	}
	if runErr != nil || res.IsError {
		return "", fmt.Errorf("Claude Code ended with an error: %s", OneLine(cmp.Or(res.Result, res.Subtype), 200))
	}
	return res.Result, nil
}

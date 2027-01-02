package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/library"
)

// A reader that has not seen the work reads a document and answers a question about
// it: whether each section says the reviewer's line (outlinecheck.go), and what the
// document claims (claims.go). One worker has them read, one document at a time. It
// costs money, so it reads only a document that is at rest, and asks no question
// twice by itself.

// DocumentReader answers a question from its text alone. execrun.ClaudeReader is
// one; this package cannot import it.
type DocumentReader interface {
	Read(ctx context.Context, task string) (string, error)
}

// Who read a document.
const (
	readByHandcar = "a new reader"
	readByAgent   = "a reader that your agent started"
)

// readerQuestion is one question about a document.
type readerQuestion struct {
	file, hash, task string
	// save keeps an answer; one that cannot be used is a badAnswer.
	save func(answer, by string) error
	// For a reader that the agent starts: the request, what it asks, the handcar
	// command that takes the answer, and what notes that it was asked.
	request, asks, command string
	asked                  func() error
}

// badAnswer is an answer that is not what was asked for.
type badAnswer struct{ error }

// readerQuestionPath is the file of a question for a reader that the agent starts.
// Each question has its own: the agent can have more than one.
func readerQuestionPath(csvPath, hash string) string {
	return filepath.Join(filepath.Dir(csvPath), "question-"+hash+".md")
}

func removeQuestion(csvPath, hash string) { _ = os.Remove(readerQuestionPath(csvPath, hash)) }

// readerRuns is the one worker, and what it is doing. A key names a kind of question
// about a document.
type readerRuns struct {
	mu    sync.Mutex
	wake  chan struct{}
	now   map[string]bool // the reviewer pressed a button for these
	reads string          // what is being read
	errs  map[string]string
	// failed is the question that got no answer: it is not asked again by itself.
	failed map[string]string
	// quiet: neither the agent nor the reviewer is in the middle of a change.
	quiet atomic.Bool
}

func (r *readerRuns) woken() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	return r.wake
}

// call wakes the worker. key is one to read now, or "" for each one that is due.
func (r *readerRuns) call(key string) {
	wake := r.woken()
	if key != "" {
		r.mu.Lock()
		if r.now == nil {
			r.now = map[string]bool{}
		}
		r.now[key] = true
		r.mu.Unlock()
	}
	select {
	case wake <- struct{}{}:
	default: // it is awake, and looks again when it is done
	}
}

func (r *readerRuns) state(key string) (running bool, err string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads == key && key != "", r.errs[key]
}

// asked reports, once, whether the reviewer pressed the button for key.
func (r *readerRuns) asked(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	was := r.now[key]
	delete(r.now, key)
	return was
}

// set notes that something is being read (reads), or how that ended: question is
// what was asked.
func (r *readerRuns) set(reads, key, question string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = reads
	if r.errs == nil {
		r.errs, r.failed = map[string]string{}, map[string]string{}
	}
	delete(r.errs, key)
	delete(r.failed, key)
	if err != nil {
		r.errs[key], r.failed[key] = err.Error(), question
	}
}

func (r *readerRuns) gaveUp(key, question string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed[key] == question
}

// readerTick tells the worker whether the document is at rest. The watcher calls it
// on every tick: there is no one sign that a batch has ended, so it is each time
// that this becomes so, and each sign of the agent's while it is. Without a reader
// the worker only saves where the sections of an outline went.
func (c *HandcarController) readerTick(quiet, signal bool) {
	was := c.readers.quiet.Swap(quiet)
	if quiet && (!was || signal) {
		c.readers.call("")
	}
}

// RunReaders has the documents read that are due, one at a time, until ctx ends.
func (c *HandcarController) RunReaders(ctx context.Context) {
	wake := c.readers.woken()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		for _, file := range sortedKeys(loadOutlineEdits(c.CSVPath)) {
			c.readOne(ctx, "compare the document with the reviewer's lines", file, c.compareOutline, file)
		}
		for _, file := range sortedKeys(loadClaims(c.CSVPath)) {
			c.readOne(ctx, "list the document's claims", file, c.readClaims, claimsKey(file))
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func (c *HandcarController) readOne(ctx context.Context, what, file string, read func(context.Context, string, bool) error, key string) {
	if ctx.Err() != nil {
		return
	}
	if err := read(ctx, file, c.readers.asked(key)); err != nil && ctx.Err() == nil {
		slog.Warn(what, "file", file, "err", err)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// readUntilDone has a document read while due has a question about it.
func (c *HandcarController) readUntilDone(ctx context.Context, key, file string, now bool, due func(file string, now bool) (*readerQuestion, error)) error {
	for ctx.Err() == nil {
		q, err := due(file, now)
		if err != nil || q == nil || c.Reader == nil || (!now && (c.readers.gaveUp(key, q.hash) || c.agentHasQuestion(q.request, file))) {
			return err
		}
		c.readers.set(key, key, "", nil)
		c.broadcastChecksSoon()
		err = askReader(ctx, c.Reader, q)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.readers.set("", key, q.hash, err)
		c.broadcastChecksSoon()
		if err != nil {
			return err
		}
		now = false // one press is one reading: what changed meanwhile waits for its turn
	}
	return nil
}

// askReader asks once more when an answer cannot be used.
func askReader(ctx context.Context, r DocumentReader, q *readerQuestion) (err error) {
	for range 2 {
		answer, rerr := r.Read(ctx, q.task)
		if rerr != nil {
			return rerr
		}
		var bad badAnswer
		if err = q.save(answer, readByHandcar); !errors.As(err, &bad) {
			return err
		}
	}
	return err
}

// readDocument is a reviewed file's text on disk. ok is false when it is not there.
func (c *HandcarController) readDocument(file string) (text string, ok bool, err error) {
	full, err := gitdiff.ResolveWithin(c.RepoPath, file)
	if err != nil {
		return "", false, err
	}
	data, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	return string(data), err == nil, err
}

// agentHasQuestion reports whether the agent was asked to start a reader for file
// and is not done.
func (c *HandcarController) agentHasQuestion(request, file string) bool {
	all := c.loadCommentsFromDisk()
	applyProcessedMarks(all, c.CSVPath)
	return slices.ContainsFunc(all, func(cm Comment) bool {
		return cm.Request == request && cm.File == file && !cm.Resolved && !cm.Processed
	})
}

// askAgentForReader has the agent start a reader for the question.
func (c *HandcarController) askAgentForReader(state HandcarState, q readerQuestion) (HandcarState, error) {
	path := readerQuestionPath(c.CSVPath, q.hash)
	if err := library.WriteFileAtomic(path, []byte(q.task), 0o600); err != nil {
		return state, err
	}
	if err := q.asked(); err != nil {
		return state, err
	}
	return c.queueRequest(state, q.request, fmt.Sprintf("%s Do not edit the document, and do not answer yourself: you know what the text was meant to say.\n\n"+
		"1. Start a new agent that has not seen this work. Give it the file `%s` and nothing else, with no tools.\n"+
		"2. Save its answer word for word in a file, and send it:\n\n"+
		"       handcar %s --out %s --file ANSWER --answers %s\n\n"+
		"3. If the command says that the answer cannot be used, ask a new reader once more.\n"+
		"4. Then mark this request done. If you can start no reader, say so in a reply and mark it done.",
		q.asks, path, q.command, checks.ShellQuote(filepath.Dir(c.CSVPath)), checks.ShellQuote(q.file)))
}

// ignored reports whether the reviewer ignored finding f of a check that handcar
// makes itself.
func ignored(dismissed map[string]Dismissal, file, check string, f checks.Finding) bool {
	_, ok := dismissed[dismissalFor(file, check, f, nil).key()]
	return ok
}

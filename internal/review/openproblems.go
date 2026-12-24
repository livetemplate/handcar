package review

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/internal/library"
)

// openProblemsDismissedFile, in the review's store, names the problems the
// reviewer closed the box on. A later launch that finds others shows it again.
const openProblemsDismissedFile = "open-problems-dismissed"

// OpenProblems is what the checks of a document found, or that no reader could
// read it. A document that opens before its checks are done gets them later
// (ShowOpenProblems).
type OpenProblems struct {
	mu    sync.Mutex
	all   []string
	still func(text string) []string
	seen  string // the document's fingerprint that now was worked out for
	now   []string
}

// NewOpenProblems holds all. still is what of it stands in text, the document
// as it is now.
func NewOpenProblems(all []string, still func(text string) []string) *OpenProblems {
	return &OpenProblems{all: all, still: still}
}

// id names the problems, for the reviewer's dismissal; "" for none.
func (p *OpenProblems) id() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.all) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(p.all, "\x00")))
	return hex.EncodeToString(sum[:])
}

// in is what still stands in the document at path. Every tab asks at each
// signal, so the answer is kept until the file changes.
func (p *OpenProblems) in(path string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	fp := statusFingerprint(path)
	if fp == p.seen {
		return p.now
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return p.all // gone for a moment, as an editor saves
	}
	p.seen, p.now = fp, p.still(string(data))
	return p.now
}

func (c *HandcarController) openProblemsDismissedPath() string {
	return filepath.Join(filepath.Dir(c.CSVPath), openProblemsDismissedFile)
}

// applyOpenProblems puts what is still open in the document on the page, unless
// the reviewer closed the box.
func (c *HandcarController) applyOpenProblems(state *HandcarState) {
	state.OpenProblems, state.OpenProblemsID = nil, ""
	if c.OpenProblems == nil {
		return
	}
	id := c.OpenProblems.id()
	if id == "" {
		return
	}
	if closed, _ := os.ReadFile(c.openProblemsDismissedPath()); string(closed) == id {
		return
	}
	state.OpenProblemsID = id
	state.OpenProblems = c.OpenProblems.in(filepath.Join(c.RepoPath, c.SingleFile))
}

// ShowOpenProblems puts what later checks of the open document found on every
// tab, in place of what was there.
func (c *HandcarController) ShowOpenProblems(all []string, still func(text string) []string) {
	p := c.OpenProblems
	p.mu.Lock()
	p.all, p.still, p.seen, p.now = all, still, "", nil
	p.mu.Unlock()
	c.broadcast("LLMStatusChanged")
}

// DismissOpenProblems closes the box for this review, on every tab and after a
// relaunch.
func (c *HandcarController) DismissOpenProblems(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if state.OpenProblemsID == "" {
		return state, nil
	}
	if err := library.WriteFileAtomic(c.openProblemsDismissedPath(), []byte(state.OpenProblemsID), 0o600); err != nil {
		slog.Warn("the open problems could not be dismissed", "err", err)
		state.Flash = "The box could not be closed: " + err.Error()
		return state, nil
	}
	c.applyOpenProblems(&state)     // a list that came in since then stays
	c.broadcast("LLMStatusChanged") // the other tabs
	return state, nil
}

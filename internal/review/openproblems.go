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

// OpenProblems is what the checks of a document still found when its tries were
// used, or that no reader could read it.
type OpenProblems struct {
	All []string
	// Still is what of All stands in text, the document as it is now.
	Still func(text string) []string

	mu   sync.Mutex
	seen string // the document's fingerprint that now was worked out for
	now  []string
}

// id names the launch's problems, for the reviewer's dismissal.
func (p *OpenProblems) id() string {
	sum := sha256.Sum256([]byte(strings.Join(p.All, "\x00")))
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
		return p.All // gone for a moment, as an editor saves
	}
	p.seen, p.now = fp, p.Still(string(data))
	return p.now
}

func (c *HandcarController) openProblemsDismissedPath() string {
	return filepath.Join(filepath.Dir(c.CSVPath), openProblemsDismissedFile)
}

// applyOpenProblems puts what is still open in the document on the page, unless
// the reviewer closed the box.
func (c *HandcarController) applyOpenProblems(state *HandcarState) {
	state.OpenProblems = nil
	if c.OpenProblems == nil || len(c.OpenProblems.All) == 0 {
		return
	}
	if closed, _ := os.ReadFile(c.openProblemsDismissedPath()); string(closed) == c.OpenProblems.id() {
		return
	}
	state.OpenProblems = c.OpenProblems.in(filepath.Join(c.RepoPath, c.SingleFile))
}

// DismissOpenProblems closes the box for this review, on every tab and after a
// relaunch.
func (c *HandcarController) DismissOpenProblems(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if c.OpenProblems == nil {
		return state, nil
	}
	if err := library.WriteFileAtomic(c.openProblemsDismissedPath(), []byte(c.OpenProblems.id()), 0o600); err != nil {
		slog.Warn("the open problems could not be dismissed", "err", err)
		state.Flash = "The box could not be closed: " + err.Error()
		return state, nil
	}
	state.OpenProblems = nil
	c.broadcast("LLMStatusChanged") // the other tabs
	return state, nil
}

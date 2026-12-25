package review

import (
	"sync"

	"github.com/livetemplate/handcar/internal/checks"
)

// DocumentChecks are the checks handcar makes of the one document an agent
// opened for review: its writing guide and what a new reader said. They show
// among the file's other checks. A document that opens before a reader has read
// it gets that result later (ShowDocumentChecks).
type DocumentChecks struct {
	mu  sync.Mutex
	run func(lines []string) []checks.Result
	key string // the content that res is for
	res []checks.Result
}

// NewDocumentChecks holds run, which checks the document's lines as shown.
func NewDocumentChecks(run func(lines []string) []checks.Result) *DocumentChecks {
	return &DocumentChecks{run: run}
}

// of is the results for one content (key = checkKey). Every tab asks at each
// render, so the last answer is kept.
func (d *DocumentChecks) of(key string, lines []string) []checks.Result {
	d.mu.Lock()
	defer d.mu.Unlock()
	if key != d.key {
		d.key, d.res = key, d.run(lines)
	}
	return d.res
}

// checksDocument reports whether path is the document DocumentChecks are for.
func (c *HandcarController) checksDocument(path string) bool {
	return c.DocumentChecks != nil && c.SingleFile != "" && path == c.SingleFile
}

// ShowDocumentChecks puts what later checks of the open document found on every
// tab, in place of what was there.
func (c *HandcarController) ShowDocumentChecks(run func(lines []string) []checks.Result) {
	d := c.DocumentChecks
	d.mu.Lock()
	d.run, d.key, d.res = run, "", nil
	d.mu.Unlock()
	c.broadcastChecksSoon()
}

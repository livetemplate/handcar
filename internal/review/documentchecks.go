package review

import (
	"slices"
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

// withoutTwice is res without the findings that guide has too: the same message on
// the same line. A built-in check and the writing guide can look for one thing, such
// as a long sentence. res itself does not change: it is kept for the next render.
func withoutTwice(res, guide []checks.Result) []checks.Result {
	type said struct {
		line    int
		message string
	}
	has := map[said]bool{}
	for _, r := range guide {
		for _, f := range r.Findings {
			has[said{f.Line, f.Message}] = true
		}
	}
	res = slices.Clone(res)
	for i := range res {
		r := &res[i]
		twice := func(f checks.Finding) bool { return has[said{f.Line, f.Message}] }
		if !slices.ContainsFunc(r.Findings, twice) {
			continue
		}
		r.Findings = slices.DeleteFunc(slices.Clone(r.Findings), twice)
		if len(r.Findings) == 0 && r.Status == checks.StatusFail {
			r.Status = checks.StatusPass
		}
	}
	return res
}

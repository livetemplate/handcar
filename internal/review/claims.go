package review

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
)

// What does a document claim, and what would a reader ask about it (#431)? The Claims
// view lists the numbers and the facts that the document rests on. Those with a
// problem come first: no source, no comparison, or another place that disagrees. A
// reader that has not seen the work makes the list (readerdesk.go).
//
// The reviewer starts the list for a document. Then each batch that changes the text
// has it read again, until the reviewer stops that.

// ClaimsCheckID is the check that a claim with a problem fails.
const ClaimsCheckID = "claims"

// ClaimsFileName is SERVER-owned: the claims of each document.
const ClaimsFileName = "claims.json"

// ClaimList is the claims of one document.
type ClaimList struct {
	On   bool          `json:"on"`             // read it again when the text changes
	Read string        `json:"read,omitempty"` // the hash of the text that was read
	By   string        `json:"by,omitempty"`
	At   string        `json:"at,omitempty"`
	Rows []plain.Claim `json:"rows,omitempty"`
	Ask  string        `json:"ask,omitempty"` // the question that the agent has
}

func claimsPath(csvPath string) string { return filepath.Join(filepath.Dir(csvPath), ClaimsFileName) }

func loadClaims(csvPath string) map[string]*ClaimList {
	return library.ReadJSON[map[string]*ClaimList](claimsPath(csvPath))
}

func editClaims(csvPath, file string, fn func(l *ClaimList)) error {
	return library.EditJSON(filepath.Dir(csvPath), claimsPath(csvPath), func(all *map[string]*ClaimList) (bool, error) {
		if *all == nil {
			*all = map[string]*ClaimList{}
		}
		if (*all)[file] == nil {
			(*all)[file] = &ClaimList{}
		}
		fn((*all)[file])
		return true, nil
	})
}

func saveClaims(csvPath, file, hash, by string, rows []plain.Claim) error {
	return editClaims(csvPath, file, func(l *ClaimList) {
		l.Read, l.By, l.At, l.Rows = hash, by, time.Now().UTC().Format(time.RFC3339), rows
	})
}

// AnswerClaims keeps the answer of a reader that the agent started, about a document
// whose text is doc now, and returns how many claims it has.
func AnswerClaims(csvPath, file, doc, answer string) (int, error) {
	l := loadClaims(csvPath)[file]
	if l == nil || l.Ask == "" {
		return 0, fmt.Errorf("no question is open for %s", file)
	}
	rows, err := plain.ReadClaims(answer, l.Ask, doc)
	if err != nil {
		return 0, err
	}
	if err := saveClaims(csvPath, file, l.Ask, readByAgent, rows); err != nil {
		return 0, err
	}
	removeQuestion(csvPath, l.Ask)
	return len(rows), nil
}

// ---- the view ----

// ClaimsView is what is known of the claims of the open document.
type ClaimsView struct {
	On      bool       `json:"on"`
	Behind  bool       `json:"behind"` // the text is another one than was read
	Read    bool       `json:"read"`   // it was read at least once
	Running bool       `json:"running"`
	Asked   bool       `json:"asked"` // the agent has the question
	ByAgent bool       `json:"by_agent"`
	Auto    bool       `json:"auto"` // handcar can start a reader itself
	Err     string     `json:"err"`
	Bad     []ClaimRow `json:"bad"` // with a problem that is not ignored
	Fine    []ClaimRow `json:"fine"`
}

// ClaimRow is one claim, with its place in the text on screen.
type ClaimRow struct {
	plain.Claim
	Key       string         `json:"key"`
	At        checks.Finding `json:"at"`   // no line when the words are not in the text now
	Else      checks.Finding `json:"else"` // of the words that it disagrees with
	Section   string         `json:"section"`
	ElseIn    string         `json:"else_in"`
	Index     int            `json:"index"` // of its finding, -1 for none
	Ignored   bool           `json:"ignored"`
	Queued    bool           `json:"queued"`
	Comments  int            `json:"comments"`
	Composing bool           `json:"composing"`
}

// Gone reports whether the sentence of the claim changed after it was read.
func (r ClaimRow) Gone() bool { return r.At.Line == 0 }

// Count is how many claims the list has.
func (v *ClaimsView) Count() int { return len(v.Bad) + len(v.Fine) }

// Text is what stands above the list.
func (v *ClaimsView) Text() string {
	switch {
	case v.Running:
		return "A new reader is reading the document. This takes about a minute."
	case v.Asked:
		return "Your agent has the request to start a reader."
	case v.Err != "":
		return "The claims are not listed: " + strings.TrimRight(v.Err, ".") + "."
	case !v.Read:
		return "A new reader lists the numbers and facts of this document, and marks those that a reader would question. It uses your Claude Code account."
	}
	s := fmt.Sprintf("%d claim%s found, %d with a problem. The reader can miss some.", v.Count(), plural(v.Count()), len(v.Bad))
	if v.ByAgent {
		s += " Your agent started the reader."
	}
	if v.Behind {
		s += " The text changed after this list."
	}
	return s
}

// CanList reports whether the button to list the claims is there.
func (v *ClaimsView) CanList() bool {
	return !v.Running && !v.Asked && (!v.Read || v.Behind || v.Err != "" || (v.Auto && !v.On))
}

// ListLabel is what that button says.
func (v *ClaimsView) ListLabel() string {
	switch {
	case !v.Read || v.Err != "":
		return "List the claims"
	case v.Behind:
		return "Read it again"
	}
	return "Follow my edits"
}

// ShowClaims reports whether the Claims view is on.
func (s HandcarState) ShowClaims() bool {
	return s.Claims && s.ShowRenderedMarkdown() && !s.ShowEdit() && !s.ViewingVersion
}

// CanListClaims: there is an agent, or a reader, and the reviewer is not a guest.
func (s HandcarState) CanListClaims() bool { return s.AgentMode && !s.Guest() && !s.ViewingVersion }

// ClaimComposing reports whether a comment on a claim is being written in the view.
func (s HandcarState) ClaimComposing() bool {
	return s.ShowClaims() && s.CommentMode == commentKindText && s.SelectionAnchor > 0
}

// ClaimsPanel is the Claims view, nil when it is not on.
func (s HandcarState) ClaimsPanel() *ClaimsView {
	if !s.ShowClaims() {
		return nil
	}
	v := ClaimsView{}
	if s.ClaimsKnown != nil {
		v = *s.ClaimsKnown
	}
	queued := s.queuedFindings()
	dress := func(rows []ClaimRow) []ClaimRow {
		rows = slices.Clone(rows)
		for i := range rows {
			r := &rows[i]
			if r.Gone() {
				continue
			}
			r.Queued = r.Index >= 0 && queued[findingKey(s.SelectedFile, checks.Finding{Key: r.Key}, ClaimsCheckID)]
			r.Composing = s.CommentMode == commentKindText && s.SelectionAnchor == r.At.Line && s.SelectionEnd == r.At.EndLine &&
				s.SelectionFromCol == r.At.FromCol && s.SelectionToCol == r.At.ToCol
			for _, cm := range s.Comments {
				if cm.File == s.SelectedFile && !cm.Resolved && cm.FromLine == r.At.Line && cm.ToLine == r.At.EndLine && cm.FromCol == r.At.FromCol && cm.ToCol == r.At.ToCol {
					r.Comments++
				}
			}
		}
		return rows
	}
	v.Bad, v.Fine = dress(v.Bad), dress(v.Fine)
	return &v
}

// claimsResult is the check of the claims of a document, as the other checks are, and
// what the view shows. ok is false when nobody asked for them.
func (c *HandcarController) claimsResult(file string, doc outlineDoc) (res checks.Result, view ClaimsView, ok bool) {
	if c.CSVPath == "" {
		return res, view, false
	}
	l := loadClaims(c.CSVPath)[file]
	if l == nil {
		return res, view, false
	}
	view = ClaimsView{Auto: c.Reader != nil, On: l.On && c.Reader != nil, Read: l.Read != "", ByAgent: l.By == readByAgent}
	view.Behind = view.Read && l.Read != plain.ClaimsHash(strings.Join(doc.lines, "\n"))
	view.Running, view.Err = c.readers.state(claimsKey(file))
	view.Asked = l.Ask != "" && l.Ask != l.Read && c.agentHasQuestion(csv.RequestClaims, file)
	res = checks.Result{ID: ClaimsCheckID, Name: "Claims", Type: "claims", Level: checks.LevelWarning, Source: checks.SourceGuide, Category: "Claims",
		Description: "A reader that has not seen the work lists the numbers and facts of the document, and marks those with no source or comparison and those that disagree. It can miss some.", Status: checks.StatusPass}
	if view.ByAgent {
		res.Description += " handcar could start no reader here: your agent did."
	}
	dismissed := c.dismissals()
	find := func(quote string) (checks.Finding, string) {
		if quote == "" || len(doc.lines) == 0 {
			return checks.Finding{}, ""
		}
		f := placeQuote(quote, doc.lines, 1, len(doc.lines))
		if f.ToCol == 0 && f.FromCol == 0 { // not there any more
			return checks.Finding{}, ""
		}
		in := ""
		for _, s := range doc.sections {
			if s.from <= f.Line {
				in = normLine(s.Heading)
			}
		}
		return f, in
	}
	for _, cl := range l.Rows {
		r := ClaimRow{Claim: cl, Index: -1}
		r.At, r.Section = find(cl.Quote)
		r.Else, r.ElseIn = find(cl.Other)
		text := ""
		if !r.Gone() {
			text = strings.Join(doc.lines[r.At.Line-1:r.At.EndLine], "\n")
		}
		r.Key = fmt.Sprintf("%08x%08x", hash32(normLine(text)), hash32(cl.Quote+"\x00"+strings.Join(cl.Problems, ",")))
		if len(cl.Problems) == 0 || r.Gone() {
			view.Fine = append(view.Fine, r)
			continue
		}
		f := r.At
		f.Severity, f.Match, f.Key = checks.LevelWarning, cl.Quote, r.Key
		f.Message = fmt.Sprintf("“%s”: %s.", normLine(cl.Quote), strings.Join(cl.Problems, ", "))
		if cl.Why != "" {
			f.Message += " " + sentence(cl.Why)
		}
		if cl.Other != "" {
			f.Message += fmt.Sprintf(" The other place: “%s”", normLine(cl.Other))
		}
		res.Findings = append(res.Findings, f)
		if r.Ignored = ignored(dismissed, file, ClaimsCheckID, f); r.Ignored {
			view.Fine = append(view.Fine, r)
		} else {
			r.Index = len(view.Bad) // the page drops the ignored ones
			view.Bad = append(view.Bad, r)
		}
	}
	// A place that disagrees costs the most.
	slices.SortStableFunc(view.Bad, func(a, b ClaimRow) int { return claimRank(a) - claimRank(b) })
	switch {
	case len(view.Bad) > 0:
		res.Status = checks.StatusFail
	case view.Running || view.Asked:
		res.Status = checks.StatusRunning
	case view.Err != "":
		res.Status, res.Err = checks.StatusError, view.Err
	case !view.Read || view.Behind:
		res.Status = checks.StatusNotRun
	}
	return res, view, view.On || view.Read
}

func claimRank(r ClaimRow) int {
	return slices.Index([]string{plain.Disagrees, plain.NoSource, plain.NoComparison}, r.Problems[0])
}

// applyClaims reads the claims of the document on screen.
func (c *HandcarController) applyClaims(state *HandcarState) {
	state.ClaimsKnown, state.ClaimsSeen = nil, ""
	if c.CSVPath == "" {
		return
	}
	state.ClaimsSeen = statusFingerprint(claimsPath(c.CSVPath))
	if !state.IsMarkdown() || state.ViewingVersion {
		return
	}
	if _, view, ok := c.claimsResult(state.CurrentDiff.Path, newOutlineDoc(state.CurrentDiff)); ok || view.Running || view.Asked || view.Err != "" {
		state.ClaimsKnown = &view
	}
}

// ---- the run ----

// claimsKey names the reading of a document's claims for the worker.
func claimsKey(file string) string { return "claims\x00" + file }

// claimsQuestion is the question about a document whose claims are due, or nil.
func (c *HandcarController) claimsQuestion(file string, now bool) (*readerQuestion, error) {
	l := loadClaims(c.CSVPath)[file]
	if l == nil || (!now && (!l.On || !c.readers.quiet.Load() || slices.Contains(loadUIPrefs(c.UIPrefsPath).DisabledChecks, ClaimsCheckID))) {
		return nil, nil
	}
	text, err := c.readDocument(file)
	if err != nil || strings.TrimSpace(text) == "" {
		return nil, err
	}
	text = strings.Join(splitLines(text), "\n")
	hash := plain.ClaimsHash(text)
	if hash == l.Read {
		return nil, nil
	}
	return &readerQuestion{
		file: file, hash: hash, task: plain.ClaimsTask(text),
		request: csv.RequestClaims,
		asks:    fmt.Sprintf("Have a new reader list the claims of %q.", file),
		command: "claims",
		save: func(answer, by string) error {
			rows, err := plain.ReadClaims(answer, hash, text)
			if err != nil {
				return badAnswer{err}
			}
			return saveClaims(c.CSVPath, file, hash, by, rows)
		},
		asked: func() error { return editClaims(c.CSVPath, file, func(l *ClaimList) { l.Ask = hash }) },
	}, nil
}

// readClaims has a document read until its claims are those of the text on disk.
func (c *HandcarController) readClaims(ctx context.Context, file string, now bool) error {
	return c.readUntilDone(ctx, claimsKey(file), file, now, c.claimsQuestion)
}

// ---- actions ----

// ListClaims has the claims of the open document listed, and again after each batch
// that changes the text.
func (c *HandcarController) ListClaims(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.IsMarkdown() || !state.CanListClaims() {
		return state, nil
	}
	file := state.CurrentDiff.Path
	if err := editClaims(c.CSVPath, file, func(l *ClaimList) { l.On = c.Reader != nil }); err != nil {
		return state, err
	}
	q, err := c.claimsQuestion(file, true)
	running, failed := c.readers.state(claimsKey(file))
	switch {
	case err != nil || q == nil || running || c.agentHasQuestion(csv.RequestClaims, file):
	case c.Reader != nil && failed == "":
		c.readers.call(claimsKey(file))
	default:
		state, err = c.askAgentForReader(state, *q)
	}
	c.reapplyChecks(&state)
	return state, err
}

// StopClaims leaves the list as it is: later batches start no reader for it.
func (c *HandcarController) StopClaims(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.IsMarkdown() {
		return state, nil
	}
	err := editClaims(c.CSVPath, state.CurrentDiff.Path, func(l *ClaimList) { l.On = false })
	c.reapplyChecks(&state)
	return state, err
}

// claimAt is the row that a button in the view is on.
func (s HandcarState) claimAt(ctx *livetemplate.Context) (ClaimRow, bool) {
	if v := s.ClaimsKnown; v != nil {
		for _, r := range append(slices.Clone(v.Bad), v.Fine...) {
			if r.Key == ctx.GetString("claim") && !r.Gone() {
				return r, true
			}
		}
	}
	return ClaimRow{}, false
}

// CommentOnClaim opens the comment box under a row, for the words of the claim.
func (c *HandcarController) CommentOnClaim(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	r, ok := state.claimAt(ctx)
	if !ok {
		return state, nil
	}
	startTextComment(&state, r.At.Line, r.At.EndLine, "new", r.At.FromCol, r.At.ToCol, findingSnippet(state.CurrentDiff, r.At))
	return state, nil
}

// ReadClaim opens the Preview at a claim, or at the place that it disagrees with.
func (c *HandcarController) ReadClaim(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	r, ok := state.claimAt(ctx)
	if !ok {
		return state, nil
	}
	line := r.At.Line
	if ctx.GetString("place") == "other" && r.Else.Line > 0 {
		line = r.Else.Line
	}
	block, ok := state.blockAt(line)
	if !ok {
		return state, nil
	}
	return c.readBlock(state, block), nil
}

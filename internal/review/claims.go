package review

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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
	On   bool         `json:"on"`             // read it again when the text changes
	Read string       `json:"read,omitempty"` // the hash of the text that was read
	By   string       `json:"by,omitempty"`
	At   string       `json:"at,omitempty"`
	Rows []savedClaim `json:"rows,omitempty"`
	// Missed is the lines with a number that the reader said nothing about.
	Missed []int  `json:"missed,omitempty"`
	Ask    string `json:"ask,omitempty"` // the question that the agent has
}

// savedClaim is a claim, and the sentence that it was in when the text was read.
type savedClaim struct {
	plain.Claim
	In string `json:"in,omitempty"` // a hash
	// ID names the claim from one reading to the next, also when the next reader takes
	// a few words more or less (nameClaims). Queue and Ignore go by it.
	ID string `json:"id"`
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

// saveClaims keeps an answer about doc, and returns how many claims it has.
func saveClaims(csvPath, file, hash, by, doc, answer string) (int, error) {
	claims, missed, err := plain.ReadClaims(answer, hash, doc)
	if err != nil {
		return 0, badAnswer{err}
	}
	lines := splitLines(strings.ReplaceAll(doc, "\r\n", "\n"))
	rows := make([]savedClaim, 0, len(claims))
	for _, cl := range claims {
		at, _ := placeClaim(cl.Quote, lines)
		rows = append(rows, savedClaim{Claim: cl, In: sentenceHash(lines, at)})
	}
	return len(rows), editClaims(csvPath, file, func(l *ClaimList) {
		nameClaims(rows, l.Rows, lines)
		l.Read, l.By, l.At, l.Rows, l.Missed = hash, by, time.Now().UTC().Format(time.RFC3339), rows, missed
	})
}

// placeClaim finds the words of a claim. ok is false when they are not there.
func placeClaim(quote string, lines []string) (f checks.Finding, ok bool) {
	if quote == "" || len(lines) == 0 {
		return f, false
	}
	if f = placeQuote(quote, lines, 1, len(lines)); f.ToCol == 0 {
		return checks.Finding{}, false
	}
	return f, true
}

var (
	// A line that starts its own block: an item of a list, a row, a heading, a quote.
	blockStart  = regexp.MustCompile(`^\s*([-*+]\s|[|>]|#{1,6}\s|\d+[.)]\s)`)
	headingLine = regexp.MustCompile(`^\s*#{1,6}\s`)
	sentenceEnd = regexp.MustCompile(`[.!?]["')\]*_]*(\s|$)`)
)

// sentenceAt is the sentence that a place is in, on one line. A row of a table is one
// sentence.
func sentenceAt(lines []string, at checks.Finding) string {
	first, last := at.Line-1, at.EndLine-1
	for first > 0 && !blockStart.MatchString(lines[first]) && strings.TrimSpace(lines[first-1]) != "" && !headingLine.MatchString(lines[first-1]) {
		first--
	}
	for last+1 < len(lines) && !headingLine.MatchString(lines[last]) && strings.TrimSpace(lines[last+1]) != "" && !blockStart.MatchString(lines[last+1]) {
		last++
	}
	block := strings.Join(lines[first:last+1], "\n")
	if strings.HasPrefix(strings.TrimSpace(block), "|") {
		return normLine(block)
	}
	// offset is where a place is in the block.
	offset := func(line, col int) int {
		n := 0
		for range col { // not by runes: a byte that is no UTF-8 is one column too
			_, size := utf8.DecodeRuneInString(lines[line-1][n:])
			n += size
		}
		for _, l := range lines[first : line-1] {
			n += len(l) + 1
		}
		return n
	}
	from, end := 0, offset(at.EndLine, at.ToCol)
	if all := sentenceEnd.FindAllStringIndex(block[:offset(at.Line, at.FromCol)], -1); len(all) > 0 {
		from = all[len(all)-1][1]
	}
	to := len(block)
	near := max(from, end-1) // the quote can end with the end of the sentence
	for near > from && !utf8.RuneStart(block[near]) {
		near--
	}
	if m := sentenceEnd.FindStringIndex(block[near:]); m != nil {
		to = near + m[1]
	}
	return normLine(block[from:to])
}

func sentenceHash(lines []string, at checks.Finding) string {
	if at.Line == 0 {
		return ""
	}
	return fmt.Sprintf("%08x", hash32(sentenceAt(lines, at)))
}

// nameClaims names the claims of a new list. One that was in the old list keeps its
// name: the sentence is the same, and the words that the two readers took overlap. A
// place that disagrees is news, also where the reviewer ignored that no source is
// named.
func nameClaims(rows, old []savedClaim, lines []string) {
	disagrees := func(c savedClaim) bool { return slices.Contains(c.Problems, plain.Disagrees) }
	taken := map[string]bool{}
	take := func(same func(a, b savedClaim) bool) {
		for i := range rows {
			for _, o := range old {
				if rows[i].ID == "" && !taken[o.ID] && o.In == rows[i].In && disagrees(o) == disagrees(rows[i]) && same(rows[i], o) {
					rows[i].ID, taken[o.ID] = o.ID, true
				}
			}
		}
	}
	take(func(a, b savedClaim) bool { return normLine(a.Quote) == normLine(b.Quote) })
	take(func(a, b savedClaim) bool {
		x, okX := placeClaim(a.Quote, lines)
		y, okY := placeClaim(b.Quote, lines)
		return okX && okY && before(x.Line, x.FromCol, y.EndLine, y.ToCol) && before(y.Line, y.FromCol, x.EndLine, x.ToCol)
	})
	for i := range rows {
		for n := 0; rows[i].ID == ""; n++ {
			if id := fmt.Sprintf("%08x", hash32(fmt.Sprint(rows[i].In, normLine(rows[i].Quote), disagrees(rows[i]), n))); !taken[id] {
				rows[i].ID, taken[id] = id, true
			}
		}
	}
}

func before(line, col, line2, col2 int) bool { return line < line2 || line == line2 && col < col2 }

// AnswerClaims keeps the answer of a reader that the agent started, about a document
// whose text is doc now, and returns how many claims it has.
func AnswerClaims(csvPath, file, doc, answer string) (int, error) {
	l := loadClaims(csvPath)[file]
	if l == nil || l.Ask == "" {
		return 0, fmt.Errorf("no question is open for %s", file)
	}
	n, err := saveClaims(csvPath, file, l.Ask, readByAgent, doc, answer)
	if err != nil {
		return 0, err
	}
	removeQuestion(csvPath, l.Ask)
	return n, nil
}

// ---- the view ----

// ClaimsView is what is known of the claims of the open document.
type ClaimsView struct {
	On      bool       `json:"on"`
	Can     bool       `json:"can"`    // this person can have the claims listed
	Behind  bool       `json:"behind"` // the text is another one than was read
	Older   bool       `json:"older"`  // the page shows an older text than was read
	Missed  []int      `json:"missed"`
	Read    bool       `json:"read"` // it was read at least once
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
	Changed   bool           `json:"changed"` // the sentence is another one than was read
	Open      bool           `json:"open"`    // it has a problem that is not ignored
	Ignored   bool           `json:"ignored"`
	Queued    bool           `json:"queued"`
	Comments  int            `json:"comments"`
	Composing bool           `json:"composing"`
}

// Gone reports whether the words of the claim are not in the text any more.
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
	case !v.Read && !v.Can:
		return "Nobody had the claims of this document listed."
	case !v.Read:
		s := "A new reader lists the numbers and facts of this document, and marks those that a reader would question."
		if v.Auto {
			return s + " It uses your Claude Code account."
		}
		return s + " Your agent starts it."
	}
	s := fmt.Sprintf("%d claim%s found, %d with a problem. The reader can miss some.", v.Count(), plural(v.Count()), len(v.Bad))
	if v.ByAgent {
		s += " Your agent started the reader."
	}
	if len(v.Missed) > 0 {
		s += " It said nothing about the numbers in " + lineList(v.Missed) + "."
	}
	switch {
	case v.Older:
		s += " This list is for a newer text: refresh to see it."
	case v.Behind:
		s += " The text changed after this list."
	}
	return s
}

// lineList names lines, at most five of them.
func lineList(lines []int) string {
	var b strings.Builder
	for i, n := range lines[:min(len(lines), 5)] {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprint(&b, n)
	}
	if more := len(lines) - 5; more > 0 {
		fmt.Fprintf(&b, " and %d more", more)
	}
	return "line" + plural(len(lines)) + " " + b.String()
}

// CanList reports whether the button to list the claims is there.
func (v *ClaimsView) CanList() bool {
	return v.Can && !v.Running && !v.Asked && !v.Older && (!v.Read || v.Behind || v.Err != "" || (v.Auto && !v.On))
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
	return s.ShowClaims() && s.CommentMode == commentKindText && s.ClaimBox != "" && s.ClaimBox == s.selectionSpan()
}

// selectionSpan names the text that is selected, "" for none.
func (s HandcarState) selectionSpan() string {
	if s.SelectionAnchor == 0 {
		return ""
	}
	return fmt.Sprintf("%s:%d:%d-%d:%d", s.SelectedFile, s.SelectionAnchor, s.SelectionFromCol, s.SelectionEnd, s.SelectionToCol)
}

// ClaimsPanel is the Claims view, nil when it is not on.
func (s HandcarState) ClaimsPanel() *ClaimsView {
	if !s.ShowClaims() {
		return nil
	}
	v := ClaimsView{Auto: s.HasReader}
	if s.ClaimsKnown != nil {
		v = *s.ClaimsKnown
	}
	v.Can = s.CanListClaims()
	queued := s.queuedFindings()
	dress := func(rows []ClaimRow) []ClaimRow {
		rows = slices.Clone(rows)
		for i := range rows {
			r := &rows[i]
			if r.Gone() {
				continue
			}
			r.Queued = r.Open && queued[findingKey(s.SelectedFile, checks.Finding{Key: r.Key}, ClaimsCheckID)]
			r.Composing = s.ClaimComposing() && s.SelectionAnchor == r.At.Line && s.SelectionEnd == r.At.EndLine &&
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
	view.Missed = l.Missed
	view.Behind = view.Read && l.Read != claimsHash(doc.lines)
	view.Running, view.Err = c.readers.state(claimsKey(file))
	if view.Behind || view.Err != "" {
		text, _, _ := c.readDocument(file)
		onDisk := claimsHash(splitLines(text))
		view.Older = view.Behind && l.Read == onDisk
		if l.Read == onDisk || !c.readers.gaveUp(claimsKey(file), onDisk) {
			view.Err = "" // the agent's reader read it after all, or the text is another one now
		}
	}
	view.Asked = l.Ask != "" && l.Ask != l.Read && c.agentHasQuestion(csv.RequestClaims, file)
	res = checks.Result{ID: ClaimsCheckID, Name: "Claims", Type: "claims", Level: checks.LevelWarning, Source: checks.SourceGuide, Category: "Claims",
		Description: "A reader that has not seen the work lists the numbers and facts of the document, and marks those with no source or comparison and those that disagree. It can miss some.", Status: checks.StatusPass}
	if view.ByAgent {
		res.Description += " handcar could start no reader here: your agent did."
	}
	dismissed := c.dismissals()
	section := func(f checks.Finding) string {
		in := ""
		for _, s := range doc.sections {
			if s.from <= f.Line {
				in = normLine(s.Heading)
			}
		}
		return in
	}
	for _, cl := range l.Rows {
		r := ClaimRow{Claim: cl.Claim}
		var found bool
		if r.At, found = placeClaim(cl.Quote, doc.lines); found {
			r.Section = section(r.At)
		}
		if r.Else, found = placeClaim(cl.Other, doc.lines); found {
			r.ElseIn = section(r.Else)
		}
		in := cmp.Or(sentenceHash(doc.lines, r.At), cl.In)
		r.Changed = in != cl.In || r.Gone()
		r.Key = in + cl.ID // an ignore ends when the sentence changes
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
			r.Open = true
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

func claimsHash(lines []string) string { return plain.ClaimsHash(strings.Join(lines, "\n")) }

// agentGaveUpReading reports whether the agent is done with a request to start a
// reader, and there is no answer: no file says so.
func (c *HandcarController) agentGaveUpReading(state HandcarState) bool {
	if state.CurrentDiff == nil {
		return false
	}
	file := state.CurrentDiff.Path
	return state.ClaimsKnown != nil && state.ClaimsKnown.Asked && !c.agentHasQuestion(csv.RequestClaims, file) ||
		state.OutlineCheck != nil && state.OutlineCheck.Asked && !c.agentHasQuestion(csv.RequestOutlineCheck, file)
}

// applyClaims reads the claims of the document on screen.
func (c *HandcarController) applyClaims(state *HandcarState) {
	state.ClaimsKnown, state.ClaimsSeen, state.HasReader = nil, "", c.Reader != nil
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
	text, _, err := c.readDocument(file)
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
			_, err := saveClaims(c.CSVPath, file, hash, by, text, answer)
			return err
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
	running, _ := c.readers.state(claimsKey(file))
	switch {
	case err != nil || q == nil || running || c.agentHasQuestion(csv.RequestClaims, file):
	case c.Reader != nil && !c.readers.gaveUp(claimsKey(file), q.hash):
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
	file := state.CurrentDiff.Path
	c.readers.asked(claimsKey(file)) // one that waits for its turn does not start
	err := editClaims(c.CSVPath, file, func(l *ClaimList) { l.On = false })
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
	state.ClaimBox = state.selectionSpan()
	return state, nil
}

// claimFinding is the place of a row among the findings of the check. The row says
// which one it is: while someone types, the check can still show older findings.
func (s HandcarState) claimFinding(ctx *livetemplate.Context) (int, bool) {
	r, ok := s.claimAt(ctx)
	res, has := s.checkResult(ClaimsCheckID)
	if !ok || !has {
		return 0, false
	}
	i := slices.IndexFunc(res.Findings, func(f checks.Finding) bool { return f.Key == r.Key })
	return i, i >= 0
}

// QueueClaim sends the problem of a row to the agent.
func (c *HandcarController) QueueClaim(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	i, ok := state.claimFinding(ctx)
	if !ok {
		return state, nil
	}
	return c.queueFinding(state, state.SelectedFile, ClaimsCheckID, i)
}

// IgnoreClaim hides the problem of a row until its sentence changes.
func (c *HandcarController) IgnoreClaim(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	i, ok := state.claimFinding(ctx)
	if !ok {
		return state, nil
	}
	return c.dismissFinding(state, state.SelectedFile, ClaimsCheckID, i)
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

package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/livetemplate/livetemplate"

	"github.com/livetemplate/handcar/csv"
	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
)

// Does each section still say what the reviewer's line for it says? The lines are
// those that the reviewer sent (OutlineItem.Wants). After each batch of the agent's
// edits a reader that has not seen the work compares them with the document.
//
// An answer is kept by the text that was read and the line that it was compared
// with. So one is never shown for another text, and nothing is read twice.

// OutlineCheckID is the check that a section which does not say its line fails.
const OutlineCheckID = "your-outline"

// OutlineChecksFileName is SERVER-owned: what readers said, for each document.
const OutlineChecksFileName = "outline-checks.json"

// outlineQuestionPath is the file of a question for a reader that the agent starts.
// Each question has its own: the agent can have one for each document.
func outlineQuestionPath(csvPath, question string) string {
	return filepath.Join(filepath.Dir(csvPath), "outline-question-"+question+".md")
}

// OutlineReader answers a question from its text alone. execrun.ClaudeReader is
// one; this package cannot import it.
type OutlineReader interface {
	Read(ctx context.Context, task string) (string, error)
}

// OutlineChecks is what is known of the lines of one document.
type OutlineChecks struct {
	Answers []OutlineAnswer `json:"answers,omitempty"`
	// Ask and Asked are the question that the agent has, if any.
	Ask   string       `json:"ask,omitempty"`
	Asked []outlineKey `json:"asked,omitempty"`
}

// outlineKey is what an answer is for: hashes of the section with all its parts,
// and of the reviewer's line.
type outlineKey struct {
	Text uint32 `json:"text"`
	Line uint32 `json:"line"`
}

func (k outlineKey) String() string { return fmt.Sprintf("%08x%08x", k.Text, k.Line) }

// OutlineAnswer is what a reader said of one line.
type OutlineAnswer struct {
	outlineKey
	Holds bool   `json:"holds"`
	Says  string `json:"says,omitempty"`
	Why   string `json:"why,omitempty"`
	Quote string `json:"quote,omitempty"`
	By    string `json:"by"` // who read it
	At    string `json:"at"`
}

// Who read a document.
const (
	readByHandcar = "a new reader"
	readByAgent   = "a reader that your agent started"
)

func outlineChecksPath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), OutlineChecksFileName)
}

func loadOutlineChecks(csvPath, file string) *OutlineChecks {
	if k := library.ReadJSON[map[string]*OutlineChecks](outlineChecksPath(csvPath))[file]; k != nil {
		return k
	}
	return &OutlineChecks{}
}

func (k *OutlineChecks) answer(key outlineKey) (OutlineAnswer, bool) {
	for _, a := range slices.Backward(k.Answers) {
		if a.outlineKey == key {
			return a, true
		}
	}
	return OutlineAnswer{}, false
}

// maxOutlineAnswers bounds the answers that are kept for one document. The oldest
// go first.
const maxOutlineAnswers = 200

// saveOutlineAnswers keeps what a reader said of the lines keys.
func saveOutlineAnswers(csvPath, file, by string, keys []outlineKey, said []plain.OutlineVerdict) error {
	at := time.Now().UTC().Format(time.RFC3339)
	return editOutlineChecks(csvPath, file, func(k *OutlineChecks) {
		for i, v := range said {
			k.Answers = slices.DeleteFunc(k.Answers, func(a OutlineAnswer) bool { return a.outlineKey == keys[i] })
			k.Answers = append(k.Answers, OutlineAnswer{outlineKey: keys[i], Holds: v.Holds, Says: v.Says, Why: v.Why, Quote: v.Quote, By: by, At: at})
		}
		k.Answers = k.Answers[max(0, len(k.Answers)-maxOutlineAnswers):]
	})
}

func editOutlineChecks(csvPath, file string, fn func(k *OutlineChecks)) error {
	return library.EditJSON(filepath.Dir(csvPath), outlineChecksPath(csvPath), func(all *map[string]*OutlineChecks) (bool, error) {
		if *all == nil {
			*all = map[string]*OutlineChecks{}
		}
		if (*all)[file] == nil {
			(*all)[file] = &OutlineChecks{}
		}
		fn((*all)[file])
		return true, nil
	})
}

// AnswerOutline keeps the answer of a reader that the agent started, and returns
// how many lines it is about.
func AnswerOutline(csvPath, file, answer string) (int, error) {
	k := loadOutlineChecks(csvPath, file)
	if k.Ask == "" {
		return 0, fmt.Errorf("no question is open for %s", file)
	}
	said, err := plain.ReadOutlineAnswer(answer, k.Ask, len(k.Asked))
	if err != nil {
		return 0, err
	}
	if err := saveOutlineAnswers(csvPath, file, readByAgent, k.Asked, said); err != nil {
		return 0, err
	}
	_ = os.Remove(outlineQuestionPath(csvPath, k.Ask))
	return len(said), nil
}

// ---- the lines ----

// wantedLine is one line to compare, with its section as it is now.
type wantedLine struct {
	outlineKey
	name     string // the heading
	where    string // with the headings above it
	wants    string
	from, to int  // its lines, 1-based
	gone     bool // the document does not have the section any more
}

// wantedLines is the reviewer's lines for a document. pending: the agent has the
// outline, so a section that is not there yet is not gone.
func wantedLines(e *OutlineEdit, doc outlineDoc, pending bool) []wantedLine {
	if !e.hasLines() {
		return nil
	}
	sent := e.SentAt != ""
	place, roots := placeItems(e.Items, doc, sent && !e.unchanged(doc)), outRoots(e.Items)
	var out []wantedLine
	for i, it := range e.Items {
		wants := cmp.Or(it.Tried, it.Wants)
		if wants == "" || (sent && roots[i] >= 0) { // a cut that is not sent is only a plan
			continue
		}
		w := wantedLine{wants: wants, name: doc.plain(it.Heading)}
		w.where = w.name
		w.Line = hash32(normLine(wants))
		if k := place[i]; k >= 0 {
			s := doc.sections[k]
			w.name, w.from, w.to = normLine(s.Heading), s.from, min(s.To, len(doc.lines))
			w.where = strings.Join(append(slices.Clone(s.Path), w.name), " > ")
			own := make([]string, 0, w.to-w.from+1)
			for _, l := range doc.lines[w.from-1 : w.to] {
				own = append(own, strings.TrimRight(l, " \t\r"))
			}
			w.Text = hash32(strings.TrimRight(strings.Join(own, "\n"), "\n"))
		} else if pending || (it.Was == nil && !sent) {
			continue
		} else {
			w.gone = true
			w.Text = hash32("gone " + w.name)
		}
		out = append(out, w)
	}
	for _, it := range e.Gone {
		w := wantedLine{wants: it.Wants, name: doc.plain(it.Heading), gone: true}
		w.where, w.outlineKey = w.name, outlineKey{Text: hash32("gone " + w.name), Line: hash32(normLine(it.Wants))}
		out = append(out, w)
	}
	return out
}

func (e *OutlineEdit) hasLines() bool {
	return e != nil && (len(e.Gone) > 0 || slices.ContainsFunc(e.Items, func(it OutlineItem) bool { return it.Wants != "" || it.Tried != "" }))
}

// ---- what the page shows ----

// OutlineCheck is what is known of the reviewer's lines of the open document.
type OutlineCheck struct {
	Marks   map[int]OutlineMark `json:"marks"`   // by the line of the heading
	Missing int                 `json:"missing"` // lines that nobody compared with this text
	Failing int                 `json:"failing"`
	Running bool                `json:"running"`
	Asked   bool                `json:"asked"`    // the agent has the question
	ByAgent bool                `json:"by_agent"` // the agent started a reader
	Err     string              `json:"err"`
}

// outlineLines is what is known of the reviewer's lines, nil when there is none or
// the check is off.
func (s HandcarState) outlineLines() *OutlineCheck {
	if s.checkDisabled(OutlineCheckID) {
		return nil
	}
	return s.OutlineCheck
}

// OutlineMark is the reviewer's line of one section, and whether the section says it.
type OutlineMark struct {
	Wants string `json:"wants"`
	Holds bool   `json:"holds"`
	Fails bool   `json:"fails"`
	Why   string `json:"why"`
	By    string `json:"by"`
}

func (k *OutlineCheck) canRun() bool { return k.Missing > 0 && !k.Running && !k.Asked }

// text is what the bar above the Outline says of the lines, or "".
func (k *OutlineCheck) text() string {
	by := ""
	if k.ByAgent {
		by = " Your agent started the reader."
	}
	switch {
	case k.Running:
		return "A new reader is comparing the document with your lines."
	case k.Asked && k.Missing > 0:
		return "Your agent has the question whether the document says your lines."
	case k.Err != "" && k.Missing > 0:
		return "Your lines are not compared: " + strings.TrimRight(k.Err, ".") + "."
	case k.Failing > 0:
		return fmt.Sprintf("%d section%s not say your line. See Checks.", k.Failing, map[bool]string{true: " does", false: "s do"}[k.Failing == 1]) + by
	case k.Missing > 0:
		return fmt.Sprintf("%d of your lines %s not compared with this text.", k.Missing, map[bool]string{true: "is", false: "are"}[k.Missing == 1])
	}
	return strings.TrimSpace(by)
}

// outlineResult is the check of the reviewer's lines of a document, as the other
// checks are, and what the Outline shows of it. ok is false when there is no line.
func (c *HandcarController) outlineResult(file string, doc outlineDoc) (res checks.Result, view OutlineCheck, ok bool) {
	if c.CSVPath == "" {
		return res, view, false
	}
	e := loadOutlineEdits(c.CSVPath)[file]
	pending := false
	if e != nil && e.SentAt != "" {
		_, pending = c.outlineRequest(e.Request)
	}
	lines := wantedLines(e, doc, pending)
	if len(lines) == 0 {
		return res, view, false
	}
	res = checks.Result{ID: OutlineCheckID, Name: "Your outline", Type: "outline", Level: checks.LevelWarning, Source: checks.SourceGuide,
		Category: "Outline", Description: "A reader that has not seen the work compares each section with the line that you wrote for it in the Outline.", Status: checks.StatusPass}
	known := loadOutlineChecks(c.CSVPath, file)
	view.Marks = map[int]OutlineMark{}
	view.Running, view.Err = c.outlineRuns.state(file)
	dismissed := c.dismissals()
	for _, w := range lines {
		if w.gone {
			f := checks.Finding{Line: 1, EndLine: 1, Severity: checks.LevelWarning, Match: w.name, Key: w.String(),
				Message: fmt.Sprintf("The section “%s” is not in the document any more. Your line for it: %s", w.name, w.wants)}
			res.Findings = append(res.Findings, f)
			if !ignored(dismissed, file, f) {
				view.Failing++
			}
			continue
		}
		m := OutlineMark{Wants: w.wants}
		a, said := known.answer(w.outlineKey)
		switch {
		case !said:
			view.Missing++
		case a.Holds:
			m.Holds, m.By = true, a.By
			view.ByAgent = view.ByAgent || a.By == readByAgent
		default:
			view.ByAgent = view.ByAgent || a.By == readByAgent
			f := placeQuote(a.Quote, doc.lines, w.from, w.to)
			f.Severity, f.Match, f.Key = checks.LevelWarning, w.name, w.String()
			f.Message = fmt.Sprintf("“%s” must say: %s", w.name, sentence(w.wants))
			if a.Why != "" {
				f.Message += " " + sentence(a.Why)
			}
			if a.Says != "" {
				f.Message += " It says now: " + sentence(a.Says)
			}
			res.Findings = append(res.Findings, f)
			if !ignored(dismissed, file, f) {
				view.Failing++
				m.Fails, m.Why, m.By = true, a.Why, a.By
			}
		}
		view.Marks[w.from] = m
	}
	view.Asked = known.Ask != "" && view.Missing > 0 && c.outlineAsked(file)
	if view.ByAgent {
		res.Description += " handcar could start no reader here: your agent did."
	}
	switch {
	case view.Failing > 0: // an ignored one does not hide that a line is not compared
		res.Status = checks.StatusFail
	case view.Missing > 0 && (view.Running || view.Asked):
		res.Status = checks.StatusRunning
	case view.Missing > 0 && view.Err != "":
		res.Status, res.Err = checks.StatusError, view.Err
	case view.Missing > 0:
		res.Status = checks.StatusNotRun
	}
	return res, view, true
}

// outlineAsked reports whether the agent has a question about the lines.
func (c *HandcarController) outlineAsked(file string) bool {
	all := c.loadCommentsFromDisk()
	applyProcessedMarks(all, c.CSVPath)
	return slices.ContainsFunc(all, func(cm Comment) bool {
		return cm.Request == csv.RequestOutlineCheck && cm.File == file && !cm.Resolved && !cm.Processed
	})
}

// sentence ends a text as one.
func sentence(s string) string {
	if strings.ContainsAny(s[max(0, len(s)-1):], ".!?") {
		return s
	}
	return s + "."
}

func ignored(dismissed map[string]Dismissal, file string, f checks.Finding) bool {
	_, ok := dismissed[dismissalFor(file, OutlineCheckID, f, nil).key()]
	return ok
}

// placeQuote is where a quote stands in the lines from..to, whatever the space
// between its words, or the heading on line from when it is not there.
func placeQuote(quote string, lines []string, from, to int) checks.Finding {
	words := strings.Fields(quote)
	if len(words) > 0 {
		for i, w := range words {
			words[i] = regexp.QuoteMeta(w)
		}
		text := strings.Join(lines[from-1:to], "\n")
		if at := regexp.MustCompile(strings.Join(words, `\s+`)).FindStringIndex(text); at != nil {
			spot := func(n int) (line, col int) {
				before := text[:n]
				return from + strings.Count(before, "\n"), utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:])
			}
			var f checks.Finding
			f.Line, f.FromCol = spot(at[0])
			f.EndLine, f.ToCol = spot(at[1])
			return f
		}
	}
	return checks.Finding{Line: from, EndLine: from}
}

// applyOutlineCheck reads what is known of the lines of the document on screen.
func (c *HandcarController) applyOutlineCheck(state *HandcarState) {
	state.OutlineCheck, state.OutlineChecksSeen = nil, ""
	if c.CSVPath == "" {
		return
	}
	state.OutlineChecksSeen = statusFingerprint(outlineChecksPath(c.CSVPath))
	if !state.IsMarkdown() || state.ViewingVersion {
		return
	}
	if _, view, ok := c.outlineResult(state.CurrentDiff.Path, newOutlineDoc(state.CurrentDiff)); ok {
		state.OutlineCheck = &view
	}
}

// ---- the run ----

// outlineRuns is the one worker that has documents read, and what it is doing.
type outlineRuns struct {
	mu    sync.Mutex
	wake  chan struct{}
	now   map[string]bool // Check now was pressed for these
	reads string          // the document that is being read
	errs  map[string]string
	// failed is the question that got no answer: it is not asked again by itself.
	failed map[string]string
	// quiet: neither the agent nor the reviewer is in the middle of a change.
	quiet atomic.Bool
}

func (r *outlineRuns) woken() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	return r.wake
}

// call wakes the worker. file is one to compare now, or "" for each one that is due.
func (r *outlineRuns) call(file string) {
	wake := r.woken()
	if file != "" {
		r.mu.Lock()
		if r.now == nil {
			r.now = map[string]bool{}
		}
		r.now[file] = true
		r.mu.Unlock()
	}
	select {
	case wake <- struct{}{}:
	default: // it is awake, and looks again when it is done
	}
}

func (r *outlineRuns) state(file string) (running bool, err string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads == file && file != "", r.errs[file]
}

// asked reports, once, whether Check now was pressed for file.
func (r *outlineRuns) asked(file string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	was := r.now[file]
	delete(r.now, file)
	return was
}

// set notes that a document is being read (reads), or how that ended: question is
// what was asked.
func (r *outlineRuns) set(reads, file, question string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = reads
	if r.errs == nil {
		r.errs, r.failed = map[string]string{}, map[string]string{}
	}
	delete(r.errs, file)
	delete(r.failed, file)
	if err != nil {
		r.errs[file], r.failed[file] = err.Error(), question
	}
}

func (r *outlineRuns) gaveUp(file, question string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed[file] == question
}

// outlineTick tells the worker whether the document is at rest. The watcher calls it
// on every tick: there is no one sign that a batch has ended, so it is each time
// that this becomes so, and each sign of the agent's while it is. Without a reader
// the worker only saves where the sections went.
func (c *HandcarController) outlineTick(quiet, signal bool) {
	was := c.outlineRuns.quiet.Swap(quiet)
	if quiet && (!was || signal) {
		c.outlineRuns.call("")
	}
}

// RunOutlineChecks has the documents read whose lines are due, one at a time, until
// ctx ends.
func (c *HandcarController) RunOutlineChecks(ctx context.Context) {
	wake := c.outlineRuns.woken()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		var files []string
		for file := range loadOutlineEdits(c.CSVPath) {
			files = append(files, file)
		}
		slices.Sort(files)
		for _, file := range files {
			if err := c.compareOutline(ctx, file, c.outlineRuns.asked(file)); err != nil && ctx.Err() == nil {
				slog.Warn("compare the document with the reviewer's lines", "file", file, "err", err)
			}
			if ctx.Err() != nil {
				return
			}
		}
	}
}

// compareOutline has a document read until each of its lines has an answer for the
// text on disk.
func (c *HandcarController) compareOutline(ctx context.Context, file string, now bool) error {
	for ctx.Err() == nil {
		keys, lines, text, err := c.outlineDue(file, now)
		question := plain.OutlineHash(lines, text)
		if err != nil || len(keys) == 0 || c.OutlineReader == nil || (!now && (c.outlineRuns.gaveUp(file, question) || c.outlineAsked(file))) {
			return err
		}
		c.outlineRuns.set(file, file, "", nil)
		c.broadcastChecksSoon()
		said, err := askOutlineReader(ctx, c.OutlineReader, lines, text)
		if err == nil {
			err = saveOutlineAnswers(c.CSVPath, file, readByHandcar, keys, said)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.outlineRuns.set("", file, question, err)
		c.broadcastChecksSoon()
		if err != nil {
			return err
		}
		now = false // one press is one reading: what changed meanwhile waits for its turn
	}
	return nil
}

func askOutlineReader(ctx context.Context, r OutlineReader, lines []plain.OutlineLine, text string) (said []plain.OutlineVerdict, err error) {
	task, hash := plain.OutlineTask(lines, text), plain.OutlineHash(lines, text)
	for range 2 {
		var answer string
		if answer, err = r.Read(ctx, task); err != nil {
			return nil, err
		}
		if said, err = plain.ReadOutlineAnswer(answer, hash, len(lines)); err == nil {
			return said, nil
		}
	}
	return nil, err
}

// outlineDue is the lines of a document that have no answer for the text on disk.
// now: the reviewer asks, so it does not matter whether the agent is done.
func (c *HandcarController) outlineDue(file string, now bool) (keys []outlineKey, lines []plain.OutlineLine, text string, err error) {
	if !now && !c.outlineRuns.quiet.Load() {
		return nil, nil, "", nil
	}
	full, err := gitdiff.ResolveWithin(c.RepoPath, file)
	if err != nil {
		return nil, nil, "", err
	}
	data, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, "", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	text = string(data)
	doc := newOutlineDoc(textDiff(text))
	e, err := c.followOutline(file, doc)
	if err != nil || e == nil || slices.Contains(loadUIPrefs(c.UIPrefsPath).DisabledChecks, OutlineCheckID) {
		return nil, nil, "", err
	}
	if e.SentAt != "" && !now {
		if _, queued := c.outlineRequest(e.Request); queued {
			return nil, nil, "", nil // the agent did not say yet that it is done
		}
	}
	known := loadOutlineChecks(c.CSVPath, file)
	for _, w := range wantedLines(e, doc, false) {
		if _, said := known.answer(w.outlineKey); said || w.gone {
			continue
		}
		keys = append(keys, w.outlineKey)
		lines = append(lines, plain.OutlineLine{Section: w.where, Wants: w.wants})
	}
	return keys, lines, text, nil
}

// followOutline saves where the sections of an outline went, and returns it. A
// section is found by what it was: after some batches that nobody noted, one that
// got a new heading and a new text would not be.
func (c *HandcarController) followOutline(file string, doc outlineDoc) (*OutlineEdit, error) {
	e := loadOutlineEdits(c.CSVPath)[file]
	if !e.hasLines() || e.SentAt != "" {
		return e, nil
	}
	same := func(a, b OutlineItem) bool {
		return a.ID == b.ID && a.At == b.At && a.Text == b.Text && a.Source == b.Source && a.Lost == b.Lost
	}
	then := *e
	then.sync(doc, false)
	if slices.EqualFunc(e.Items, then.Items, same) && slices.EqualFunc(e.Gone, then.Gone, same) {
		return e, nil
	}
	err := library.EditJSON(filepath.Dir(c.CSVPath), outlineEditsPath(c.CSVPath), func(all *map[string]*OutlineEdit) (bool, error) {
		now := (*all)[file]
		if now == nil || now.SentAt != "" {
			return false, nil
		}
		now.spreadKnown()
		now.sync(doc, false)
		now.packKnown()
		return true, nil
	})
	return loadOutlineEdits(c.CSVPath)[file], err
}

// ---- Check now ----

// CheckOutline has the reviewer's lines compared with the document now, also those
// that were typed and not sent. When handcar can start no reader, the agent is
// asked to start one.
func (c *HandcarController) CheckOutline(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if !state.mayOutline() || state.checkDisabled(OutlineCheckID) {
		return state, nil
	}
	err := c.saveOutline(&state, func(e *OutlineEdit, _ outlineDoc) bool {
		if e.SentAt != "" {
			return false
		}
		state.takeFields(e, ctx)
		e.keepLines(false)
		return true
	})
	if err != nil {
		return state, err
	}
	file := state.CurrentDiff.Path
	keys, lines, text, err := c.outlineDue(file, true)
	_, failed := c.outlineRuns.state(file)
	switch {
	case err != nil:
		return state, err
	case state.OutlineCheck == nil:
		state.Flash = "Write a line for a section first"
	case len(keys) == 0:
		state.Flash = "Each of your lines is compared with this text already"
	case state.OutlineCheck.Running || state.OutlineCheck.Asked:
	case c.OutlineReader != nil && failed == "":
		c.outlineRuns.call(file)
	default:
		state, err = c.askAgentForReader(state, keys, lines, text)
	}
	c.reapplyChecks(&state)
	return state, err
}

// askAgentForReader has the agent start a reader for the question.
func (c *HandcarController) askAgentForReader(state HandcarState, keys []outlineKey, lines []plain.OutlineLine, text string) (HandcarState, error) {
	dir, file, hash := filepath.Dir(c.CSVPath), state.CurrentDiff.Path, plain.OutlineHash(lines, text)
	question := outlineQuestionPath(c.CSVPath, hash)
	if err := library.WriteFileAtomic(question, []byte(plain.OutlineTask(lines, text)), 0o600); err != nil {
		return state, err
	}
	err := editOutlineChecks(c.CSVPath, file, func(k *OutlineChecks) { k.Ask, k.Asked = hash, keys })
	if err != nil {
		return state, err
	}
	return c.queueRequest(state, csv.RequestOutlineCheck, fmt.Sprintf("Have a new reader compare the reviewer's lines with %q. Do not edit the document, and do not answer yourself: you know what the text was meant to say.\n\n"+
		"1. Start a new agent that has not seen this work. Give it the file `%s` and nothing else, with no tools.\n"+
		"2. Save its answer word for word in a file, and send it:\n\n"+
		"       handcar outline --out %s --file ANSWER --answers %s\n\n"+
		"3. If the command says that the answer cannot be used, ask a new reader once more.\n"+
		"4. Then mark this request done. If you can start no reader, say so in a reply and mark it done.",
		file, question, checks.ShellQuote(dir), checks.ShellQuote(file)))
}

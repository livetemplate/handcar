package review

import (
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/livetemplate"
)

// A digest is a question set that lists what was decided without asking the
// reviewer (QuestionSet.Digest). One tap on its card lets every entry stand.
// The reviewer can also open the list, pull an entry out into a question of
// its own, and mark one "You should have asked".

// ShouldHaveAskedFileName is the reviewer's "You should have asked" marks, in
// a review's store (library.AskedMark). The background learner reads it as a
// signal, and the tool that asked reads it to ask more.
const ShouldHaveAskedFileName = library.ShouldHaveAskedFile

// LoadShouldHaveAsked reads the marks that stand in the store whose CSV is csvPath.
func LoadShouldHaveAsked(csvPath string) []library.AskedMark {
	return library.AskedMarks(filepath.Dir(csvPath))
}

// DigestGroupView is the entries of a digest listed under one heading.
type DigestGroupView struct {
	Title   string
	Entries []DigestEntryView
}

// DigestEntryView is one entry as the digest card lists it.
type DigestEntryView struct {
	ID      string
	Text    string
	Alt     string
	Cost    string
	Where   string
	Note    string
	New     bool
	Settled bool
	// Pulled: the entry has a card of its own. Asked: marked "You should have asked".
	Pulled bool
	Asked  bool
}

// digestGroups is set's entries by heading, in the order the headings first appear.
func (s HandcarState) digestGroups(set QuestionSet) []DigestGroupView {
	if len(set.Digest) == 0 {
		return nil
	}
	have := make(map[string]bool, len(s.QuestionSets))
	for _, q := range s.QuestionSets {
		have[q.ID] = true
	}
	var out []DigestGroupView
	at := map[string]int{}
	for _, e := range set.Digest {
		i, ok := at[e.Group]
		if !ok {
			i = len(out)
			at[e.Group] = i
			out = append(out, DigestGroupView{Title: e.Group})
		}
		where := ""
		if e.Set.File != "" && (e.Set.File != set.File || e.Set.FromLine > 0) {
			where = e.Set.File
			if e.Set.FromLine > 0 {
				where += ":" + strconv.Itoa(e.Set.FromLine)
			}
		}
		out[i].Entries = append(out[i].Entries, DigestEntryView{ID: e.Set.ID, Text: e.Text, Alt: e.Alt, Cost: e.Cost, Where: where,
			Note: e.Note, New: e.New, Settled: e.Settled, Pulled: have[e.Set.ID], Asked: s.ShouldHaveAsked[e.Set.ID]})
	}
	return out
}

// digestEntry finds the entry a card's form names.
func digestEntry(state *HandcarState, setID, entryID string) (*QuestionSet, DigestEntry, error) {
	set, err := findQuestionSet(state, setID)
	if err != nil {
		return nil, DigestEntry{}, err
	}
	for _, e := range set.Digest {
		if e.Set.ID == entryID {
			return set, e, nil
		}
	}
	return nil, DigestEntry{}, fmt.Errorf("question set %q lists no entry %q", setID, entryID)
}

// ToggleDigest opens and closes a digest card's list.
func (c *HandcarController) ToggleDigest(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	set, err := findQuestionSet(&state, ctx.GetString("set"))
	if err != nil {
		return state, fmt.Errorf("toggleDigest: %w", err)
	}
	if state.DigestOpen[set.ID] {
		state.DigestOpen = withoutEntry(state.DigestOpen, set.ID)
	} else {
		state.DigestOpen = withEntry(state.DigestOpen, set.ID, true)
	}
	return state, nil
}

// PullOutDigestEntry gives a digest entry a card of its own, on its line, and
// opens it. The entry's question is asked as the tool wrote it; pulled out
// already, its card is only opened.
func (c *HandcarController) PullOutDigestEntry(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	_, e, err := digestEntry(&state, ctx.GetString("set"), ctx.GetString("entry"))
	if err != nil {
		return state, fmt.Errorf("pullOutDigestEntry: %w", err)
	}
	q := NormalizeQuestionSet(e.Set)
	if _, err := findQuestionSet(&state, q.ID); err != nil {
		if err := ValidateQuestionSet(q); err != nil {
			return state, fmt.Errorf("pullOutDigestEntry: %w", err)
		}
		q.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := AppendJSONL(QuestionsPath(c.CSVPath), q); err != nil {
			return state, err
		}
		c.applyQuestions(&state)
	}
	return c.jumpToQuestionSet(state, q)
}

// ShouldHaveAsked marks a digest entry as one the reviewer wanted to be asked
// about, or takes the mark back. It changes nothing about the entry: it tells
// whoever decides the levels that this one was too low.
func (c *HandcarController) ShouldHaveAsked(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	set, e, err := digestEntry(&state, ctx.GetString("set"), ctx.GetString("entry"))
	if err != nil {
		return state, fmt.Errorf("shouldHaveAsked: %w", err)
	}
	id := e.Set.ID
	on := !state.ShouldHaveAsked[id]
	if err := AppendJSONL(filepath.Join(filepath.Dir(c.CSVPath), ShouldHaveAskedFileName), library.AskedMark{ID: id, SetID: set.ID, Text: e.Text, Level: e.Set.Level, At: time.Now().UnixNano(), Undo: !on}); err != nil {
		return state, err
	}
	if on {
		state.ShouldHaveAsked = withEntry(state.ShouldHaveAsked, id, true)
	} else {
		state.ShouldHaveAsked = withoutEntry(state.ShouldHaveAsked, id)
	}
	return state, nil
}

// loadShouldHaveAsked is the marks as the state keeps them.
func loadShouldHaveAsked(csvPath string) map[string]bool {
	marks := LoadShouldHaveAsked(csvPath)
	if len(marks) == 0 {
		return nil
	}
	out := make(map[string]bool, len(marks))
	for _, m := range marks {
		out[m.ID] = true
	}
	return out
}

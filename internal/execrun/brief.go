package execrun

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// The decisions brief: at the code review, exec puts a card on each line that
// needs the reviewer's judgment, asking Fine as is or Change it. It finds some
// lines in the work's diff by itself, by fixed rules, and takes the rest from
// the agent's decisions file. High cards hold the approval until answered; low
// ones can be left. Change it sends the work back to the build.

// BriefCard is one card a code review carries.
type BriefCard struct {
	ID   string `json:"id"`
	Rule string `json:"rule"`
	// Level is high, medium or low. High is what a run saved before levels
	// has instead: only level reads it.
	High  bool   `json:"high,omitempty"`
	Level string `json:"level,omitempty"`
	File  string `json:"file"`
	Line  int    `json:"line,omitempty"` // 0 for the file as a whole
	Side  string `json:"side,omitempty"` // "new" or "old"
	Text  string `json:"text"`
	Agent bool   `json:"agent,omitempty"` // the agent's own words
	// Key is the text of the card's line. The id is made from it and not from
	// the line's number, so a card that moved keeps its answer (and one whose
	// line changed is asked again).
	Key string `json:"key,omitempty"`
	// In is where a finding's line sits: the function or section git names
	// for its hunk. The same text in another function is another card.
	In string `json:"in,omitempty"`
	// Chosen is the reviewer's answer to the plan choice this decision
	// carries out (choices.go): it is theirs, so it is listed as settled.
	Chosen string `json:"chosen,omitempty"`
	// Nth tells apart cards that say the same about the same text of one file.
	Nth int `json:"nth,omitempty"`
	// Of is what the id of a card that lists others is made from: their ids.
	Of string `json:"of,omitempty"`
	// Alt is what the agent did not build, and Cost what building it takes.
	Alt  string `json:"alt,omitempty"`
	Cost string `json:"cost,omitempty"`
	// Note says why a card the reviewer settled is asked again.
	Note string `json:"note,omitempty"`
	// New marks a card no earlier round of this review carried.
	New bool `json:"new,omitempty"`
	// Kind is the kind of high decision the agent says this is (pace.go).
	Kind string `json:"kind,omitempty"`
	// Seen is the content a card handcar made was found in: Around for a card
	// on lines, a file's blob for one about a file, else the work's tree.
	Seen string `json:"seen,omitempty"`
	// Around is the code a finding sits in (around), and Places what a yes to
	// this card settles beside the card: each finding, where it is.
	Around string   `json:"around,omitempty"`
	Places []string `json:"places,omitempty"`
	// Settled marks a digest entry the reviewer already let stand.
	Settled bool `json:"settled,omitempty"`
	// Entries are what a digest card lists: every medium and low card.
	Entries []BriefCard `json:"entries,omitempty"`
}

const (
	briefFine   = "Fine as is"
	briefChange = "Change it"
	// briefMax is how many high cards a code review carries; past it, the rest
	// go into one card that lists them.
	briefMax = 6
	// digestRule names the one card that lists what was decided without asking.
	digestRule = "decided for you"
	// followUpFile is where the agent lists work the reviewer split off.
	followUpFile = "follow-up.md"
)

// level is the card's level; a card saved before levels is high or medium.
func (c BriefCard) level() string {
	switch {
	case c.Level != "":
		return c.Level
	case c.High:
		return review.LevelHigh
	}
	return review.LevelMedium
}

// high reports whether the card stands alone and holds the approval.
func (c BriefCard) high() bool { return c.level() == review.LevelHigh }

// where is the card's place, as file or file:line.
func (c BriefCard) where() string {
	if c.Line > 0 {
		return c.File + ":" + strconv.Itoa(c.Line)
	}
	return c.File
}

// fixedLabel reports whether s reads as one of a card's own labels.
func fixedLabel(s string) bool {
	s = strings.TrimSpace(s)
	return strings.EqualFold(s, briefFine) || strings.EqualFold(s, briefChange)
}

// upperFirst is s with its first letter in upper case.
func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

var (
	testFileRE   = regexp.MustCompile(`(_test\.go|\.test\.[a-z]+|\.spec\.[a-z]+)$|(^|/)test_[^/]*\.py$`)
	skipRE       = regexp.MustCompile(`t\.Skip\(|\.skip\(|\bxit\(|@pytest\.mark\.skip`)
	assertRE     = regexp.MustCompile(`\bassert|\bexpect\(|\brequire\.|\bt\.(Error|Fatal)|\.should\b`)
	suppressRE   = regexp.MustCompile(`//\s*nolint|eslint-disable|#\s*noqa|@ts-ignore|#\[allow\(`)
	ciFileRE     = regexp.MustCompile(`^(\.github/|\.githooks/)|^lefthook\.ya?ml$`)
	decisionAtRE = regexp.MustCompile(`\s(\S+?):(\d+)\.?\s*$`)
	// A decision's line: "[high] What was built; not what was not (2 hours to redo). file:12"
	decisionLevelRE = regexp.MustCompile(`^\[(high|medium|low)(?:[ :,]+(user|data|api|design))?\]\s*`)
	decisionAltRE   = regexp.MustCompile(`;\s+not\s+(.+?)(?:\s*\(([^()]*to redo)\))?\.?$`)
)

// keyMax bounds the line text a card keeps.
const keyMax = 200

func lineKey(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > keyMax {
		s = string(r[:keyMax])
	}
	return s
}

// anyChanged is one file the work changes, or "" when it changes none.
func anyChanged(ctx context.Context, r *Run, tree string) string {
	// A deleted one only when the work does nothing but delete: a card with no
	// file is not shown, and then asks nobody.
	for _, filter := range []string{"d", "D"} {
		names, err := gitRaw(ctx, r.Worktree, nil, "-c", "core.quotePath=false", "diff", "--name-only", "-z", "--no-renames", "--diff-filter="+filter, r.from(), tree)
		if err != nil {
			return ""
		}
		if first, _, _ := strings.Cut(string(names), "\x00"); first != "" {
			return first
		}
	}
	return ""
}

// The rules whose cards other code looks for by name. movedRule is a deleted
// file whose content the work adds unchanged at another path.
const (
	dependencyRule    = "new dependency"
	removedAssertRule = "removed assertion"
	deletedRule       = "deleted file"
	movedRule         = "moved file"
)

// briefFindings is what exec's rules find in the diff between the commit from
// and the work's tree in the repository r is on. checks are the goal's commands.
func briefFindings(ctx context.Context, r *Run, from, tree string, checks ...string) ([]BriefCard, error) {
	var cards []BriefCard
	content := treeFiles(ctx, r.Worktree, tree)
	var within string       // the function or section git names for the hunk
	var hunkAt, hunkEnd int // the hunk's lines in the new file
	// in is what tells a finding's line from another with the same text: where
	// it sits, and all of its text when the card keeps only the start.
	in := func(key string) string {
		if lineKey(key) != strings.TrimSpace(key) {
			return within + "\x00" + hashBytes([]byte(key))
		}
		return within
	}
	add := func(rule, level, file string, line int, side, text, key string) {
		c := BriefCard{Rule: rule, Level: level, File: file, Line: line, Side: side, Text: text, Key: lineKey(key), In: in(key)}
		if side == "new" && rule != dependencyRule { // a list of dependencies is one block
			c.Around = around(file, content(file), line, line)
		}
		cards = append(cards, c)
	}
	const high, medium = review.LevelHigh, review.LevelMedium
	// Every changed path, a mode or binary change included, from git's own
	// list: the line diff below has no header for those.
	changes, err := changedBlobs(ctx, r.Worktree, from, tree)
	if err != nil {
		return nil, err
	}
	runs := readChecks(ctx, r.Worktree, []string{from, tree}, changes, checks)
	// whole adds a card about c as a whole, for the content c now has.
	whole := func(rule string, c fileChange, text string) {
		cards = append(cards, BriefCard{Rule: rule, Level: medium, File: c.path, Text: text, In: c.new})
	}
	for _, c := range changes {
		path := c.path
		if zeroBlob(c.new) {
			if to := movedTo(c, changes); to != "" {
				add(movedRule, medium, path, 0, "", "The work moves this file, unchanged, to "+to+".", "")
			} else {
				add(deletedRule, medium, path, 0, "", "The work deletes this file.", "")
			}
		}
		// In the one review of several repositories a path starts with its
		// repository's name: the rule reads the path inside the repository.
		if in := r.repoPath(path); ciFileRE.MatchString(in) || guarded(in) {
			add("CI or hook change", high, path, 0, "", "The work changes a CI or hook file.", "")
		} else if in == ".gitattributes" || strings.HasSuffix(in, "/.gitattributes") {
			add("CI or hook change", high, path, 0, "", "The work changes how git reads this repository's files.", "")
		} else if isLockFile(in) {
			whole(dependencyRule, c, "The work changes which packages this file locks.")
		} else if changesCheck(ctx, r.Worktree, c, in, runs) {
			whole(checkDefRule, c, "The work can change what a check or an install runs.")
		}
	}
	var file string
	var deleted bool               // a deleted file is one card, not one per line
	var removedAsserts []BriefCard // in this hunk, until an added assertion replaces them
	flush := func() {
		for i := range removedAsserts { // about all that took its place
			removedAsserts[i].Around = around(file, content(file), hunkAt, hunkEnd)
		}
		cards = append(cards, removedAsserts...)
		removedAsserts = nil
	}
	err = walkDiff(ctx, r.Worktree, from, tree, diffReader{
		file: func(name string, gone bool) {
			flush()
			file, deleted = name, gone
		},
		hunk: func(in string, at int) {
			flush()
			within, hunkAt, hunkEnd = in, at, at
		},
		line: func(added bool, n int, text string) {
			if !added {
				if !deleted && testFileRE.MatchString(file) && assertRE.MatchString(text) {
					removedAsserts = append(removedAsserts, BriefCard{Rule: removedAssertRule, Level: high, File: file, Line: n, Side: "old", Text: "The work removes this assertion, and puts none in its place.", Key: lineKey(text), In: in(text)})
				}
				return
			}
			hunkEnd = n
			test := testFileRE.MatchString(file)
			sample := func(re *regexp.Regexp) bool { return test && quoted(re, file, content(file), n, text) }
			switch {
			case test && skipRE.MatchString(text) && !sample(skipRE):
				add("skipped test", high, file, n, "new", "This line skips a test.", text)
			case suppressRE.MatchString(text) && !sample(suppressRE):
				add("lint suppression", high, file, n, "new", "This line turns a lint check off.", text)
			case addsDependency(file, text):
				add(dependencyRule, medium, file, n, "new", "This line adds a dependency.", text)
			}
			if test && asserts(text) {
				removedAsserts = nil // an assertion took the removed one's place
			}
		},
	})
	if err != nil {
		return nil, err
	}
	flush()
	return cards, nil
}

// briefDecisions is each line of the agent's decisions file, at the file and
// line it names in the repository r is on. A line naming none, or another
// repository's file, has no place: File is "".
func briefDecisions(r *Run, decisions string) []BriefCard {
	var cards []BriefCard
	marked := map[int]bool{} // the plan's choices a decision above carries out
	for _, l := range strings.Split(decisions, "\n") {
		text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*"))
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		// The agent says how much the decision matters; unsaid, it is medium.
		c := BriefCard{Rule: "the agent's decision", Agent: true, Level: review.LevelMedium}
		if m := decisionLevelRE.FindStringSubmatch(text); m != nil {
			c.Level, c.Kind, text = m[1], m[2], text[len(m[0]):]
		} else if m := choiceRefRE.FindStringSubmatch(text); m != nil {
			// The mark is the agent's word and settles nothing. A choice the
			// reviewer answered with the plan is listed with the question and
			// their answer beside what the agent says it built, for them to
			// compare. So is one they left open. One mark per choice: a second
			// one, and one the plan never listed, are asked.
			text = text[len(m[0]):]
			n, _ := strconv.Atoi(m[1])
			switch answer, ok := r.chosen(n); {
			case marked[n]:
				c.Level = review.LevelHigh
				c.Note = "Marked as choice " + m[1] + " of the plan, which a decision above already carries out."
			case ok && answer != "":
				c.Level, c.Chosen = review.LevelLow, answer
				c.Note = "The plan asked: " + r.Choices[n-1].Prompt + " You chose: " + answer + "."
			case ok:
				// They approved the plan with this choice open, so it is listed,
				// with what the plan recommended beside what was built.
				c.Note = "Choice " + m[1] + " of the plan, not answered there: " + r.Choices[n-1].Prompt + " The plan recommended: " + r.Choices[n-1].Options[r.Choices[n-1].Rec] + "."
			default:
				c.Level = review.LevelHigh
				c.Note = "Marked as choice " + m[1] + " of the plan, which lists no such choice."
			}
			marked[n] = true
		}
		c.Text = text
		// What was not built becomes an option's label. One that reads as a
		// fixed label would be taken for it, so it is left off.
		if m := decisionAltRE.FindStringSubmatch(c.said()); m != nil && !fixedLabel(m[1]) {
			c.Alt, c.Cost = strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		}
		if m := decisionAtRE.FindStringSubmatch(" " + text); m != nil {
			file := m[1]
			if r.Name != "" {
				file = strings.TrimPrefix(file, r.Name+"/")
			}
			n, _ := strconv.Atoi(m[2])
			if _, err := os.Stat(filepath.Join(r.Worktree, filepath.FromSlash(file))); err == nil && n > 0 && !strings.Contains(path.Clean(file), "..") {
				c.File, c.Line, c.Side = file, n, "new"
				c.Key = lineKey(lineOf(filepath.Join(r.Worktree, filepath.FromSlash(file)), n))
			}
		}
		cards = append(cards, c)
	}
	return cards
}

// lineOf is line n of the file at path, or "".
func lineOf(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.SplitN(string(data), "\n", n+1)
	if n < 1 || n > len(lines) {
		return ""
	}
	return lines[n-1]
}

// briefCards is the review's cards. A high card stands alone: findings of one
// rule as one card, at most briefMax, the rest in one card that lists them.
// Every medium and low card is an entry of one digest card, which the
// reviewer can let stand with one tap. Each has an id named for what it says
// and the text of its line, so a card asked again keeps its answer, unless
// that answer sent the work back or its line changed.
//
// anyFile is a changed file: a card with no place of its own is shown there,
// so it is never left off the page.
func (r *Run) briefCards(found, decisions []BriefCard, anyFile string) []BriefCard {
	all := append(slices.Clone(found), decisions...)
	for _, c := range all {
		if c.File != "" {
			anyFile = c.File // beside the other cards, when there are any
			break
		}
	}
	same := map[string]int{}
	for i := range all {
		c := &all[i]
		c.Level = c.level()
		if c.high() && r.unasked(*c) {
			// A kind the reviewer chose not to be asked about is listed.
			c.Level = review.LevelMedium
			c.Note = "Listed, not asked: you chose not to be asked about " + strings.ToLower(kindLabel(c.Kind)) + "."
		}
		if c.Agent && c.File != "" {
			// The agent can raise a level, and cannot lower what a rule found
			// at the same place.
			for _, f := range found {
				if f.File == c.File && (f.Line == 0 || f.Line == c.Line) {
					c.Level = review.HigherLevel(c.Level, f.level())
				}
			}
			if was, ok := r.BriefLines[c.stable()]; ok && was != c.Key {
				c.Note = "Its line changed since you saw it. It was: " + was
			}
		}
		k := c.id()
		c.Nth = same[k]
		same[k]++
		if !c.Agent && c.Around != "" {
			// Like findings are told apart inside their own code, so that one
			// gone elsewhere does not change the others.
			first := *c
			first.Nth = 0
			place := first.id() + "@" + c.Around
			c.Places = []string{place + "#" + strconv.Itoa(same[place])}
			same[place]++
		}
		if r.BriefReversed[c.stable()] {
			c.Note = "Changed at your word."
		}
	}
	var high, rest []BriefCard
	for _, c := range all {
		if covered(c, r.BriefSettled) || c.Agent && c.File == "" && r.BriefSettled[r.cardID(c)] {
			// The reviewer let this very finding stand, on a card of its own or
			// with others: it is listed, and not asked again. So is a decision
			// that names no place, which has no card of its own to show it.
			c.Level, c.Settled = review.LevelMedium, true
			rest = append(rest, c)
		} else if r.alone(c) {
			if !c.Agent && c.File == "" {
				c.File = anyFile // a finding about no one file is shown on a changed one
			}
			high = append(high, c)
		} else {
			rest = append(rest, c)
		}
	}
	// An answered card stays where it is and takes none of the review's places:
	// those are for what the reviewer has yet to answer.
	var placed, over []BriefCard
	open := 0
	for _, c := range r.groupFindings(high) {
		c.ID = r.cardID(c)
		switch {
		case c.File != "" && r.BriefSettled[c.settled()]:
			placed = append(placed, c)
		case c.File != "" && open < briefMax-1:
			placed = append(placed, c)
			open++
		default:
			over = append(over, c)
		}
	}
	if len(over) == 1 && over[0].File != "" && open < briefMax {
		placed, over = append(placed, over[0]), nil
	}
	if over != nil {
		var lines, ids []string
		for _, c := range over {
			lines = append(lines, c.listed())
			ids = append(ids, r.memberIDs(c)...)
		}
		file := anyFile
		if len(placed) > 0 {
			file = placed[0].File
		}
		placed = append(placed, BriefCard{Rule: "more", Level: review.LevelHigh, File: file, Text: strings.Join(lines, "\n"), Of: strings.Join(ids, " "), Places: r.places(over)})
	}
	file := anyFile
	for i := range placed {
		placed[i].ID = r.cardID(placed[i])
	}
	if len(placed) > 0 && placed[0].File != "" {
		file = placed[0].File
	}
	if d, ok := r.digestCard(rest, file); ok {
		placed = append(placed, d)
	}
	return placed
}

// listed is the card as one line of a card that lists several.
func (c BriefCard) listed() string {
	where := ""
	if c.File != "" {
		where = " (" + c.where() + ")"
	}
	if c.Agent {
		return "• " + c.Text + where
	}
	return "• " + c.Rule + where + ": " + c.Text
}

// groupFindings puts the findings of one rule on one card when there are
// several, at the first one's line: twelve skipped tests are one judgment.
func (r *Run) groupFindings(cards []BriefCard) []BriefCard {
	by := map[string][]BriefCard{}
	for _, c := range cards {
		if !c.Agent {
			by[c.Rule] = append(by[c.Rule], c)
		}
	}
	var out []BriefCard
	for _, c := range cards {
		g := by[c.Rule]
		switch {
		case c.Agent || len(g) == 1 || c.Rule == droppedRule: // a promise is its text, not a place
			out = append(out, c)
		case g != nil:
			var lines, ids []string
			seen, placed := "", true // placed: each is known by its place alone
			for _, m := range g {
				seen, placed = seen+m.Around, placed && m.Around != ""
				line := "• " + m.where()
				if m.Key != "" {
					line += "  " + m.Key
				}
				lines = append(lines, line)
				ids = append(ids, r.memberIDs(m)...)
			}
			card := BriefCard{Rule: c.Rule, Level: review.LevelHigh, File: c.File, Line: c.Line, Side: c.Side,
				Text: strconv.Itoa(len(g)) + " places.\n" + strings.Join(lines, "\n"), Of: strings.Join(ids, " "), Places: r.places(g)}
			if placed {
				card.Around = hashBytes([]byte(seen))[:16]
			}
			out = append(out, card)
			by[c.Rule] = nil // listed
		}
	}
	return out
}

// digestCard is the one card that lists entries, the medium and low cards,
// on file. Its id names the entries the reviewer has not let stand yet, so
// it is asked again only when there is one.
func (r *Run) digestCard(entries []BriefCard, file string) (BriefCard, bool) {
	if len(entries) == 0 {
		return BriefCard{}, false
	}
	var open, ids []string
	for i := range entries {
		e := &entries[i]
		e.ID = r.cardID(*e)
		e.Settled = e.Settled || r.BriefSettled[e.ID]
		ids = append(ids, e.ID)
		if !e.Settled {
			open = append(open, e.ID)
		}
		if file == "" {
			file = e.File
		}
	}
	id := r.BriefDigest
	if len(open) > 0 || id == "" {
		if len(open) == 0 {
			open = ids
		}
		// No "-c": every digest is of one family, so a newer one closes the older.
		id = besideQuestion + "brief-digest-" + hashBytes([]byte(strings.Join(open, " ")))[:10]
	}
	return BriefCard{ID: id, Rule: digestRule, Level: review.LevelMedium, File: file, Entries: entries}, true
}

// flat is the cards with the digest's entries beside them.
func flat(cards []BriefCard) []BriefCard {
	var out []BriefCard
	for _, c := range cards {
		out = append(out, c)
		out = append(out, c.Entries...)
	}
	return out
}

// said is the card's text without the place it names.
func (c BriefCard) said() string {
	if c.Agent {
		if loc := decisionAtRE.FindStringIndex(" " + c.Text); loc != nil {
			return strings.TrimSpace((" " + c.Text)[:loc[0]])
		}
	}
	return c.Text
}

// stable names what the card says, whatever its line holds.
func (c BriefCard) stable() string {
	return hashBytes([]byte(c.Rule + "\x00" + c.File + "\x00" + c.said()))[:16]
}

// id names the card for what it says and the text of its line, never the
// line's number, so a card that moved keeps its answer.
func (c BriefCard) id() string {
	what := c.Of
	if what == "" {
		what = c.File + "\x00" + c.Key + "\x00" + c.said() + "\x00" + strconv.Itoa(c.Nth)
		if c.In != "" {
			what += "\x00" + c.In
		}
	}
	return besideQuestion + "brief-" + hashBytes([]byte(c.Rule + "\x00" + what))[:10] + "-c"
}

// cardID is c's id on the review. An answer that sent the work back is used up,
// so the next review asks the card under a new id, of the same family: that
// closes the earlier card.
func (r *Run) cardID(c BriefCard) string {
	id := c.id()
	if n := r.BriefBack[id]; n > 0 {
		id += strconv.Itoa(n + 1)
	}
	return id
}

// memberIDs is what a card about several takes from c for its own id: c's id, and
// after an answer that sent c back, its new one, so that the card is new too.
func (r *Run) memberIDs(c BriefCard) []string {
	if id := r.cardID(c); id != c.id() {
		return []string{c.id(), id}
	}
	return []string{c.id()}
}

// question is the card as a question on the review.
func (c BriefCard) question() review.QuestionSet {
	if c.Rule == digestRule {
		return c.digestQuestion()
	}
	prompt := c.Rule + ": " + c.Text
	if c.Agent {
		// On its line, the card needs no path; listed with others, it keeps it.
		prompt = "The agent decided: " + c.said()
	}
	ask := " Fine as is?"
	switch {
	case c.Rule == "more":
		prompt, ask = "More for you to judge:\n"+c.Text, "\n\nFine as is?"
	case c.Rule == sendRule:
		prompt, ask = sendRule+":\n"+c.Text, "\n\nFine as is?"
	case strings.Contains(c.Text, "\n"):
		ask = "\n\nFine as is?"
	}
	if c.Note != "" {
		prompt = "Asked again. " + c.Note + "\n\n" + prompt
	}
	other := review.QuestionOption{Label: briefChange, Detail: "The work goes back to the agent. Say what to change under Something else."}
	if c.Rule == scopeRule {
		other = review.QuestionOption{Label: upperFirst(c.Alt), Detail: "The work goes back to the agent. It takes these changes out of this one and notes them for a later change."}
	} else if c.Alt != "" {
		// What the agent did not build is the other choice.
		other = review.QuestionOption{Label: upperFirst(c.Alt), Detail: "The agent did not build this. The work goes back to the agent."}
		if c.Cost != "" {
			other.Detail = "The agent did not build this: " + c.Cost + ". The work goes back to the agent."
		}
	}
	q := review.QuestionSet{ID: c.ID, File: c.File, NoWork: true, Kind: review.QuestionKindFile, Level: c.level(),
		Steps: []review.QuestionStep{{ID: "judge", Header: map[bool]string{true: "Check this", false: "Worth a look"}[c.high()],
			Prompt:  prompt + ask,
			Options: []review.QuestionOption{{Label: briefFine}, other}}}}
	if c.Agent {
		// What the agent built is its recommendation: the answer view takes
		// it with one tap. What handcar found has none, and is decided.
		built := 0
		q.Steps[0].Recommended = &built
	}
	if c.Line > 0 {
		q.Kind, q.FromLine, q.ToLine, q.Side = review.QuestionKindLine, c.Line, c.Line, c.Side
	}
	return q
}

// digestQuestion is the digest card as a question: one tap lets every entry
// stand, and each entry carries the question it becomes when pulled out.
func (c BriefCard) digestQuestion() review.QuestionSet {
	q := review.QuestionSet{ID: c.ID, File: c.File, NoWork: true, Kind: review.QuestionKindFile, Level: c.level()}
	for _, e := range c.Entries {
		entry := review.DigestEntry{Text: e.said(), Alt: e.Alt, Cost: e.Cost, New: e.New, Settled: e.Settled, Note: e.Note}
		if e.Chosen != "" {
			entry.Group = "You chose with the plan"
		} else if e.Agent {
			entry.Group = "The agent decided"
		} else {
			entry.Group = upperFirst(e.Rule)
			if e.Key != "" {
				entry.Text = e.Key
			}
		}
		if e.File == "" {
			e.File = c.File // nowhere of its own: asked on the digest's file
		}
		entry.Set = e.question()
		q.Digest = append(q.Digest, entry)
	}
	q.Steps = []review.QuestionStep{{ID: "judge", Header: "Decided for you", Prompt: digestSummary(c.Entries),
		Options: []review.QuestionOption{{Label: briefFine}}}}
	return q
}

// digestWords is the most words the digest's prompt holds: it is read at a
// glance, and the list below it has the rest.
const digestWords = 50

// digestSummary is the digest's prompt: what was decided, in the entries' own
// words, never a count of them. What is new since the last round comes first.
// Each entry gives its first clause, and what does not fit in digestWords is
// counted as more in the list. What the reviewer chose with the plan is theirs
// already, and only in the list.
func digestSummary(entries []BriefCard) string {
	const ask = "Fine as is?"
	short := func(e BriefCard) string {
		text := e.said()
		if !e.Agent {
			text = upperFirst(e.Rule)
			if e.File != "" {
				text += " in " + e.File
			}
		}
		// A decision reads "what was built; not what was not".
		text, _, _ = strings.Cut(text, ";")
		words := strings.Fields(text)
		if len(words) > 12 {
			return strings.Join(words[:12], " ") + "…"
		}
		return strings.TrimRight(strings.Join(words, " "), ".")
	}
	// The agent's decisions come before what handcar found, and findings that
	// read alike are one item with their number.
	var fresh, rest []string
	chose := 0
	for _, agent := range []bool{true, false} {
		for _, e := range entries {
			switch {
			case e.Chosen != "":
				if agent {
					chose++
				}
			case e.Agent != agent:
			case e.New:
				fresh = append(fresh, short(e))
			default:
				rest = append(rest, short(e))
			}
		}
	}
	fresh, rest = countAlike(fresh), countAlike(rest)
	total := len(fresh) + len(rest)
	// What the reviewer chose with the plan is only counted: it is theirs.
	tail := ""
	if chose > 0 {
		tail = fmt.Sprintf("Plus %d you chose with the plan. ", chose)
	}
	// Room for the question, the tail and "12 more in the list. ", in words
	// and in what a card holds before it is cut (maxPrompt).
	const more = "12 more in the list. "
	left := digestWords - len(strings.Fields(ask+" "+tail+more))
	room := maxPrompt - utf8.RuneCountInString(ask+tail+more)
	shown := 0
	group := func(label string, items []string) string {
		var out []string
		for _, it := range items {
			n := len(strings.Fields(it))
			if len(out) == 0 {
				n += len(strings.Fields(label))
			}
			size := utf8.RuneCountInString(it) + 2
			if len(out) == 0 {
				size += utf8.RuneCountInString(label) + 1
			}
			if n > left || size > room {
				break
			}
			left, room = left-n, room-size
			out = append(out, it)
		}
		shown += len(out)
		if len(out) == 0 {
			return ""
		}
		if label != "" {
			label += " "
		}
		return label + strings.Join(out, ". ") + ". "
	}
	var b strings.Builder
	if len(fresh) > 0 && len(rest) > 0 {
		b.WriteString(group("New:", fresh))
		if shown == len(fresh) {
			b.WriteString(group("Earlier:", rest))
		}
	} else {
		// No label: the card's header says "Decided for you".
		b.WriteString(group("", append(fresh, rest...)))
	}
	if more := total - shown; more > 0 {
		fmt.Fprintf(&b, "%d more in the list. ", more)
	}
	return b.String() + tail + ask
}

// countAlike joins the items that read the same into one, with their number:
// "New dependency in go.mod (7)". The first of each keeps its place.
func countAlike(items []string) []string {
	n := map[string]int{}
	for _, it := range items {
		n[it]++
	}
	var out []string
	for _, it := range items {
		switch c := n[it]; {
		case c == 0:
		case c == 1:
			out = append(out, it)
		default:
			out = append(out, fmt.Sprintf("%s (%d)", it, c))
		}
		n[it] = 0
	}
	return out
}

// lostTests is each check that a small run's pull request held and the work at
// tree no longer has. No page shows a round's fix before it is pushed, and the
// diff against the base, which found comes from, never held a test that the
// same pull request added. The pushed commits after the reviewer's last
// approval are each held against the work.
func lostTests(ctx context.Context, r *Run, tree string, found []BriefCard) ([]BriefCard, error) {
	if !r.small() || r.Opened == "" || r.Pushed == "" {
		return nil, nil
	}
	start, base := r.Opened, r.Base
	if ancestor(ctx, r, r.Opened, r.Reviewed) {
		start = r.Reviewed
	}
	if r.MergeTip != "" {
		base = r.MergeTip
	}
	list, err := git(ctx, r.Worktree, "rev-list", "--reverse", "--first-parent", start+".."+r.Pushed)
	if err != nil {
		return nil, err
	}
	blob := func(at, file string) string {
		id, err := git(ctx, r.Worktree, "rev-parse", "--verify", "--quiet", at+":"+file)
		if err != nil {
			return ""
		}
		return id
	}
	key := func(c BriefCard) string { return c.Rule + "\x00" + c.File + "\x00" + c.Key }
	seen := map[string]bool{}
	for _, c := range found {
		seen[key(c)] = true
	}
	var out []BriefCard
	var gone []string
	for _, commit := range append([]string{start}, strings.Fields(list)...) {
		if commit == r.from() {
			continue // found holds it
		}
		cards, err := briefFindings(ctx, r, commit, tree)
		if err != nil {
			return nil, err
		}
		cut, err := git(ctx, r.Worktree, "merge-base", commit, base)
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			if seen[key(c)] {
				continue
			}
			was, now := blob(base, c.File), blob(tree, c.File)
			switch {
			case c.Rule == removedAssertRule && (now != was || was == blob(cut, c.File)): // else the base removed it
				seen[key(c)] = true
				// Its line is in neither side of the review's diff.
				c.Line, c.Side, c.Text = 0, "", "An earlier commit of this pull request had this assertion, and the work removes it: "+c.Key
				if now == was {
					c.Text, c.Key, c.File = c.Text+" ("+c.File+")", c.File+": "+c.Key, "" // the review does not show the file
				}
				out = append(out, c)
			case c.deletedTest() && blob(cut, c.File) == "":
				seen[key(c)] = true
				gone = append(gone, c.File)
			}
		}
	}
	if gone != nil {
		out = append(out, BriefCard{Rule: deletedRule, Level: review.LevelHigh, Text: "An earlier commit of this pull request had this test, and the work deletes it: " + strings.Join(gone, ", ") + "."})
	}
	return out, nil
}

// deletedTest reports whether c says that the work deletes a test, or a file
// that tests read.
func (c BriefCard) deletedTest() bool {
	return c.Rule == deletedRule && leftOut(c.File, nil) == kindTest
}

// cardsFor is the cards for the work at tree and the agent's decisions: what
// the rules find in the diff, the scope card, and each decision.
func (d Deps) cardsFor(ctx context.Context, r *Run, tree, decisions string) ([]BriefCard, error) {
	goal, _ := os.ReadFile(d.path(r, goalFile)) // no goal has no commands
	found, err := briefFindings(ctx, r, r.from(), tree, ParseGoal(string(goal)).Checks()...)
	if err != nil {
		return nil, err
	}
	lost, err := lostTests(ctx, r, tree, found)
	if err != nil {
		return nil, err
	}
	found = append(found, lost...)
	protected, err := protectedCards(ctx, r, tree)
	if err != nil {
		return nil, err
	}
	found = append(append(protected, found...), d.outsidePlan(ctx, r, tree)...)
	found = append(found, droppedPromises(ctx, r, d.plan(r))...)
	cards := r.briefCards(found, briefDecisions(r, decisions), anyChanged(ctx, r, tree))
	// What handcar found is answered for the content it was found in. A card
	// about lines holds those lines and what is around them, one about a file
	// that file's content, and any other the work's.
	for i := range cards {
		c := &cards[i]
		if c.Agent || c.Rule == digestRule || c.promise() != "" {
			continue // a promise is ruled on once, whatever else the work changes
		}
		// The card for work outside the plan's files is asked once, by design: its
		// answer is about the run, not about one content. So its id and the key of
		// its answer name no content. With one in the key alone, a change of the work
		// asked it again under the id that the review had marked done, and hid it.
		if c.Rule == scopeRule {
			if r.answeredBefore(c.ID) {
				r.BriefSettled[c.settled()] = true
			}
			continue
		}
		c.Seen = tree
		if c.Around != "" {
			c.Seen = c.Around
		} else if c.File != "" && (c.Line > 0 || c.Rule == protectedRule || c.Rule == removedAssertRule || c.Rule == checkDefRule || c.Rule == dependencyRule) && c.Of == "" {
			if blob, err := git(ctx, r.Worktree, "rev-parse", "--verify", "--quiet", tree+":"+c.File); err == nil && blob != "" {
				c.Seen = blob
			}
		}
		// The question carries the content too, so an answer given for other
		// content is no answer to it. No "-": the id stays in its family, and
		// asking it closes the earlier card.
		c.ID += "s" + c.Seen[:min(len(c.Seen), 12)]
	}
	return cards, nil
}

// answeredBefore reports whether the reviewer let the card id stand in a run of
// v0.56.0 or older, which kept that answer with the content: "<id>@<tree>".
func (r *Run) answeredBefore(id string) bool {
	for key := range r.BriefSettled {
		if strings.HasPrefix(key, id+"@") {
			return true
		}
	}
	return false
}

// informs reports whether c only tells the reviewer something: the list of
// what was decided, and what is sent or merged. Such a card holds no approval.
func (c BriefCard) informs() bool {
	return c.Rule == digestRule || c.Rule == sendRule || c.Rule == mergeRule
}

// settled is the key the reviewer's answer to c is kept under: the card, and
// for what handcar found, the content it was found in. A later change there
// asks again.
func (c BriefCard) settled() string {
	if c.Seen == "" {
		return c.ID
	}
	return c.ID + "@" + c.Seen
}

// covered reports whether keys holds every finding c is about, each where it
// is now.
func covered(c BriefCard, keys map[string]bool) bool {
	return len(c.Places) > 0 && !slices.ContainsFunc(c.Places, func(p string) bool { return !keys[p] })
}

// settle keeps that the reviewer let c stand: the card, and each finding on it,
// so that a later card with one more finding asks about that one only.
func (r *Run) settle(c BriefCard) {
	if r.BriefSettled == nil {
		r.BriefSettled = map[string]bool{}
	}
	for _, key := range append([]string{c.settled()}, c.Places...) {
		r.BriefSettled[key] = true
	}
}

// briefQuestions finds the code review's cards for the repository r is on,
// keeps them in the run, and returns them as questions for the review.
func (d Deps) briefQuestions(ctx context.Context, r *Run) ([]review.QuestionSet, error) {
	if !r.M4 {
		return nil, nil
	}
	d.takePace(ctx, r) // what the reviewer set counts from this question on
	tree, err := workTree(ctx, d.path(r, "brief.index"), r)
	if err != nil {
		return nil, err
	}
	decisions, _ := os.ReadFile(d.path(r, decisionsFile))
	// One step can come here more than once for the same work. The cards are
	// made once: what a first making says ("new", "changed at your word") is
	// used up by it.
	from := d.briefFrom(r, tree, decisions)
	back := 0
	for _, n := range r.BriefBack {
		back += n // each may take answers out of BriefSettled
	}
	memo := fmt.Sprintf("%s:%s:%v:%d:%d", from, r.asks(), r.Pace.Kinds, len(r.BriefSettled), back)
	if r.briefMemo == memo {
		return r.briefSets, nil
	}
	if r.Brief, err = d.cardsFor(ctx, r, tree, string(decisions)); err != nil {
		return nil, err
	}
	r.BriefFrom = from
	// Which cards no earlier round carried, and the line each decision sat on.
	first, fresh := r.BriefAsked == nil, 0
	if first {
		r.BriefAsked = map[string]bool{}
	}
	if r.BriefLines == nil {
		r.BriefLines = map[string]string{}
	}
	mark := func(c *BriefCard) {
		if c.New = !first && !r.BriefAsked[c.ID] && c.Rule != digestRule; c.New {
			fresh++
		}
		r.BriefAsked[c.ID] = true
		if c.Agent && c.File != "" {
			r.BriefLines[c.stable()] = c.Key
		}
	}
	for i := range r.Brief {
		c := &r.Brief[i]
		for k := range c.Entries {
			mark(&c.Entries[k])
		}
		mark(c)
		if c.Rule == digestRule {
			r.BriefDigest = c.ID
		}
	}
	r.BriefReversed = nil // said once, on the cards just made
	if fresh > 0 {
		fmt.Fprintf(d.Out, "BRIEF  %d new since the last round\n", fresh)
	}
	var out []review.QuestionSet
	for _, c := range r.Brief {
		if c.File == "" {
			continue // nothing to put it on: a run with no changed file
		}
		out = append(out, c.question())
	}
	r.briefMemo, r.briefSets = memo, out
	return out, nil
}

// briefAfterApproval is what the cards say once the reviewer approved the code:
// notes to send the work back with when any card asks for a change, or why the
// approval cannot count yet when a high card has no answer. An entry of the
// digest is answered only when the reviewer pulled it out; unanswered, it stands.
func (d Deps) briefAfterApproval(ctx context.Context, r *Run) (back []string, hold string) {
	answer := func(id string) ([]string, string, error) { return d.Reviews.StepAnswer(r.ReviewStore, id, "judge") }
	handled := func(id string) bool { return d.Reviews.Handled(r.ReviewStore, id) }
	return d.judgeCards(ctx, r, r.Brief, answer, handled)
}

// judgeCards is briefAfterApproval for cards, with each card's answer read by
// answer, by the card's id. handled reports whether the agent marked a card
// done after its answer.
func (d Deps) judgeCards(ctx context.Context, r *Run, cards []BriefCard, answer func(id string) ([]string, string, error), handled func(id string) bool) (back []string, hold string) {
	open := 0
	// What the work itself shows is not settled by the agent's word that it
	// acted: the file must be back, or the promise kept.
	var still []string // the ids of the cards the work still gives rise to
	for _, f := range changedLocked(r) {
		still = append(still, protectedCard(f).id())
	}
	for _, p := range droppedPromises(ctx, r, d.plan(r)) {
		still = append(still, p.id())
		if p.Rule == droppedRule {
			// Dropped in another way than the card said is dropped still.
			still = append(still, p.promise())
		}
	}
	stands := func(c BriefCard) bool {
		return slices.ContainsFunc(append(strings.Fields(c.Of), c.id(), c.promise()), func(id string) bool { return slices.Contains(still, id) })
	}
	// judge reads c's answer: whether it lets c stand, or asks for a change.
	var answers []paceAnswer // what was answered, for the pace
	judge := func(c BriefCard, alone bool) (fine, changed bool) {
		picked, typed, err := answer(c.ID)
		typed = strings.TrimSpace(typed)
		change := typed != "" || (len(picked) > 0 && !slices.Contains(picked, briefFine))
		switch {
		case err != nil:
			return false, false
		case change && !stands(c) && handled(c.ID):
			// The agent acted on it during the review, after the answer: no
			// open request (#356). The timeline says so, since the agent's
			// mark is what let the approval pass.
			d.Store.record(r.ID, Entry{Note: "The reviewer asked for a change on a card (" + c.Rule + ": " + c.Text + "). The agent marked it done during the review, so the work was not sent back."})
		case change && c.Rule == digestRule:
			back = append(back, "The reviewer said about the decisions you made without asking: "+typed)
		case change:
			note := "The reviewer asked for a change at " + c.where() + " (" + c.Rule + ": " + c.Text + ")."
			switch {
			case len(picked) > 0 && c.Rule == scopeRule:
				note = "The work left the plan's files, and the reviewer wants the rest split off. Take the changes to the files below out of this work, and list them in " + d.path(r, followUpFile) + " as work for a later change, a line each. Keep a change a check of the goal needs.\n" + c.Text
			case len(picked) > 0 && c.Rule == protectedRule:
				note = "The goal protects what is named below, and the reviewer did not accept the change to it. Put it back as it was, and keep the rest of the work. If the work cannot do without the change, propose a new goal.\n" + c.where() + ": " + c.Text
			case len(picked) > 0 && picked[0] != briefChange:
				note += " They chose what you did not build: " + picked[0] + "."
			}
			if typed != "" {
				note += " They said: " + typed
			}
			back = append(back, note)
			if r.BriefBack == nil {
				r.BriefBack = map[string]int{}
			}
			r.BriefBack[c.id()]++
			// An earlier yes to it is taken back, so it is asked again.
			for _, key := range append([]string{c.settled()}, c.Places...) {
				delete(r.BriefSettled, key)
			}
			// The next review says so on the card, whatever its line holds then.
			if r.BriefReversed == nil {
				r.BriefReversed = map[string]bool{}
			}
			r.BriefReversed[c.stable()] = true
		case len(picked) == 0 && alone && !r.BriefSettled[c.settled()]:
			open++
		}
		if c.Rule != digestRule && (len(picked) > 0 || typed != "") {
			answers = append(answers, paceAnswer{card: c, fine: !change, alone: alone})
		}
		return len(picked) > 0 && !change, change
	}
	for _, c := range cards {
		if c.File == "" {
			continue
		}
		// A card of its own holds the approval at the level the run asks
		// about. The card that shows what is sent informs, and holds nothing.
		kept, _ := judge(c, !c.informs() && r.alone(c))
		if kept && c.Rule != digestRule {
			r.settle(c) // answered: a later round does not stop the run for it
		}
		for _, e := range c.Entries {
			// Let stand by its own answer, or with the whole digest.
			if fine, changed := judge(e, false); fine || (kept && !changed) {
				r.settle(e)
			}
		}
	}
	d.paceFrom(r, answers)
	if back != nil || open == 0 {
		return back, ""
	}
	return nil, fmt.Sprintf("%d marked card%s still to answer before the code can be approved.", open, library.Plural(open))
}

// diffPath is a path from a diff header (a/x or b/x), unquoted: git quotes a
// path that holds a quote, a backslash or a control character, and a rule
// matched against the quoted form would miss it.
//
// git ends the header of a path that holds a space with one tab. A tab in the
// name itself is always quoted, so the last tab is never the name's.
func diffPath(s, prefix string) string {
	s = strings.TrimSuffix(s, "\t")
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			s = u
		}
	}
	return strings.TrimPrefix(s, prefix)
}

// briefFrom names everything the cards are made from: the work, the agent's
// decisions, its plan, and what the goal protects. briefTree reads the work
// back.
func (d Deps) briefFrom(r *Run, tree string, decisions []byte) string {
	return fmt.Sprintf("%s:%s:%s", tree, hashBytes(decisions), hashBytes(fmt.Appendf(nil, "%s\x00%v", d.plan(r), r.Locked)))
}

// briefTree is the tree of the work that from, made by briefFrom, names.
func briefTree(from string) string {
	tree, _, _ := strings.Cut(from, ":")
	return tree
}

// briefLate is what the decisions file or the plan gained while the review
// was open, for code the reviewer approved as it is: the cards as they are
// now, and the decisions they were made from. lateCards takes it up.
type briefLate struct {
	cards     []BriefCard
	decisions []byte
}

// briefChanged reports whether the work, as approved, needs a card the review
// did not carry: the agent can change the work while the review is open.
// code is true when the work's code changed too: the review opens again.
// late is set when only the decisions or the plan changed.
func (d Deps) briefChanged(ctx context.Context, r *Run, tree string) (code bool, late *briefLate, err error) {
	decisions, _ := os.ReadFile(d.path(r, decisionsFile))
	if !r.M4 || r.BriefFrom == d.briefFrom(r, tree, decisions) {
		return false, nil, nil // the cards were made from this very work
	}
	cards, err := d.cardsFor(ctx, r, tree, string(decisions))
	if err != nil {
		return false, nil, err
	}
	carried := r.carried()
	// The digest's own id follows its entries; they are what counts.
	if !slices.ContainsFunc(flat(cards), func(c BriefCard) bool { return c.Rule != digestRule && !carried[c.settled()] && !covered(c, carried) }) {
		return false, nil, nil
	}
	if briefTree(r.BriefFrom) != tree {
		return true, nil, nil
	}
	return false, &briefLate{cards, decisions}, nil
}

// carried is the answer key of every card r.Brief holds: a card handcar made
// is carried for the content it was found in.
func (r *Run) carried() map[string]bool {
	carried := map[string]bool{}
	for _, c := range flat(r.Brief) {
		carried[c.settled()] = true
		for _, p := range c.Places {
			carried[p] = true
		}
	}
	return carried
}

// lateQuestionID starts the id of the question lateCards asks on the run's page.
const lateQuestionID = "exec-late-"

// lateCards takes up the cards that the decisions file or the plan gained
// while the review was open, for code the reviewer approved as it is. Their
// approval stands. A card this run stops for is asked alone, on the run's
// page; any other is listed at the next review. It returns where the run goes
// instead of on, or "".
func (d Deps) lateCards(ctx context.Context, r *Run, tree string, late *briefLate) (Stage, error) {
	if late == nil {
		return "", nil
	}
	cards, carried := late.cards, r.carried()
	var ask []BriefCard
	for _, c := range cards {
		if c.File != "" && !c.informs() && !carried[c.settled()] && !covered(c, carried) && !r.BriefSettled[c.settled()] {
			ask = append(ask, c)
		}
	}
	if len(ask) > 0 {
		if d.Page == nil {
			// No run page to ask on: the review that showed the code asks it.
			fmt.Fprintln(d.Out, "BRIEF  A decision added during the review stops the run. The review opens again with it.")
			return StageCodeReview, nil
		}
		// The answer is the reviewer's word on these cards alone. The review
		// they approved stays the run's, for a resume and for what reads it
		// later (the quiz).
		a, err := d.askOnPage(ctx, r, lateQuestion(ask), true)
		if err != nil {
			return "", err
		}
		if a.Review {
			// They want to see the code first: the review opens with the cards.
			r.Brief, r.BriefFrom = cards, d.briefFrom(r, tree, late.decisions)
			return StageCodeReview, nil
		}
		answer := func(id string) ([]string, string, error) { return a.Steps[id].Picked, a.Steps[id].Typed, nil }
		if back, _ := d.judgeCards(ctx, r, ask, answer, func(string) bool { return false }); back != nil {
			d.askFromNow(r)
			r.Notes = append([]string{"The reviewer asked for changes on a decision you added during the review:"}, back...)
			fmt.Fprintf(d.Out, "BRIEF  %d change(s) asked; back to the build\n", len(back))
			return StageBuild, nil
		}
		// The answers are kept in r.BriefSettled, which is what holds a card.
	}
	r.Brief, r.BriefFrom = cards, d.briefFrom(r, tree, late.decisions)
	listed := 0
	for _, e := range unsettledEntries(cards) {
		if !carried[e.settled()] {
			listed++
		}
	}
	if listed > 0 {
		fmt.Fprintf(d.Out, "BRIEF  %s added during the review %s listed at the next review.\n", decisionCount(listed), isAre(listed))
	}
	return "", nil
}

// lateQuestion is cards as one question on the run's page, a step per card.
// Its id is made from theirs, so the same cards ask the same question.
func lateQuestion(cards []BriefCard) review.QuestionSet {
	var ids []string
	q := review.QuestionSet{NoWork: true}
	for _, c := range cards {
		step := c.question().Steps[0]
		step.ID = c.ID
		step.Prompt = "Added after you opened the review, at " + c.where() + ". " + step.Prompt
		q.Steps = append(q.Steps, step)
		ids = append(ids, c.ID)
	}
	q.ID = lateQuestionID + hashBytes([]byte(strings.Join(ids, " ")))[:10]
	return q
}

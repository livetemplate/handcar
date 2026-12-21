package execrun

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/review"
)

// The pace of a run is which decisions stop it. The reviewer sets it; handcar
// reads their answers to offer a change. handcar asks more by itself, for the
// run it is on, and asks less only when the reviewer says so.
const (
	// fastStreak answers in a row, each the recommended one and within
	// fastWithin of the one before, make handcar offer to ask less.
	fastStreak = 8
	fastWithin = 15 * time.Second
	// slowReversals reversed decisions in a run make it ask medium ones too.
	slowReversals = 2
	// slowStops stops make handcar ask which kinds of decision should stop a
	// run; so does a run that waited on the reviewer for longer than it
	// worked, and for more than slowWait.
	slowStops = 4
	slowWait  = time.Hour

	// PaceFile is the reviewer's choice on the run's page, in the run's
	// folder, until the run takes it up.
	PaceFile = "ask.json"

	// Beside the review's own question, so neither closes the other.
	paceFast = besideQuestion + "pace-fast-"
	paceSlow = besideQuestion + "pace-slow-"

	paceYes      = "Yes, ask me only what matters"
	paceNo       = "No, keep asking me these"
	paceKeep     = "Save for this repository"
	paceRunOnly  = "This run only"
	paceNoChange = "Not now"
)

// HighKind is a kind of decision the agent can mark high. The reviewer
// chooses which kinds stop a run; what handcar finds itself always does.
type HighKind struct{ ID, Label string }

// HighKinds are the kinds, in the order the question lists them.
var HighKinds = []HighKind{
	{"user", "A change to what a user can do"},
	{"data", "Stored data and its format"},
	{"api", "Public API"},
	{"design", "Architecture"},
}

func kindLabel(id string) string {
	for _, k := range HighKinds {
		if k.ID == id {
			return k.Label
		}
	}
	return ""
}

// KindStat is how often a kind of decision stopped the run, and how often the
// reviewer let it stand.
type KindStat struct {
	Asked int `json:"asked,omitempty"`
	Fine  int `json:"fine,omitempty"`
}

// Pace is what a run has learned about its reviewer's pace.
type Pace struct {
	// Raised is why handcar asks medium decisions too until the run ends, and
	// Undone that the reviewer took that back.
	Raised string `json:"raised,omitempty"`
	Undone bool   `json:"undone,omitempty"`
	// Reversals and Marks count the decisions the reviewer reversed, and the
	// ones they marked "You should have asked".
	Reversals int `json:"reversals,omitempty"`
	Marks     int `json:"marks,omitempty"`
	// Streak is the quick recommended answers in a row, and Offered that the
	// offer to ask less was made.
	Streak  int  `json:"streak,omitempty"`
	Offered bool `json:"offered,omitempty"`
	// Stops counts the stops, LastStop is the last one counted, Since when
	// the open one began, and Waited the time the run spent stopped.
	Stops    int           `json:"stops,omitempty"`
	LastStop string        `json:"last_stop,omitempty"`
	Since    time.Time     `json:"since,omitzero"`
	Waited   time.Duration `json:"waited,omitempty"`
	// SlowAsked: the question about kinds was asked. Kinds are the kinds the
	// reviewer wants to be asked about; none means every kind.
	SlowAsked bool     `json:"slow_asked,omitempty"`
	Kinds     []string `json:"kinds,omitempty"`
	// Stats is each kind's count, and Counted the answers already counted.
	Stats   map[string]KindStat `json:"stats,omitempty"`
	Counted map[string]bool     `json:"counted,omitempty"`
	// Loaded: the repository's kept choices were read.
	Loaded bool `json:"loaded,omitempty"`
}

// PaceChoice is what the reviewer chose on the run's page.
type PaceChoice struct {
	// Level is high, medium or all; Keep keeps it for the repository. Undo
	// takes back a raise handcar made.
	Level string `json:"level,omitempty"`
	Keep  bool   `json:"keep,omitempty"`
	Undo  bool   `json:"undo,omitempty"`
}

// SetPace records the reviewer's choice for run id. The run takes it up
// before its next question.
func (s Store) SetPace(id string, c PaceChoice) error {
	if c.Level != "" && !ValidAsk(c.Level) {
		return fmt.Errorf("%q is not a level", c.Level)
	}
	return writeJSON(filepath.Join(s.Dir(id), PaceFile), c)
}

// PendingPace is a choice the run has not taken up yet.
func (s Store) PendingPace(id string) (PaceChoice, bool) {
	var c PaceChoice
	data, err := os.ReadFile(filepath.Join(s.Dir(id), PaceFile))
	if err != nil || json.Unmarshal(data, &c) != nil {
		return PaceChoice{}, false
	}
	return c, true
}

// PaceNote says whether the level now in force, now, is saved for r's
// repository: "" when it is not, and the words the run's page shows when it
// is, or when the save waits for the run's next step. The run's page shows it,
// so a tap on Save changes the page.
func (s Store) PaceNote(ctx context.Context, r *Run, now string) string {
	if c, ok := s.PendingPace(r.ID); ok && c.Keep && c.Level == now {
		return "Will be saved for this repository at the run's next step."
	}
	if r.Repo != "" && loadRepoSettings(filepath.Dir(s.Root))[repoKey(ctx, r.Repo)].Ask == now {
		return "Saved for this repository."
	}
	return ""
}

// AskNow is the level that stops r now, with a choice not yet taken up.
func (s Store) AskNow(r *Run) string {
	if c, ok := s.PendingPace(r.ID); ok {
		if c.Level != "" {
			return c.Level
		}
		if c.Undo {
			return cmp.Or(r.Ask, AskHigh)
		}
	}
	return r.asks()
}

// asks is the lowest level that stops r.
func (r *Run) asks() string {
	ask := cmp.Or(r.Ask, AskHigh)
	if ask == AskHigh && r.Pace.Raised != "" {
		return AskMedium
	}
	return ask
}

// alone reports whether c is a card of its own that holds the approval, at
// the level r asks about; any other card is listed in the digest.
func (r *Run) alone(c BriefCard) bool {
	switch r.asks() {
	case AskAll:
		return true
	case AskMedium:
		return c.level() != review.LevelLow
	}
	return c.high()
}

// unasked reports whether c is a high decision of a kind the reviewer chose
// not to be asked about.
func (r *Run) unasked(c BriefCard) bool {
	return c.Agent && c.Kind != "" && len(r.Pace.Kinds) > 0 && !slices.Contains(r.Pace.Kinds, c.Kind)
}

var paceProposalRE = regexp.MustCompile(`^[-*\s]*(medium|all)\b[\s:,.-]*(.*)$`)

const (
	pacePlan    = besideQuestion + "pace-plan-"
	pacePlanYes = "Yes, for this run"
	pacePlanNo  = "No, ask me only what matters"
)

// paceProposal is the card for a pace the plan proposes from the task's own
// words (its "Ask me" part), and the level it proposes. There is none when
// the reviewer or the repository already set one.
func paceProposal(r *Run, plan string) (*review.QuestionSet, string) {
	if r.Ask != "" {
		return nil, ""
	}
	for _, line := range planSection(plan, "Ask me") {
		m := paceProposalRE.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		prompt := "The agent proposes to ask you about " + map[string]string{AskMedium: "design choices too", AskAll: "every decision"}[m[1]] + " in this run."
		if why := OneLine(m[2], 160); why != "" {
			prompt += " It read this in the task: " + why
		}
		rec := 0
		return &review.QuestionSet{ID: pacePlan + r.ID, File: approvalFile, NoWork: true, Kind: review.QuestionKindFile, Level: review.LevelLow,
			Steps: []review.QuestionStep{{ID: "ask", Header: "Ask me", Prompt: prompt + "\n\nUse it?",
				Options: []review.QuestionOption{{Label: pacePlanYes}, {Label: pacePlanNo, Detail: "The default. The rest is listed for you."}}, Recommended: &rec}}}, m[1]
	}
	return nil, ""
}

// takePace takes up the repository's kept choices, once, and a choice the
// reviewer made on the run's page.
func (d Deps) takePace(ctx context.Context, r *Run) {
	p := &r.Pace
	if !p.Loaded {
		p.Loaded = true
		kept := loadRepoSettings(d.Library)[repoKey(ctx, r.Repo)]
		if r.Ask == "" {
			r.Ask = kept.Ask
		} else if r.Ask != kept.Ask {
			// Given when the run started: the answer is kept for the next run.
			_ = d.keepPace(ctx, r, func(s *RepoSettings) { s.Ask = r.Ask })
		}
		if len(kept.Kinds) > 0 {
			p.Kinds = kept.Kinds
		}
	}
	c, ok := d.Store.PendingPace(r.ID)
	if !ok {
		return
	}
	_ = os.Remove(d.path(r, PaceFile))
	if c.Undo {
		p.Raised, p.Undone = "", true
		d.say(r, "You took back the slow-down: only what matters stops the run again.")
	}
	if !ValidAsk(c.Level) {
		return
	}
	// The reviewer's own choice: a raise handcar made no longer applies.
	r.Ask, p.Raised = c.Level, ""
	d.say(r, "You set what stops the run: "+askWords[c.Level]+"."+d.keptNote(ctx, r, c.Keep, func(s *RepoSettings) { s.Ask = c.Level }))
}

// askWords says a level as the page does.
var askWords = map[string]string{AskHigh: "only what matters", AskMedium: "design choices too", AskAll: "everything"}

// AskWords is level as the pages say it.
func AskWords(level string) string { return askWords[cmp.Or(level, AskHigh)] }

// AskLabel is AskWords as a label, with a capital.
func AskLabel(level string) string { return upperFirst(AskWords(level)) }

func (d Deps) say(r *Run, note string) {
	fmt.Fprintf(d.Out, "PACE   %s\n", note)
	d.Store.record(r.ID, Entry{Note: note})
}

// keptNote keeps a choice for r's repository when the reviewer asked for
// that, and is what the run then says after its note.
func (d Deps) keptNote(ctx context.Context, r *Run, keep bool, set func(*RepoSettings)) string {
	if !keep || d.keepPace(ctx, r, set) != nil {
		return ""
	}
	return " Kept for this repository."
}

func (d Deps) keepPace(ctx context.Context, r *Run, set func(*RepoSettings)) error {
	key := repoKey(ctx, r.Repo)
	return updateRepoSettings(d.Library, func(all map[string]RepoSettings) (bool, error) {
		s := all[key]
		set(&s)
		all[key] = s
		return true, nil
	})
}

// stopped counts the stop a review opens, once for a stage of a round, and
// starts the clock on the reviewer's time.
func (r *Run) stopped() {
	p := &r.Pace
	if key := fmt.Sprintf("%s:%d:%d", r.Stage, r.Rounds, r.At); key != p.LastStop {
		p.Stops, p.LastStop = p.Stops+1, key
	}
	if p.Since.IsZero() {
		p.Since = time.Now()
	}
}

// resumed stops that clock.
func (r *Run) resumed() {
	if p := &r.Pace; !p.Since.IsZero() {
		p.Waited += time.Since(p.Since)
		p.Since = time.Time{}
	}
}

// slow reports whether r is slowing down, and says how.
func (r *Run) slow() (string, bool) {
	p := r.Pace
	worked := time.Since(r.CreatedAt) - p.Waited
	if p.Waited > worked && p.Waited > slowWait {
		return fmt.Sprintf("it waited %s on you and worked %s", span(p.Waited), span(max(worked, 0))), true
	}
	if p.Stops >= slowStops {
		return fmt.Sprintf("%d stops so far", p.Stops), true
	}
	return "", false
}

// span is a duration as a person says it.
func span(d time.Duration) string {
	d = d.Round(time.Minute)
	if h := int(d.Hours()); h > 0 {
		return fmt.Sprintf("%d h %d min", h, int(d.Minutes())-h*60)
	}
	return fmt.Sprintf("%d min", int(d.Minutes()))
}

// paceQuestions are the cards about the pace the review that opens now
// carries: the offer to ask less, and what should stop a run. Each is asked
// once in a run, is low, and holds nothing.
func (d Deps) paceQuestions(r *Run, file string) []review.QuestionSet {
	p := &r.Pace
	var out []review.QuestionSet
	if p.Streak >= fastStreak && !p.Offered && r.asks() != AskHigh {
		p.Offered = true
		rec := 0
		out = append(out, review.QuestionSet{ID: paceFast + r.ID, File: file, NoWork: true, Kind: review.QuestionKindFile, Level: review.LevelLow,
			Steps: []review.QuestionStep{
				{ID: "less", Header: "Ask less?",
					Prompt: fmt.Sprintf("You accepted %d recommendations in a row, each in under %d seconds. Should the agent decide questions like these from now on, and list them for you?", p.Streak, int(fastWithin.Seconds())),
					Options: []review.QuestionOption{
						{Label: paceYes, Detail: "Design choices go to the Decided for you list."},
						{Label: paceNo},
					}, Recommended: &rec},
				{ID: "keep", Header: "For", Prompt: "For this repository, or this run only?",
					Options: []review.QuestionOption{{Label: paceKeep}, {Label: paceRunOnly}}},
			}})
	}
	// One card about the pace at a time: the offer first.
	if why, slow := r.slow(); slow && !p.SlowAsked && len(out) == 0 {
		p.SlowAsked = true
		var opts []review.QuestionOption
		for _, k := range HighKinds {
			st := p.Stats[k.ID]
			detail := "Not asked yet."
			if st.Asked > 0 {
				detail = fmt.Sprintf("Asked %s in this run. You took the answer as it was %s.", times(st.Asked), times(st.Fine))
			}
			opts = append(opts, review.QuestionOption{Label: k.Label, Detail: detail})
		}
		out = append(out, review.QuestionSet{ID: paceSlow + r.ID, File: file, NoWork: true, Kind: review.QuestionKindFile, Level: review.LevelLow,
			Steps: []review.QuestionStep{
				{ID: "kinds", Header: "Ask me about", Multi: true,
					Prompt:  "This run is slowing down: " + why + ". What should stop a run for you? The rest goes to the Decided for you list.\n\nAlways asked, whatever you tick: a skipped test, a removed assertion, a CI or hook change, a merge, a release.",
					Options: opts},
				{ID: "keep", Header: "For", Prompt: "For this repository, or this run only?",
					Options: []review.QuestionOption{{Label: paceKeep}, {Label: paceRunOnly}, {Label: paceNoChange, Detail: "Nothing changes."}}},
			}})
	}
	return out
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// paceAnswers reads what the reviewer answered on the pace cards of the
// review that just ended. An unanswered card changes nothing.
func (d Deps) paceAnswers(ctx context.Context, r *Run) {
	p := &r.Pace
	store := r.ReviewStore
	if store == "" || (!p.Offered && !p.SlowAsked) {
		return // no card about the pace was asked
	}
	// Each answer is taken once: a review is read more than once, and one
	// store serves every review of the run.
	fresh := func(id string) bool {
		at := d.Reviews.AnsweredAt(store, id)
		return !at.IsZero() && count(p, fmt.Sprintf("pace:%s@%d", id, at.UnixNano()))
	}
	keep := func(id string) (bool, bool) {
		picked, _, err := d.Reviews.StepAnswer(store, id, "keep")
		return err == nil && slices.Contains(picked, paceKeep), err == nil && slices.Contains(picked, paceNoChange)
	}
	if p.Offered {
		if picked, _, err := d.Reviews.StepAnswer(store, paceFast+r.ID, "less"); err == nil && slices.Contains(picked, paceYes) && fresh(paceFast+r.ID) {
			r.Ask, p.Raised = AskHigh, ""
			forRepo, _ := keep(paceFast + r.ID)
			d.say(r, "You chose to be asked only what matters."+d.keptNote(ctx, r, forRepo, func(s *RepoSettings) { s.Ask = AskHigh }))
		}
	}
	if !p.SlowAsked {
		return
	}
	picked, _, err := d.Reviews.StepAnswer(store, paceSlow+r.ID, "kinds")
	if err != nil || len(picked) == 0 {
		return
	}
	forRepo, not := keep(paceSlow + r.ID)
	if not || !fresh(paceSlow+r.ID) {
		return
	}
	var kinds, labels []string
	for _, k := range HighKinds {
		if slices.Contains(picked, k.Label) {
			kinds, labels = append(kinds, k.ID), append(labels, strings.ToLower(k.Label[:1])+k.Label[1:])
		}
	}
	if kinds == nil {
		return // none of the answers is a kind: nothing to go by
	}
	p.Kinds = kinds
	d.say(r, "You chose what stops a run: "+strings.Join(labels, ", ")+". The agent's other decisions are listed, not asked."+d.keptNote(ctx, r, forRepo, func(s *RepoSettings) { s.Kinds = kinds }))
}

func count(p *Pace, key string) bool {
	if p.Counted[key] {
		return false
	}
	if p.Counted == nil {
		p.Counted = map[string]bool{}
	}
	p.Counted[key] = true
	return true
}

// answer is one card's answer, for the pace.
type paceAnswer struct {
	card  BriefCard
	fine  bool // the reviewer let it stand; else they asked for a change
	alone bool // a card of its own, not an entry of the digest
}

// paceFrom reads the pace from the answers of the review that just ended:
// each answer is counted once.
func (d Deps) paceFrom(r *Run, answers []paceAnswer) {
	p := &r.Pace
	type timed struct {
		at   time.Time
		fine bool
	}
	var quick []timed
	for _, a := range answers {
		if !count(p, "answer:"+r.ReviewStore+":"+a.card.ID) {
			continue
		}
		if !a.fine && a.card.Agent {
			p.Reversals++
		}
		if !a.alone {
			continue
		}
		if kind := a.card.Kind; a.card.Agent && kind != "" {
			st := p.Stats[kind]
			st.Asked++
			if a.fine {
				st.Fine++
			}
			if p.Stats == nil {
				p.Stats = map[string]KindStat{}
			}
			p.Stats[kind] = st
		}
		quick = append(quick, timed{d.Reviews.AnsweredAt(r.ReviewStore, a.card.ID), a.fine})
	}
	// The streak: each answer the recommended one, soon after the one before.
	// The first of a review has none before it, and counts when recommended:
	// how long the reviewer took to open the page says nothing.
	sort.SliceStable(quick, func(i, k int) bool { return quick[i].at.Before(quick[k].at) })
	var prev time.Time
	for _, a := range quick {
		if a.fine && !a.at.IsZero() && (prev.IsZero() || a.at.Sub(prev) <= fastWithin) {
			p.Streak++
		} else {
			p.Streak = 0
		}
		prev = a.at
	}
	if count(p, "marks:"+r.ReviewStore) && r.ReviewStore != "" {
		p.Marks += len(library.AskedMarks(r.ReviewStore))
	}
	// Slower: handcar asks more by itself, for this run only.
	if p.Raised != "" || p.Undone || cmp.Or(r.Ask, AskHigh) != AskHigh {
		return
	}
	switch {
	case p.Marks > 0:
		p.Raised = "You marked a decision \"You should have asked\", so the agent now asks design choices too, until the run ends."
	case p.Reversals >= slowReversals:
		p.Raised = fmt.Sprintf("You reversed %d decisions in this run, so the agent now asks design choices too, until the run ends.", p.Reversals)
	default:
		return
	}
	d.say(r, p.Raised)
}

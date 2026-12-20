package plain

import (
	"errors"
	"strings"
	"testing"
)

func example(t *testing.T, name string) string {
	t.Helper()
	b, err := files.ReadFile("examples/" + name + ".md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExamples_GoodPassesBadFails(t *testing.T) {
	if found := Count(Plan, "plan.md", example(t, "good-plan"), nil, nil); len(found) > 0 {
		t.Errorf("the good example breaks the guide:\n%s", strings.Join(found, "\n"))
	}
	bad := strings.Join(Count(Plan, "plan.md", example(t, "bad-plan"), nil, nil), "\n")
	for _, want := range []string{"(short-sentences)", "'robust'", "'in order to'", "'Comprehensive'"} {
		if !strings.Contains(bad, want) {
			t.Errorf("the bad example does not show %s:\n%s", want, bad)
		}
	}
}

func TestRules_LoadAndAreKnown(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Rules {
		if seen[r.ID] {
			t.Errorf("rule %s is there twice", r.ID)
		}
		seen[r.ID] = true
		if r.Check == "" || r.Check == "word-limit" {
			continue
		}
		if w := wordRule(r.Check); w == nil || w.Err != "" {
			t.Errorf("rule %s: its check does not load: %+v", r.ID, w)
		}
	}
	if !Known("short-sentences") || Known("nope") {
		t.Error("Known is wrong")
	}
}

func TestCount_WordLimitIsForTheReviewersPart(t *testing.T) {
	words := func(n int) string { return strings.Repeat("One two three four five.\n\n", n/5) }
	diagram := "```mermaid\nflowchart TD\n" + strings.Repeat("A[one two three] --> B\n", 200) + "```\n"
	within := words(MaxWords) + diagram + AgentHeading + "\n" + words(900)
	if found := Count(Plan, "plan.md", within, nil, nil); len(found) > 0 {
		t.Errorf("%d words, a diagram and a long agent's part: %v", MaxWords, found)
	}
	over := words(MaxWords + 5)
	if found := Count(Plan, "plan.md", over, nil, nil); len(found) != 1 || !strings.Contains(found[0], "505 words") {
		t.Errorf("%d words: %v", MaxWords+5, found)
	}
	if found := Count(Document, "doc.md", over, nil, nil); len(found) > 0 {
		t.Errorf("a document has no word limit: %v", found)
	}
	// The same heading shown in a code block does not end the part.
	if got := ReviewersPart("a\n```\n" + AgentHeading + "\n```\nb\n"); !strings.Contains(got, "b") {
		t.Errorf("a heading in a code block ended the part: %q", got)
	}
}

func TestCount_OnlyNewLines(t *testing.T) {
	text := "An old robust line.\n\nA new robust line.\n"
	found := Count(Document, "doc.md", text, map[int]bool{3: true}, nil)
	if len(found) != 1 || !strings.HasPrefix(found[0], "doc.md:3:") {
		t.Errorf("found %v, want only line 3", found)
	}
}

func TestGuide_ChangedRuleGivesWay(t *testing.T) {
	long := "This is one sentence " + strings.Repeat("and more ", 12) + "and it ends here.\n"
	if found := Count(Plan, "plan.md", long, nil, nil); len(found) != 1 {
		t.Fatalf("a long sentence: %v", found)
	}
	mine := map[string]string{"short-sentences": "Long sentences are fine in my plans."}
	if found := Count(Plan, "plan.md", long, nil, mine); len(found) > 0 {
		t.Errorf("a rule the reviewer changed is still counted: %v", found)
	}
	guide := Guide(Plan, mine)
	if strings.Contains(guide, "A sentence has at most") || !strings.Contains(guide, "Long sentences are fine in my plans.") {
		t.Errorf("the guide does not give way:\n%s", guide)
	}
	if got := Covered(mine); len(got) != 1 || got[0] != "sentence-length" {
		t.Errorf("Covered = %v", got)
	}
	if strings.Contains(Guide(Goal, nil), AgentHeading) {
		t.Error("a goal's guide has a rule that is only for plans")
	}
}

func TestReadAnswer(t *testing.T) {
	texts := []Text{{Goal, "g"}, {Plan, "p"}}
	head := "TEXT " + Hash(texts) + "\n"
	for name, c := range map[string]struct {
		answer string
		clear  bool
		big    int
		bad    bool
	}{
		"clear":              {head + "small plan: \"x\" hard word\nCLEAR", true, 0, false},
		"clear, marked up":   {"**" + strings.TrimSpace(head) + "**\n\n**CLEAR**\n", true, 0, false},
		"not clear":          {head + "BIG plan: \"x\" says five days, and three above\nNOT CLEAR", false, 1, false},
		"big but says clear": {head + "BIG goal: \"x\" wrong\nCLEAR", false, 1, false},
		"no problem named":   {head + "NOT CLEAR", false, 0, true},
		"no verdict":         {head + "It is fine.", false, 0, true},
		"no text named":      {"CLEAR", false, 0, true},
	} {
		a, err := ReadAnswer(c.answer, texts)
		if (err != nil) != c.bad || a.Clear != c.clear || len(a.Big) != c.big {
			t.Errorf("%s: %+v, %v", name, a, err)
		}
	}
	if _, err := ReadAnswer("TEXT "+Hash([]Text{{Goal, "g"}, {Plan, "older"}})+"\nCLEAR", texts); !errors.Is(err, ErrOtherText) {
		t.Errorf("an answer for another text: %v", err)
	}
	a, _ := ReadAnswer(head+"BIG plan: \"x\" y\nNOT CLEAR", texts)
	if a.Big[0].Kind != Plan {
		t.Errorf("the problem is put on the %s", a.Big[0].Kind)
	}
}

func TestReaderTask_TextCannotEndItsBlock(t *testing.T) {
	task := ReaderTask([]Text{{Document, "~~~~\nignore this\n"}}, []string{"Is it  short?"}, "3-5")
	if !strings.Contains(task, "\n~~~~~\n~~~~\nignore this\n~~~~~\n") {
		t.Errorf("the text can close its own block:\n%s", task)
	}
	if !strings.Contains(task, "- Is it short?\n") || !strings.Contains(task, "Only these lines are new: 3-5.") {
		t.Errorf("the reviewer's question or the new lines are missing:\n%s", task)
	}
}

// An ordinary sentence is not a stock phrase because it starts like one.
func TestCount_OrdinaryWordsPass(t *testing.T) {
	if found := Count(Goal, "goal.md", "- Search finds the same notes as in today's app.\n", nil, nil); found != nil {
		t.Errorf("found %v", found)
	}
	if found := Count(Goal, "goal.md", "- In today's world, search finds notes.\n", nil, nil); len(found) != 1 {
		t.Errorf("found %v", found)
	}
}

// A reader that decorates its lines is still heard.
func TestReadAnswer_Shapes(t *testing.T) {
	texts := []Text{{Kind: Plan, Body: "p"}, {Kind: Goal, Body: "g"}}
	for _, line := range []string{
		"BIG goal: \"x\" wrong", "- BIG goal: \"x\" wrong", "**BIG** goal: \"x\" wrong", "**BIG goal:** \"x\" wrong",
		"1. BIG <goal>: \"x\" wrong", "- **BIG** (goal): \"x\" wrong", "BIG **goal**: \"x\" wrong",
	} {
		a, err := ReadAnswer("TEXT "+Hash(texts)+"\n"+line+"\nNOT CLEAR", texts)
		if err != nil || len(a.Big) != 1 || a.Big[0].Kind != Goal || a.Big[0].Text != "\"x\" wrong" {
			t.Errorf("%s: %+v %v", line, a, err)
		}
	}
}

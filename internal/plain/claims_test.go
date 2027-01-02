package plain_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/plain"
)

func TestFindNumbers(t *testing.T) {
	doc := "# 12 things\n\nIt takes **3 seconds** on v0.25.15, see #431.\n\n1. Two of 60 runs fail (`exit 7`).\n2. [Half](http://a.example/99) of M3 is done on 2026-12-26.\n\n```\n42\n```\n\n| é 1,565 bytes | sha256 |\n"
	var got []string
	for _, s := range plain.FindNumbers(doc) {
		got = append(got, fmt.Sprintf("L%d %s", s.Line, s.Around))
	}
	want := []string{
		"L3 It takes **3 seconds** on v0.25.15, see #431.",
		"L5 1. Two of 60 runs fail (`exit 7`).",
		"L5 1. Two of 60 runs fail (`exit 7`).",
		"L6 2. [Half](http://a.example/99) of M3 is don",
		"L12 | é 1,565 bytes | sha256 |",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestClaims_BadAnswer(t *testing.T) {
	doc := "# A\n\nIt takes 3 seconds.\nIt took\n5 seconds before.\n"
	hash := plain.ClaimsHash(doc)
	good := `Sure: {"check":"` + hash + `","skipped":[],"rows":[{"quote":"takes 3 seconds","problems":["no source","Disagrees","odd"],"other":"took 5 seconds","compared":"n/a"},{"quote":"made up words"}]}`
	got, missed, err := plain.ReadClaims(good, hash, doc)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Problems, []string{plain.Disagrees, plain.NoSource}) || got[0].Other != "took 5 seconds" || got[0].Compared != "" || len(missed) != 0 {
		t.Fatalf("%+v, %v, %v", got, missed, err)
	}
	for name, bad := range map[string]string{
		"no JSON":           "I cannot.",
		"another text":      strings.Replace(good, hash, "0123456789ab", 1),
		"no rows":           `{"check":"` + hash + `"}`,
		"only made up rows": `{"check":"` + hash + `","rows":[{"quote":"made up words"}]}`,
	} {
		if got, _, err := plain.ReadClaims(bad, hash, doc); err == nil {
			t.Errorf("%s counts as an answer: %+v", name, got)
		}
	}
	if got, missed, err := plain.ReadClaims(`{"check":"`+hash+`","skipped":["L3"],"rows":[]}`, hash, doc); err != nil || len(got) != 0 || !slices.Equal(missed, []int{5}) {
		t.Errorf("a document with no claims: %+v, %v, %v", got, missed, err)
	}
}

func TestFindNumbers_Fences(t *testing.T) {
	doc := "```x``` takes 3 s\n\n````\n4\n```\n~~~\n5\n````\n6 mails\n"
	var got []int
	for _, s := range plain.FindNumbers(doc) {
		got = append(got, s.Line)
	}
	if !slices.Equal(got, []int{1, 9}) {
		t.Errorf("lines %v", got)
	}
}

// A quote counts when its words are in the text, whatever is between them, also a
// space that does not break. A file with "\r\n" is the same text as one without.
func TestClaims_QuoteIsInTheText(t *testing.T) {
	doc := "It holds 500\xc2\xa0mails\r\nin all.\r\n"
	hash := plain.ClaimsHash("It holds 500\xc2\xa0mails\nin all.\n")
	if hash != plain.ClaimsHash(doc) || !strings.Contains(plain.ClaimsTask(doc), hash) {
		t.Fatal("the end of a line changes the hash")
	}
	got, _, err := plain.ReadClaims(`{"check":"`+hash+`","rows":[{"quote":"500 mails in all"},{"quote":"600 mails"},{"quote":"500  mails in all","why":"again"}]}`, hash, doc)
	if err != nil || len(got) != 1 || got[0].Quote != "500 mails in all" {
		t.Errorf("%+v, %v", got, err)
	}
}

// The reader that the browser tests use answers this question too.
func TestClaimsTask_FakeReader(t *testing.T) {
	doc := "# A\n\nAn UNSOURCED 3 seconds.\nThere are 60 in all.\n\n- DISAGREES: 50 in all.\n- It takes 2 MEASURED seconds.\n"
	answer, err := execrun.ClaudeReader{Bin: execruntest.FakeReader(t)}.Read(context.Background(), plain.ClaimsTask(doc))
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := plain.ReadClaims(answer, plain.ClaimsHash(doc), doc)
	if err != nil || len(got) != 3 || got[0].Quote != "An UNSOURCED 3 seconds." || got[1].Other != "There are 60 in all." || got[2].Source != "the test" || len(got[2].Problems) != 0 {
		t.Fatalf("%+v, %v\n%s", got, err, answer)
	}
}

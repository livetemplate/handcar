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
	got, err := plain.ReadClaims(good, hash, doc)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Problems, []string{plain.Disagrees, plain.NoSource}) || got[0].Other != "took 5 seconds" || got[0].Compared != "" {
		t.Fatalf("%+v, %v", got, err)
	}
	for name, bad := range map[string]string{
		"no JSON":           "I cannot.",
		"another text":      strings.Replace(good, hash, "0123456789ab", 1),
		"no rows":           `{"check":"` + hash + `"}`,
		"only made up rows": `{"check":"` + hash + `","rows":[{"quote":"made up words"}]}`,
	} {
		if got, err := plain.ReadClaims(bad, hash, doc); err == nil {
			t.Errorf("%s counts as an answer: %+v", name, got)
		}
	}
	if got, err := plain.ReadClaims(`{"check":"`+hash+`","rows":[]}`, hash, doc); err != nil || len(got) != 0 {
		t.Errorf("a document with no claims: %+v, %v", got, err)
	}
}

// The reader that the browser tests use answers this question too.
func TestClaimsTask_FakeReader(t *testing.T) {
	doc := "# A\n\nAn UNSOURCED 3 seconds.\nThere are 60 in all.\n\n- DISAGREES: 50 in all.\n- It takes 2 MEASURED seconds.\n"
	answer, err := execrun.ClaudeReader{Bin: execruntest.FakeReader(t)}.Read(context.Background(), plain.ClaimsTask(doc))
	if err != nil {
		t.Fatal(err)
	}
	got, err := plain.ReadClaims(answer, plain.ClaimsHash(doc), doc)
	if err != nil || len(got) != 3 || got[0].Quote != "An UNSOURCED 3 seconds." || got[1].Other != "There are 60 in all." || got[2].Source != "the test" || len(got[2].Problems) != 0 {
		t.Fatalf("%+v, %v\n%s", got, err, answer)
	}
}

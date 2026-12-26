package plain_test

import (
	"context"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/plain"
)

func TestReadOutlineAnswer(t *testing.T) {
	lines := []plain.OutlineLine{{Section: "A", Wants: "One."}, {Section: "A > B", Wants: "Two."}}
	hash := plain.OutlineHash(lines, "# A\n")
	good := `Here it is: {"check": "` + hash + `", "lines": [{"n":2,"holds":"No","says":"x\n y","why":"w","quote":"q r"},{"n":1,"holds":"yes","says":"s"}]} Done.`
	got, err := plain.ReadOutlineAnswer(good, hash, 2)
	if err != nil || !got[0].Holds || got[1].Holds || got[1].Says != "x y" || got[1].Quote != "q r" {
		t.Fatalf("%+v, %v", got, err)
	}
	for name, bad := range map[string]string{
		"no JSON":         "I cannot.",
		"another text":    strings.Replace(good, hash, "0123456789ab", 1),
		"a line left out": strings.Replace(good, `,{"n":1,"holds":"yes","says":"s"}`, "", 1),
		"twice one line":  strings.Replace(good, `"n":1`, `"n":2`, 1),
		"no such line":    strings.Replace(good, `"n":1`, `"n":3`, 1),
		"neither yes no":  strings.Replace(good, `"yes"`, `"maybe"`, 1),
	} {
		if got, err := plain.ReadOutlineAnswer(bad, hash, 2); err == nil {
			t.Errorf("%s counts as an answer: %+v", name, got)
		}
	}
}

// The reader that the browser tests use answers the question as a real one does.
func TestOutlineTask_FakeReader(t *testing.T) {
	lines := []plain.OutlineLine{{Section: "A", Wants: "It is \"here\"."}, {Section: "A > B", Wants: "A MISSING point."}}
	doc := "# A\n\n~~~~\ncode\n~~~~\n\n## B\n"
	answer, err := execrun.ClaudeReader{Bin: execruntest.FakeReader(t)}.Read(context.Background(), plain.OutlineTask(lines, doc))
	if err != nil {
		t.Fatal(err)
	}
	got, err := plain.ReadOutlineAnswer(answer, plain.OutlineHash(lines, doc), 2)
	if err != nil || !got[0].Holds || got[1].Holds || got[1].Why == "" {
		t.Fatalf("%+v, %v\n%s", got, err, answer)
	}
}

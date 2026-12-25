package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/checks"
)

// handcar's checks of the document count, queue and are ignored as the file's
// other checks are. What a reader finds later takes the place of what was there.
func TestDocumentChecks(t *testing.T) {
	c := checksController(t)
	c.SingleFile = "doc.md"
	runs := 0
	finds := func(word string) func([]string) []checks.Result {
		return func(lines []string) []checks.Result {
			runs++
			r := checks.Result{ID: "plain-words", Name: "Plain words", Status: checks.StatusPass, Source: checks.SourceGuide}
			for i, l := range lines {
				if at := strings.Index(l, word); at >= 0 {
					r.Status = checks.StatusFail
					r.Findings = append(r.Findings, checks.Finding{Line: i + 1, EndLine: i + 1, FromCol: at, ToCol: at + len(word), Message: "Say " + word + " in plain words."})
				}
			}
			return []checks.Result{r}
		}
	}
	c.DocumentChecks = NewDocumentChecks(finds("very"))
	var text []string
	for _, l := range mdDiff().Lines {
		text = append(text, l.Content)
	}
	if err := os.WriteFile(filepath.Join(c.RepoPath, "doc.md"), []byte(strings.Join(text, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var s HandcarState
	s.SelectedFile = "doc.md"
	d := mdDiff()
	c.showDiff(&s, d)
	c.showDiff(&s, d)
	if r := resultByID(t, s, "plain-words"); r.Status != checks.StatusFail || len(r.Findings) != 1 || r.Findings[0].Line != 25 || runs != 1 {
		t.Fatalf("after %d runs: %+v", runs, r)
	}
	if cs := s.CheckSummary(); cs.Total != len(s.Checks.Results) || !cs.Failing {
		t.Errorf("summary %+v", cs)
	}
	id := map[string]interface{}{"id": "plain-words", "index": 0}
	queued, err := c.QueueFinding(s, checksCtx("queueFinding", id))
	if err != nil || len(queued.Comments) != 1 || queued.Comments[0].Check != "plain-words" {
		t.Fatalf("queued %+v %v", queued.Comments, err)
	}
	if s, err = c.DismissFinding(s, checksCtx("dismissFinding", id)); err != nil {
		t.Fatal(err)
	}
	if r := resultByID(t, s, "plain-words"); r.Status != checks.StatusPass || r.Dismissed != 1 {
		t.Errorf("ignored: %+v", r)
	}

	c.ShowDocumentChecks(finds("Title"))
	c.reapplyChecks(&s)
	if r := resultByID(t, s, "plain-words"); len(r.Findings) != 1 || r.Findings[0].Line != 1 {
		t.Errorf("a later check: %+v", r)
	}

	// Another file has only its own checks.
	other := mdDiff()
	other.Path = "other.md"
	s.SelectedFile = "other.md"
	c.showDiff(&s, other)
	if _, ok := s.checkResult("plain-words"); ok {
		t.Error("another file got the document's checks")
	}
}

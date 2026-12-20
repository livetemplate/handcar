package skills

import (
	"testing"

	"github.com/livetemplate/handcar/internal/checks"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
)

func TestGuide_TurnedOffStaysOff(t *testing.T) {
	env := Env{LibDir: t.TempDir(), Home: t.TempDir()}
	mine := library.Learning{ID: "l0000000000aa", Text: "Long sentences are fine.", Scope: library.DefaultScope,
		Status: library.StatusAccepted, Changes: []string{"short-sentences"}, UpdatedAt: "2026-01-01T00:00:00Z"}
	appendLearning(t, env.LibDir, mine)
	has := func(id string) bool {
		for _, r := range checks.Load(checks.UserDirs("", env.LearnedDir())...).Rules {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	if !has("sentence-length") {
		t.Fatal("the built-in check is missing before the sync")
	}
	// Each launch syncs again, also after an update: the rule stays off.
	for range 2 {
		if _, err := Sync(env, library.LoadLearnings(env.LibDir)); err != nil {
			t.Fatal(err)
		}
		if has("sentence-length") || !has("weasel-words") {
			t.Fatalf("sentence-length %v, weasel-words %v; want only the first off", has("sentence-length"), has("weasel-words"))
		}
		if got := library.ChangedRules(library.LoadLearnings(env.LibDir), plain.Plan)["short-sentences"]; got != mine.Text {
			t.Fatalf("the guide says %q", got)
		}
	}
	// Undo brings the rule back, in the guide and in the checks.
	if err := library.Undo(env.LibDir, []string{mine.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(env, library.LoadLearnings(env.LibDir)); err != nil {
		t.Fatal(err)
	}
	if !has("sentence-length") || len(library.ChangedRules(library.LoadLearnings(env.LibDir), plain.Plan)) != 0 {
		t.Error("undoing the lesson did not bring the rule back")
	}
}

// A lesson about one kind of text changes the rule there and nowhere else.
func TestGuide_ChangedForPlansOnly(t *testing.T) {
	ls := []library.Learning{{ID: "l0000000000aa", Text: "Long plans are fine.", Scope: library.PlanText.Scope, Status: library.StatusAccepted, Changes: []string{"short-sentences"}}}
	if len(library.ChangedRules(ls, plain.Plan)) != 1 || len(library.ChangedRules(ls, plain.Goal)) != 0 || len(library.ChangedRules(ls, plain.Document)) != 0 {
		t.Error("a lesson about plans reached another kind of text")
	}
}

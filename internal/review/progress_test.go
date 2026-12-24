package review

import (
	"os"
	"testing"
	"time"
)

// The newest note shows while the agent is on the comment, and folds with the
// rest once the work on it is finished.
func TestProgress_Views(t *testing.T) {
	note := func(at int64, body string) ProgressNote { return ProgressNote{TargetID: "c", Body: body, At: at} }
	reply := func(at int64, who string) ThreadEntry {
		return ThreadEntry{TargetID: "c", Author: who, Body: "x", At: at}
	}
	two := []ProgressNote{note(10, "first"), note(20, "second")}
	for name, tc := range map[string]struct {
		comment Comment
		thread  []ThreadEntry
		notes   []ProgressNote
		now     string
		past    int
	}{
		"at work":                            {notes: two, now: "second"},
		"replied":                            {notes: two, thread: []ThreadEntry{reply(30, AuthorAgent)}, past: 2},
		"done, no reply":                     {notes: two, comment: Comment{Processed: true}, past: 2},
		"resolved by the reviewer":           {notes: two, comment: Comment{Resolved: true}, past: 2},
		"an earlier reply":                   {notes: two, thread: []ThreadEntry{reply(5, AuthorAgent)}, now: "second"},
		"sent back, nothing new yet":         {notes: two, comment: Comment{Processed: true}, thread: []ThreadEntry{reply(30, AuthorAgent), reply(40, AuthorReviewer)}, past: 2},
		"sent back, at work again":           {notes: append(two, note(50, "third")), comment: Comment{Processed: true}, thread: []ThreadEntry{reply(30, AuthorAgent), reply(40, AuthorReviewer)}, now: "third"},
		"resolved, sent back, at work again": {notes: append(two, note(50, "third")), comment: Comment{Resolved: true}, thread: []ThreadEntry{reply(30, AuthorAgent), reply(40, AuthorReviewer)}, now: "third"},
		// Done with no reply, then put back on the queue: no agent is on it yet.
		"put back on the queue": {notes: []ProgressNote{{TargetID: "c", Body: "first", At: 10, Closed: true}}, past: 1},
		"put back, at work":     {notes: []ProgressNote{{TargetID: "c", Body: "first", At: 10, Closed: true}, note(20, "second")}, now: "second"},
		"no notes":              {},
	} {
		tc.comment.ID = "c"
		v := HandcarState{Comments: []Comment{tc.comment}, ThreadEntries: tc.thread, Progress: tc.notes}.ProgressViews()["c"]
		now := ""
		if v.Now != nil {
			now = v.Now.Body
		}
		if now != tc.now || len(v.Past) != tc.past {
			t.Errorf("%s: now %q past %d, want %q and %d", name, now, len(v.Past), tc.now, tc.past)
		}
	}
}

// A note settles nothing: the comment stays queued, and no thread or count
// changes.
func TestProgress_IsNotAReply(t *testing.T) {
	dir := t.TempDir()
	csvPath := dir + "/" + CommentsFileName
	if err := AppendProgress(dir, "c", "Updating the callers."); err != nil {
		t.Fatal(err)
	}
	if f, err := os.OpenFile(ProgressPath(csvPath), os.O_APPEND|os.O_WRONLY, 0); err == nil {
		_, _ = f.WriteString("{torn")
		f.Close()
	}
	notes := loadProgress(csvPath)
	if len(notes) != 1 || notes[0].Body != "Updating the callers." || notes[0].At == 0 {
		t.Fatalf("notes %+v", notes)
	}
	// A mark of done closes the notes before it.
	if err := AppendJSONL(ProcessedPath(csvPath), ProcessedMark{ID: "c", At: time.Now().UTC().Add(time.Second).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if notes = loadProgress(csvPath); len(notes) != 1 || !notes[0].Closed {
		t.Errorf("after done: %+v", notes)
	}
	c := Comment{ID: "c", File: "a.go", Kind: "line", FromLine: 1, ToLine: 1, Body: "rename"}
	before := HandcarState{Comments: []Comment{c}, QueueGlobal: true}
	after := before
	after.Progress = notes
	if len(loadThreads(csvPath)) != 0 || !commentActionable(c, nil) {
		t.Error("the note entered the thread")
	}
	if before.QueuedCount() != 1 || after.QueuedCount() != 1 || after.AnsweredCount() != 0 || after.DoneCount() != 0 {
		t.Errorf("counts changed: queued %d answered %d done %d", after.QueuedCount(), after.AnsweredCount(), after.DoneCount())
	}
}

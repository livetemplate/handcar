package review

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The Stop hook's question: does the review still hand the agent work, with
// nothing watching?
func TestWaitingForAgent(t *testing.T) {
	store := t.TempDir()
	events := filepath.Join(store, EventsFileName)
	now := time.Now()
	if n, _ := WaitingForAgent(store, now); n != 0 {
		t.Fatalf("no events: %d", n)
	}
	writeLines(t, events,
		`{"event":"ready","seq":0}`,
		`{"event":"snapshot","seq":1,"comments":[{"id":"a"}]}`,
		`{"event":"snapshot","seq":4,"comments":[{"id":"a"},{"id":"b"}],"questions":[{"id":"q"}],"suggestions":[{"id":"s1","verdict":"reject"},{"id":"s2","verdict":"accept"}]}`)
	if n, since := WaitingForAgent(store, now); n != 4 || since != 3 {
		t.Fatalf("want 4 items since 3, got %d since %d", n, since)
	}
	// A watch blocked on the stream delivers the snapshot by itself.
	if err := WriteAgentCursor(store, AgentCursor{Mode: AgentCursorWatch, State: AgentCursorWaiting, DeliveredSeq: 0}); err != nil {
		t.Fatal(err)
	}
	if n, _ := WaitingForAgent(store, now); n != 0 {
		t.Fatalf("a watch is waiting: %d", n)
	}
	// The same cursor gone stale is no watch.
	if n, _ := WaitingForAgent(store, now.Add(2*AgentCursorStale)); n != 4 {
		t.Fatalf("a stale watch: %d", n)
	}
	// An empty latest snapshot is no work; an ended review is none either.
	if err := os.Remove(AgentCursorPath(filepath.Join(store, CommentsFileName))); err != nil {
		t.Fatal(err)
	}
	writeLines(t, events, `{"event":"snapshot","seq":1,"comments":[{"id":"a"}]}`, `{"event":"snapshot","seq":2,"comments":[]}`)
	if n, _ := WaitingForAgent(store, now); n != 0 {
		t.Fatalf("empty snapshot: %d", n)
	}
	writeLines(t, events, `{"event":"snapshot","seq":1,"comments":[{"id":"a"}]}`, `{"event":"end","seq":2}`)
	if n, _ := WaitingForAgent(store, now); n != 0 {
		t.Fatalf("ended: %d", n)
	}
}

// A done mark settles an answer only when it was made after it.
func TestHandledSince(t *testing.T) {
	store := t.TempDir()
	csv := filepath.Join(store, CommentsFileName)
	answered := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	writeLines(t, QuestionAnswersPath(csv), `{"set_id":"c1","step_id":"s","picked":[1],"sent":true,"at":`+strconv.FormatInt(answered.UnixNano(), 10)+`}`)
	mark := func(at time.Time) {
		writeLines(t, ProcessedPath(csv), `{"id":"c1","at":"`+at.Format(time.RFC3339)+`"}`)
	}
	end := func(at time.Time) {
		writeLines(t, EventsPath(csv), `{"event":"ready","seq":0}`, `{"event":"end","seq":1,"ts":"`+at.Format(time.RFC3339)+`"}`)
	}
	end(answered.Add(time.Minute))
	if HandledSince(csv, "c1") {
		t.Fatal("no mark counted as handled")
	}
	mark(answered.Add(-time.Minute))
	if HandledSince(csv, "c1") {
		t.Fatal("a mark from before the answer counted")
	}
	mark(answered)
	if HandledSince(csv, "c1") {
		t.Fatal("a mark in the answer's own second counted")
	}
	mark(answered.Add(2 * time.Second))
	if !HandledSince(csv, "c1") {
		t.Fatal("a mark after the answer did not count")
	}
	// A mark made once the review ended is too late: the reviewer never saw it.
	end(answered.Add(time.Second))
	if HandledSince(csv, "c1") {
		t.Fatal("a mark made after the approval counted")
	}
	// A review with no end event: the mark cannot be placed, so it does not count.
	writeLines(t, EventsPath(csv), `{"event":"ready","seq":0}`)
	if HandledSince(csv, "c1") {
		t.Fatal("a mark counted with no end event to place it before")
	}
	end(answered.Add(time.Minute))
	if !HandledSince(csv, "c1") {
		t.Fatal("a mark made before the approval did not count")
	}
	writeLines(t, ProcessedPath(csv), `{"id":"c1"}`)
	if HandledSince(csv, "c1") {
		t.Fatal("a mark with no time counted")
	}
}

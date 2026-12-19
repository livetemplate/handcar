package review

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// WaitingForAgent is how many items a review's store still hands the agent,
// and the seq to pass `handcar watch --since` to be handed them again. It is
// read from outside the server, by a hook that decides whether an agent may
// end its turn (#348).
//
// 0 when the review has ended, when it never emitted a snapshot, or when a
// `handcar watch` is blocked on the stream right now: that watch delivers the
// next snapshot by itself.
func WaitingForAgent(store string, now time.Time) (items, since int) {
	csvPath := filepath.Join(store, CommentsFileName)
	if c, mtime, err := readAgentCursor(AgentCursorPath(csvPath)); err == nil && c.Attached(mtime, now) {
		return 0, 0
	}
	var last *StreamEvent
	ended := false
	readJSONL(EventsPath(csvPath), func(line []byte) {
		var e StreamEvent
		if json.Unmarshal(line, &e) != nil {
			return
		}
		switch e.Event {
		case "snapshot":
			last = &e
		case "end":
			ended = true
		case "ready": // a review opened again starts over
			last, ended = nil, false
		}
	})
	if last == nil || ended {
		return 0, 0
	}
	if last.Comments != nil {
		items += len(*last.Comments)
	}
	items += len(last.Questions)
	if last.Suggestions != nil {
		for _, sg := range *last.Suggestions {
			// A reject stays in every snapshot; only an accept or a revert is work.
			if sg.Verdict == verdictAccept || sg.Verdict == verdictRevert {
				items++
			}
		}
	}
	return items, last.Seq - 1
}

// HandledSince reports whether the agent marked question set id done after the
// reviewer's latest answer to it and before the review ended. A mark made
// before the answer, or in the same second, does not count: a mark must not be
// able to settle an answer the agent has not seen. Nor does one made once the
// review ended: the reviewer approved without seeing it.
func HandledSince(csvPath, id string) bool {
	if !DoneMarks(csvPath)[id] {
		return false
	}
	var answered int64
	for _, a := range loadQuestionAnswers(QuestionAnswersPath(csvPath)) {
		if a.SetID == id && a.At > answered {
			answered = a.At
		}
	}
	var marked time.Time
	readJSONL(ProcessedPath(csvPath), func(line []byte) {
		var m ProcessedMark
		if json.Unmarshal(line, &m) != nil || m.ID != id {
			return
		}
		// The first mark counts: a later one must not move it past the answer.
		if at, err := time.Parse(time.RFC3339, m.At); err == nil && (marked.IsZero() || at.Before(marked)) && at.Unix() > time.Unix(0, answered).Unix() {
			marked = at
		}
	})
	if marked.IsZero() || marked.Unix() <= time.Unix(0, answered).Unix() {
		return false
	}
	// With no end event that carries a time, the mark cannot be placed before
	// the approval, so it does not count.
	ended := reviewEndedAt(csvPath)
	return !ended.IsZero() && marked.Unix() < ended.Unix()
}

// reviewEndedAt is when the store's review last ended, or zero while it is open.
func reviewEndedAt(csvPath string) time.Time {
	var ended time.Time
	readJSONL(EventsPath(csvPath), func(line []byte) {
		var e StreamEvent
		if json.Unmarshal(line, &e) != nil {
			return
		}
		switch e.Event {
		case "end":
			ended, _ = time.Parse(time.RFC3339, e.Ts)
		case "ready":
			ended = time.Time{}
		}
	})
	return ended
}

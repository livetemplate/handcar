package review

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// progress.go is the agent's short notes while it works on a comment
// (`handcar status --for <id>`). A note is not a reply: it lives in a file of
// its own, never enters a thread, and so changes no count and no turn.

// ProgressFileName is the agent-written, append-only log of notes. Cleared at
// each launch, like llm-status.json: "on this now" is about this session.
const ProgressFileName = "progress.jsonl"

// ProgressNote is one line of it.
type ProgressNote struct {
	TargetID string `json:"target_id"`
	Body     string `json:"body"`
	At       int64  `json:"at"` // nanoseconds, as a thread entry's
	// Closed: the agent marked the comment done after the note. Set on load.
	Closed bool `json:"closed,omitempty"`
}

// When renders At as the thread's timestamps are.
func (n ProgressNote) When() string { return ThreadEntry{At: n.At}.When() }

// ProgressPath is the notes file of the store whose CSV is csvPath.
func ProgressPath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), ProgressFileName)
}

// AppendProgress records a note on comment id in the store dir.
func AppendProgress(dir, id, body string) error {
	return AppendJSONL(filepath.Join(dir, ProgressFileName), ProgressNote{TargetID: id, Body: body, At: time.Now().UnixNano()})
}

// loadProgress reads the notes, oldest first; a torn line is skipped.
func loadProgress(csvPath string) []ProgressNote {
	done := map[string]int64{} // when each comment was last marked done, in seconds
	readJSONL(ProcessedPath(csvPath), func(line []byte) {
		var m ProcessedMark
		if json.Unmarshal(line, &m) == nil {
			if at, err := time.Parse(time.RFC3339, m.At); err == nil {
				done[m.ID] = max(done[m.ID], at.Unix())
			}
		}
	})
	var out []ProgressNote
	readJSONL(ProgressPath(csvPath), func(line []byte) {
		var n ProgressNote
		if json.Unmarshal(line, &n) == nil && n.TargetID != "" && n.Body != "" {
			n.Closed = time.Unix(0, n.At).Unix() <= done[n.TargetID]
			out = append(out, n)
		}
	})
	return out
}

// ProgressView is a comment's notes as its card shows them.
type ProgressView struct {
	// Now is the newest note, while the agent is on the comment.
	Now *ProgressNote
	// Past is the notes of work that is finished, folded away.
	Past []ProgressNote
}

// ProgressViews is the notes of each comment, by its id. The newest note
// shows until the agent replies, marks the comment done, or you resolve it;
// then the notes fold. A reply of yours opens the work again, and with it the
// next note.
func (s HandcarState) ProgressViews() map[string]ProgressView {
	if len(s.Progress) == 0 {
		return nil
	}
	notes := map[string][]ProgressNote{}
	for _, n := range s.Progress {
		notes[n.TargetID] = append(notes[n.TargetID], n)
	}
	threads := s.Threads()
	out := make(map[string]ProgressView, len(notes))
	for _, c := range s.Comments {
		ns := notes[c.ID]
		if len(ns) == 0 {
			continue
		}
		th := threads[c.ID]
		var replied, spoke int64 // the agent's last reply, and the last entry of anyone
		for _, e := range th {
			spoke = max(spoke, e.At)
			if e.Author == AuthorAgent {
				replied = max(replied, e.At)
			}
		}
		last := ns[len(ns)-1]
		finished := last.Closed || last.At <= replied
		if c.Resolved || c.Processed { // unless your reply sent it back, and the note came after
			finished = finished || reopeningReplies(c.Resolved, th) == 0 || last.At <= spoke
		}
		if finished {
			out[c.ID] = ProgressView{Past: ns}
		} else {
			out[c.ID] = ProgressView{Now: &last}
		}
	}
	return out
}

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/livetemplate/handcar/internal/review"
)

// runStatus implements `handcar status <working|done> [message] [--out <dir>]`:
// the coding agent echoes what it's doing so the live review UI shows a status
// pill across every open tab — `working` while applying a batch, `done` when
// finished. It writes <STORE>/llm-status.json ATOMICALLY (temp file +
// rename) so the server's watcher never reads a half-written file. This is the
// CLI owning the write the agent used to hand-roll as a shell helper.
func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	out := fs.String("out", "", "this review's store: the STORE path printed at launch (the reviewed file, or a directory whose .handcar/ holds the review, also work); defaults to the current directory")
	target := fs.String("for", "", "a comment's id: the text is a short note on that comment, about the work that still goes on")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(),
			"Usage: handcar status <working|done> [message] [--out <dir>]\n"+
				"       handcar status --for <comment-id> <note> [--out <dir>]\n\n"+
				"  Echo the agent's status to the live review UI (a pill shown across every\n"+
				"  open tab): `working` while applying a batch, `done` when finished. The\n"+
				"  optional message is short human detail (keep it plain). Written atomically\n"+
				"  to <STORE>/llm-status.json; --out must match the STORE line.\n\n"+
				"  With --for, the text is a progress note on one comment: its card shows\n"+
				"  the newest note until you reply on the comment or mark it done. A note\n"+
				"  settles nothing and is not a reply.\n")
	}
	if err := parseInterspersedText(fs, args); err != nil {
		return err
	}
	rest := fs.Args()
	if *target != "" {
		return noteProgress(*out, *target, strings.Join(rest, " "))
	}
	if len(rest) == 0 {
		fs.Usage()
		return fmt.Errorf("missing state (working|done)")
	}
	state := rest[0]
	if state != review.LLMStateWorking && state != review.LLMStateDone {
		return fmt.Errorf("state must be %q or %q, got %q", review.LLMStateWorking, review.LLMStateDone, state)
	}
	message := strings.Join(rest[1:], " ")

	dir, err := storeDir(*out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	b, err := json.Marshal(review.LLMStatus{
		State:     state,
		Message:   message,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	b = append(b, '\n')

	// Atomic write: temp file in the same dir + rename, so the server's 750ms
	// poll never sees a torn file (matches the atomicity the shell helper hand-
	// rolled, now owned by the CLI).
	path := filepath.Join(dir, review.LLMStatusFileName)
	tmp, err := os.CreateTemp(dir, ".llm-status-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("write status: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename status: %w", err)
	}
	fmt.Printf("status: %s\n", state)
	return nil
}

// noteProgress is `handcar status --for <id> <note>`: a note on a comment
// that the agent still works on.
func noteProgress(out, id, note string) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return errors.New("--for takes a note: say what you are at, in a sentence")
	}
	dir, err := storeDir(out)
	if err != nil {
		return err
	}
	isComment, err := validateReplyTarget(filepath.Join(dir, review.CommentsFileName), id)
	if err != nil {
		return err
	}
	if !isComment {
		return fmt.Errorf("--for takes a comment's id, and %q is another kind of item", id)
	}
	if err := review.AppendProgress(dir, id, note); err != nil {
		return err
	}
	fmt.Println("noted on " + id)
	return nil
}

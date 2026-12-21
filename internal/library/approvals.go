package library

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// ApprovalsFile holds the files your own reviews approved, in Dir() (#342). A
// plan's approval is read only from here: a review store beside the plan can
// be copied in from anywhere, and so proves nothing.
const ApprovalsFile = "approvals.jsonl"

// Approval is one file a review approved: its real absolute path and the
// SHA-256 of its content, in hex.
type Approval struct {
	Path string `json:"path"`
	Hash string `json:"hash"`
	At   string `json:"at"`
}

// RealPath is p with its symlinks resolved, or p when they cannot be: the
// form Approval.Path holds, on the side that writes it and the side that reads.
func RealPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// RecordApprovals appends one line per approval to dir's approvals file. The
// file is the user's alone (0600). Each line goes out in one write to a file
// opened for append, so two reviews that end at once both keep their lines.
func RecordApprovals(dir string, approvals []Approval) error {
	if len(approvals) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, a := range approvals {
		line, err := json.Marshal(a)
		if err != nil {
			return err
		}
		buf.Write(append(line, '\n'))
	}
	f, err := os.OpenFile(filepath.Join(dir, ApprovalsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ApprovedAt reports when a review last approved the file at the real
// absolute path with content hash. A file that someone else can write to
// is not the user's own record, and claims nothing.
func ApprovedAt(dir, path, hash string) (time.Time, bool) {
	if dir == "" {
		return time.Time{}, false
	}
	file := filepath.Join(dir, ApprovalsFile)
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return time.Time{}, false
	}
	var last time.Time
	want := []byte(hash)
	eachLine(file, func(b []byte) {
		var a Approval
		if !bytes.Contains(b, want) || json.Unmarshal(b, &a) != nil || a.Path != path || a.Hash != hash {
			return
		}
		if at, err := time.Parse(time.RFC3339Nano, a.At); err == nil && at.After(last) {
			last = at
		}
	})
	return last, !last.IsZero()
}

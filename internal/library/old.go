package library

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/livetemplate/handcar/internal/names"
)

// CopiedFile records, in the library, what was copied from the folder the tool
// used under its old name. Its presence means the copy is done.
const CopiedFile = "copied.json"

// Copied is what CopyOld did.
type Copied struct {
	From string   `json:"from"`
	At   string   `json:"at"`
	IDs  []string `json:"ids,omitempty"` // the learnings copied
	// Compared is set once an agent has looked for copied rules that disagree
	// with newer ones. Clashes are the pairs it found.
	Compared bool    `json:"compared,omitempty"`
	Clashes  []Clash `json:"clashes,omitempty"`
}

// Approved is how many of the copied learnings the reviewer had approved.
func (c Copied) Approved(dir string) (n int) {
	for _, l := range Accepted(LoadLearnings(dir)) {
		if slices.Contains(c.IDs, l.ID) {
			n++
		}
	}
	return n
}

// OldDir is the library folder from before the rename, when it exists beside
// the one in use: names.UserDir reads only one of them. "" when there is
// nothing to copy from, or the folder was set by hand.
func OldDir() string {
	if names.Env("LIBRARY_DIR") != "" {
		return ""
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	old := filepath.Join(base, names.OldUserDirName)
	if names.UserDir(base) == old {
		return ""
	}
	if fi, err := os.Stat(old); err != nil || !fi.IsDir() {
		return ""
	}
	return old
}

// LoadCopied is the record of the copy into dir; ok is false before it is made.
func LoadCopied(dir string) (c Copied, ok bool) {
	b, err := os.ReadFile(filepath.Join(dir, CopiedFile))
	if err != nil || json.Unmarshal(b, &c) != nil {
		return Copied{}, false
	}
	return c, true
}

// SaveCopied records the copy into dir.
func SaveCopied(dir string, c Copied) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(dir, CopiedFile), append(b, '\n'), 0o644)
}

// CopyOld copies the learnings in old into dir, each with the state the
// reviewer gave it: one they rejected stays rejected. Where both hold a
// learning, the newer record wins. One whose words an accepted learning in dir
// already has is left out. Unlike Import nothing becomes a proposal, because
// both folders are this reviewer's own. old is only read, without its lock:
// taking the lock would write a file there. It returns every learning of old
// that dir now holds as old has it, so a copy that stopped half way and is made
// again reports them all.
func CopyOld(dir, old string) ([]string, error) {
	if _, err := os.Stat(old); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	theirs, _ := foldFile(old)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	unlock, err := lockLibrary(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	have, _ := foldFile(dir)
	said := map[string]bool{}
	for _, l := range have {
		if l.Status == StatusAccepted {
			said[sameWords(l.Text)] = true
		}
	}
	var ids []string
	for _, l := range sortedLearnings(theirs, true) {
		cur, ok := have[l.ID]
		if ok && cur.UpdatedAt == l.UpdatedAt && cur.Machine == l.Machine {
			ids = append(ids, l.ID)
			continue
		}
		if ok && !newer(l.UpdatedAt, l.Machine, cur.UpdatedAt, cur.Machine) {
			continue
		}
		if !ok && l.Status == StatusAccepted && said[sameWords(l.Text)] {
			continue
		}
		if err := Append(filepath.Join(dir, LearningsFile), l); err != nil {
			return ids, err
		}
		ids = append(ids, l.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

// sameWords is text as compared for "the same rule": case, spacing and the
// final stop do not matter.
func sameWords(text string) string {
	return strings.TrimRight(strings.ToLower(strings.Join(strings.Fields(text), " ")), ".")
}

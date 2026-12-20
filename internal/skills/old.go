package skills

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/livetemplate/handcar/internal/flock"
	"github.com/livetemplate/handcar/internal/library"
)

// CopyOld brings everything the reviewer taught the tool under its old name
// into env's library, once: the learnings (library.CopyOld), the skills they
// created, the skills they imported and the check files they wrote. It also
// takes over the installed skills the old folder's sync wrote. Without that,
// Sync reads them as someone else's and never updates them. old is only read.
// It reports what was copied; done is false when an earlier call did it.
func CopyOld(env Env, old string) (c library.Copied, done bool, err error) {
	if old == "" || env.LibDir == "" {
		return library.Copied{}, false, nil
	}
	if c, ok := library.LoadCopied(env.LibDir); ok {
		return c, false, nil
	}
	// Two launches at once: the second waits, and finds it done. The library's
	// own lock is taken inside, so this is another one.
	if err := os.MkdirAll(env.LibDir, 0o755); err != nil {
		return library.Copied{}, false, err
	}
	unlock, err := flock.Lock(filepath.Join(env.LibDir, library.CopiedFile+".lock"))
	if err != nil {
		return library.Copied{}, false, err
	}
	defer unlock()
	if c, ok := library.LoadCopied(env.LibDir); ok {
		return c, false, nil
	}
	ids, err := library.CopyOld(env.LibDir, old)
	if err != nil {
		return library.Copied{}, false, err
	}
	theirs := readJSON[defs](old, defsFile)
	if err := editJSON(env.LibDir, defsFile, func(d *defs) (bool, error) {
		changed := false
		for _, s := range theirs.Skills {
			if !slices.ContainsFunc(d.Skills, func(have Def) bool { return have.Scope == s.Scope || have.ID == s.ID }) {
				d.Skills, changed = append(d.Skills, s), true
			}
		}
		for _, scope := range theirs.Dismissed {
			if !slices.Contains(d.Dismissed, scope) {
				d.Dismissed, changed = append(d.Dismissed, scope), true
			}
		}
		return changed, nil
	}); err != nil {
		return library.Copied{}, false, err
	}
	if err := copyNew(filepath.Join(old, "skills", importsFile), filepath.Join(env.LibDir, "skills", importsFile)); err != nil {
		return library.Copied{}, false, err
	}
	rules, _ := filepath.Glob(filepath.Join(old, "checks", "*"))
	for _, p := range rules {
		if err := copyNew(p, filepath.Join(env.LibDir, "checks", filepath.Base(p))); err != nil {
			return library.Copied{}, false, err
		}
	}
	if err := takeOver(env, old); err != nil {
		return library.Copied{}, false, err
	}
	c = library.Copied{From: old, At: library.Now(), IDs: ids}
	return c, true, library.SaveCopied(env.LibDir, c)
}

// takeOver records the skills that old's sync installed in the agents' folders
// as this library's. Their hashes come along, so a skill edited by hand since
// is still seen as edited and left alone.
func takeOver(env Env, old string) error {
	theirs := readJSON[map[string]string](old, OwnedFile)
	return Own(env.LibDir, func(o *Owner) error {
		for p, h := range theirs {
			if _, ok := o.hashes[p]; ok || !env.generated(p) || within(env.LibDir, p) {
				continue
			}
			o.hashes[p], o.dirty = h, true
		}
		return nil
	})
}

// copyNew copies a regular file to a path that does not exist yet. A missing
// source and a target already there are both nothing to do.
func copyNew(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return nil
	}
	if fi, err := os.Lstat(from); err != nil || !fi.Mode().IsRegular() {
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return library.WriteFileAtomic(to, b, 0o644)
}

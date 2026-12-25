package review

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/livetemplate/handcar/gitdiff"
)

// AddedFileName holds the files the agent added to an open review with
// `handcar add`: a diagram of the system beside its design document, say. It is
// AGENT-owned and append-only, the last line for a file wins, and it outlives
// the session (session.json does not): the comments on an added file are still
// in the store at the next launch.
const AddedFileName = "added.jsonl"

// AddedFile is one of them.
type AddedFile struct {
	File  string `json:"file"`  // slash-separated, relative to the review root
	Title string `json:"title"` // what the button on the page says
	At    string `json:"at,omitempty"`
}

// AddedPath is the added files' record in the store whose CSV is at csvPath.
func AddedPath(csvPath string) string {
	return filepath.Join(filepath.Dir(csvPath), AddedFileName)
}

// LoadAdded returns the added files in the order they first came.
func LoadAdded(csvPath string) []AddedFile {
	var out []AddedFile
	readJSONL(AddedPath(csvPath), func(line []byte) {
		var a AddedFile
		if json.Unmarshal(line, &a) != nil || a.File == "" || a.Title == "" {
			return
		}
		if i := slices.IndexFunc(out, func(b AddedFile) bool { return b.File == a.File }); i >= 0 {
			out[i] = a
			return
		}
		out = append(out, a)
	})
	return out
}

func hasAdded(added []AddedFile, file string) bool {
	return slices.ContainsFunc(added, func(a AddedFile) bool { return a.File == file })
}

// inSessionScope is HandcarState.inScope for the agent's commands, which have
// only the store: it reports whether a file is part of the session's review.
func inSessionScope(csvPath string) func(file string) bool {
	st := HandcarState{SingleFile: SessionScope(csvPath), Added: LoadAdded(csvPath)}
	return st.inScope
}

// ImportScope is the one file a remote comment on file may name, "" for any:
// SessionScope, unless file was added to the review.
func ImportScope(csvPath, file string) string {
	if hasAdded(LoadAdded(csvPath), file) {
		return ""
	}
	return SessionScope(csvPath)
}

// addedOnDisk is the added files a reviewer can open now. One that is gone, or
// leads out of the review root, is not offered.
func (c *HandcarController) addedOnDisk() []AddedFile {
	return slices.DeleteFunc(LoadAdded(c.CSVPath), func(a AddedFile) bool {
		full, err := gitdiff.ResolveWithin(c.RepoPath, a.File)
		if err != nil {
			return true
		}
		info, err := os.Stat(full)
		return err != nil || !info.Mode().IsRegular()
	})
}

// withAdded appends the added files that a listing of the review does not hold:
// every one in a one-file review, and in a repo the ones git ignores. They are
// marked Extra. So is one that stands only in the copy a review shows (CopyOf):
// it is in no repo.
func (c *HandcarController) withAdded(files []gitdiff.FileEntry, added []AddedFile) []gitdiff.FileEntry {
	files = slices.Clone(files)
	for _, a := range added {
		i := slices.IndexFunc(files, func(f gitdiff.FileEntry) bool { return f.Path == a.File })
		if i < 0 {
			more, _ := gitdiff.ListFilesNoGit(c.RepoPath, a.File)
			for _, f := range more {
				f.Extra = true
				files = append(files, f)
			}
			continue
		}
		if c.CopyOf != "" {
			if _, err := os.Stat(filepath.Join(c.CopyOf, filepath.FromSlash(a.File))); errors.Is(err, os.ErrNotExist) {
				files[i].Extra = true
			}
		}
	}
	return files
}

// applyAdded brings the added files into a tab, with no reload.
func (c *HandcarController) applyAdded(state *HandcarState) {
	state.AddedSeen = statusFingerprint(AddedPath(c.CSVPath))
	if c.ExternalMode {
		return
	}
	state.Added = c.addedOnDisk()
	state.Files = annotateCommentCounts(c.withAdded(state.Files, state.Added), state.Comments)
}

// takeAdded gives the files that were just added their first version, and
// returns perFile (what the watcher last saw of each file) with them in it.
// Joining the review is not an edit: it asks for no refresh and tells the agent
// nothing. An edit of another file that has no version yet keeps its own.
func (c *HandcarController) takeAdded(scope []FileRef, perFile map[string]string) map[string]string {
	added, known := LoadAdded(c.CSVPath), c.latestVersionSHAs()
	var before []FileRef
	joined := map[string]string{}
	for _, f := range scope {
		if _, ok := known[f.Path]; !ok && hasAdded(added, f.Path) {
			joined[f.AbsPath] = statusFingerprint(f.AbsPath)
			continue
		}
		before = append(before, f)
	}
	if len(joined) == 0 {
		return perFile
	}
	// An added file that was deleted, to take its button away, is no edit to wait for.
	if c.Versions != nil && c.Versions.OnlyLeft(before, func(path string) bool { return hasAdded(added, path) }) {
		c.checkpointVersions(VersionTriggerBaseline, "", false)
	}
	out := make(map[string]string, len(perFile)+len(joined))
	for path, fp := range perFile {
		out[path] = fp
	}
	for path, fp := range joined {
		out[path] = fp
	}
	return out
}

// AddedPage is one added file as the toolbar offers it.
type AddedPage struct {
	File, Title string
	Open        bool // it is the file on screen
}

// AddedPages is the toolbar's list of added files.
func (s HandcarState) AddedPages() []AddedPage {
	out := make([]AddedPage, 0, len(s.Added))
	for _, a := range s.Added {
		out = append(out, AddedPage{File: a.File, Title: a.Title, Open: s.addedOpen(a.File)})
	}
	return out
}

func (s HandcarState) addedOpen(file string) bool {
	return file == s.SelectedFile && s.FileShowing() && !s.ShowAllComments && !s.ShowUnderstand && !s.ShowLibrary
}

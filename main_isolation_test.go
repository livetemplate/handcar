package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain points every per-user folder at a temp dir unless a test sets its
// own: subcommands such as reply, suggest and quiz read your checks, library and
// prefs, and a test must never read (or write) the real ones.
func TestMain(m *testing.M) {
	// A suite that an agent runs is not that agent's session: a review it starts
	// would take only that session's waits.
	os.Unsetenv("CLAUDE_CODE_SESSION_ID")
	dir, err := os.MkdirTemp("", "prereview-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for env, rel := range map[string]string{
		// The checks, prompts, quizzes and shortcuts folders default under the library.
		"HANDCAR_LIBRARY_DIR":   "library",
		"HANDCAR_UI_PREFS_PATH": "ui-prefs.json",
		"HANDCAR_HOME":          "agent-home", // learned skills are installed here
		"HANDCAR_SCAN_HOME":     "no-home",    // past reviews are looked for here
		"HANDCAR_EXEC_CLAUDE":   "no-claude",  // no test starts the real one
	} {
		if os.Getenv(env) == "" {
			os.Setenv(env, filepath.Join(dir, rel))
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

package execruntest

import (
	"os"
	"path/filepath"
	"testing"
)

// ClearReader is a shell case that stands in for the Claude Code handcar starts
// to read a draft: it finds every text clear. Other uses fall through.
const ClearReader = `case "$*" in
*"--no-session-persistence"*)
	printf '{"result":"%s\\nCLEAR","is_error":false,"subtype":"success"}\n' "$(grep -m1 '^TEXT ')"
	exit 0 ;;
esac
`

// FakeReader writes a claude that only reads drafts, finds every one clear, and
// fails at any other task. It returns its path, for HANDCAR_EXEC_CLAUDE.
func FakeReader(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+ClearReader+"exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

package execruntest

import (
	"os"
	"path/filepath"
	"testing"
)

// ClearReader is a shell case that stands in for the Claude Code handcar starts
// to read a draft: it finds every text clear. Asked whether a document says the
// lines of an outline, it says "no" for a line with the word MISSING, until the
// document has the words "NOT MISSING", and "yes" for the others. Of the claims of a
// document it lists the lines with the words UNSOURCED, LONELY, DISAGREES and MEASURED.
// Other uses fall through.
const ClearReader = `case "$*" in
*"--no-session-persistence"*)
	task=$(cat)
	check=$(printf '%s\n' "$task" | sed -n 's/^{"check": "\([0-9a-f]*\)".*/\1/p' | head -n1)
	case "$task" in *'"skipped": ['*)
		row() { sed -n "/^The document:\$/,/^The places with a number:\$/p" | sed -n "s/^\\(.*$1.*\\)\$/{\\\\\"quote\\\\\":\\\\\"\\1\\\\\",$2}/p"; }
		rows=$({ printf '%s\n' "$task" | row UNSOURCED '\\"problems\\":[\\"no source\\"],\\"why\\":\\"Nobody says where it is from.\\"'
			printf '%s\n' "$task" | row LONELY '\\"problems\\":[\\"no comparison\\"],\\"why\\":\\"Out of how many?\\"'
			printf '%s\n' "$task" | row DISAGREES '\\"problems\\":[\\"disagrees\\"],\\"other\\":\\"There are 60 in all.\\",\\"why\\":\\"Another place says 60.\\"'
			printf '%s\n' "$task" | row MEASURED '\\"source\\":\\"the test\\",\\"problems\\":[]'; } | paste -sd, -)
		printf '%s\n' "{\"result\":\"{\\\"check\\\":\\\"$check\\\",\\\"rows\\\":[$rows]}\",\"is_error\":false,\"subtype\":\"success\"}"
		exit 0 ;;
	esac
	if [ -n "$check" ]; then
		no=MISSING
		case "$task" in *"NOT MISSING"*) no=NOTHING-IS ;; esac
		lines=$(printf '%s\n' "$task" | sed -n '/^The lines:$/,/^Answer with this JSON/p' | sed -n \
			-e "/$no/"'s/^\([0-9]*\)\. Section .*/{\\"n\\":\1,\\"holds\\":\\"no\\",\\"says\\":\\"Something else.\\",\\"why\\":\\"The point is not there.\\",\\"quote\\":\\"\\"}/p' \
			-e "/$no/!"'s/^\([0-9]*\)\. Section .*/{\\"n\\":\1,\\"holds\\":\\"yes\\",\\"says\\":\\"It.\\"}/p' | paste -sd, -)
		printf '%s\n' "{\"result\":\"{\\\"check\\\":\\\"$check\\\",\\\"lines\\\":[$lines]}\",\"is_error\":false,\"subtype\":\"success\"}"
		exit 0
	fi
	printf '{"result":"%s\\nCLEAR","is_error":false,"subtype":"success"}\n' "$(printf '%s\n' "$task" | grep -m1 '^TEXT ')"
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

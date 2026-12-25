//go:build browser

// End-to-end for `handcar combine` (#416): an agent shares two comments out to
// two subagents and puts their edits together. While it checks the result the
// reviewer's page shows no change, and no comment reads done. The write brings
// both edits and both badges, live.
//
// Run with: go test -tags=browser -run TestE2E_Combine ./e2e/...

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

func TestE2E_Combine(t *testing.T) {
	p := bootChromeAgainstPrereview(t, 1200, 800, "--agent")
	p.waitReady()
	diag := captureDiag(t, p)
	p.clickFile("edited.go")
	addLineComment(t, p, 3, 3, "rename this")
	addLineComment(t, p, 0, 4, "say who is greeted")
	rows := p.readCSV()
	if len(rows) != 3 { // header + 2
		t.Fatalf("want 2 comments, got %v%s", rows, diag())
	}

	part := func(name, comment string, line int, proposed string) string {
		data, err := json.Marshal(map[string]any{"part": name, "comments": []string{comment}, "edits": []map[string]any{
			{"file": "edited.go", "from_line": line, "original": lineOf(t, p, "edited.go", line), "proposed": proposed}}})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), name+".json")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := part("name", rows[1][0], 3, "func Greet() string {")
	b := part("text", rows[2][0], 4, "\treturn \"hello reader\"")
	combine := func(args ...string) string {
		t.Helper()
		out, errOut, code := runCLI(t, 10*time.Second, p.binary, append([]string{"combine", "--out", p.store}, args...)...)
		if code != 0 {
			t.Fatalf("combine %v: exit %d\n%s%s%s", args, code, out, errOut, diag())
		}
		return out
	}

	before, _ := os.ReadFile(filepath.Join(p.repo, "edited.go"))
	m := regexp.MustCompile(`(?m)^CHECK\s+(\S+)$`).FindStringSubmatch(combine(a, b))
	if m == nil {
		t.Fatalf("combine printed no CHECK line%s", diag())
	}
	time.Sleep(1500 * time.Millisecond) // longer than the watcher's poll
	if now, _ := os.ReadFile(filepath.Join(p.repo, "edited.go")); string(now) != string(before) {
		t.Errorf("the check changed the file:\n%s", now)
	}
	if n := evalInt(t, p, `document.querySelectorAll('.inline-comment .processed-badge').length`); n != 0 {
		t.Errorf("%d comments read done before the check is over%s", n, diag())
	}
	if html := evalStr(t, p, `document.documentElement.outerHTML`); strings.Contains(html, "Greet()") || strings.Contains(html, "combined/") {
		t.Errorf("the page shows the unchecked result%s", diag())
	}

	combine("--write", m[1], a, b)
	if err := chromedp.Run(p.ctx, chromedp.Poll(`document.querySelectorAll('.processed-badge').length === 2`, nil, chromedp.WithPollingTimeout(10*time.Second))); err != nil {
		t.Fatalf("both comments should read done, live: %v%s", err, diag())
	}
	if err := chromedp.Run(p.ctx,
		chromedp.Navigate(p.url),
		chromedp.Poll(`document.body.innerText.includes('Greet()') && document.body.innerText.includes('hello reader')`, nil, chromedp.WithPollingTimeout(10*time.Second)),
	); err != nil {
		t.Fatalf("the page should show both edits: %v%s", err, diag())
	}
}

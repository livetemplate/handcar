//go:build browser

// End-to-end for a small change (#399): handcar sizes the task, opens no review
// page, and asks about the push and the merge in the chat and on the run's
// page. A change that grows past the limits opens the review pages.
// Run with: go test -tags=browser -run 'TestE2E_ExecSmall' ./e2e/...

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
)

const smallSize = `{"repository": "app", "fixes": 1, "code_files": 1, "code_lines": 20,
 "touches": [], "design_open": false, "unsure": false,
 "why": "the login gives up after one failed try",
 "done": ["` + "`make test`" + ` exits 0.", "The login retries once."], "must": ["The login works."]}`

// smallRun is a run that handcar sized as small, at its build. It fails the
// test when a review page opened, or a browser, by the time a stop is asked in
// the chat.
type smallRun struct {
	*execRun
	calls  string // what the run asked the git host
	opened string // the links handcar opened in this machine's browser
	r      execrun.Run
	said   strings.Builder // everything the exec calls printed
}

func startSmallRun(t *testing.T) *smallRun {
	t.Helper()
	e := newExecRun(t)
	// No person approves the goal of a small change, so its command is one the
	// repository's own files hold.
	mustWrite(t, e.repo, "Makefile", "test:\n\ttest -f done.txt\n")
	mustWrite(t, e.repo, "CLAUDE.md", "Run `make test` before a commit.\n")
	tools, bare, calls := fakeHost(t, e)
	runCmd(t, e.repo, "git", "add", "-A")
	runCmd(t, e.repo, "git", "commit", "-qm", "checks")
	e.sendsByPR(bare)
	w := &smallRun{execRun: e, calls: calls, opened: filepath.Join(tools, "opened")}
	// As on a desktop: handcar can open a browser here, and this one records it.
	e.env = slices.DeleteFunc(e.env, func(v string) bool {
		return strings.HasPrefix(v, "HANDCAR_EXEC_NO_OPEN=") || strings.HasPrefix(v, "SSH_CONNECTION=") || strings.HasPrefix(v, "SSH_TTY=")
	})
	e.env = append(e.env, "DISPLAY=:99")
	for _, name := range []string{"xdg-open", "open"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\necho \"$1\" >> '"+w.opened+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	out := w.step("--agent", "--host", "127.0.0.1", "--repo", e.repo, "retry the login once")
	e.id = e.field(out, "RUN")
	if !strings.Contains(out, "DO     size") {
		t.Fatalf("handcar did not size the task:\n%s", out)
	}
	mustWrite(t, w.dir(), "size.json", smallSize)
	out = w.step("next", e.id)
	for _, want := range []string{"SIZE   small: 1 fix, about 20 lines in 1 code file. No goal or plan page.", "handcar runs: make test", "say \"make it large\"", "DO     build"} {
		if !strings.Contains(out, want) {
			t.Fatalf("after the size, no %q in:\n%s", want, out)
		}
	}
	w.r = e.listed()
	return w
}

func (w *smallRun) dir() string { return filepath.Join(w.runs, w.id) }

func (w *smallRun) step(args ...string) string {
	w.t.Helper()
	out := w.exec(args...)
	w.said.WriteString(out)
	return out
}

// send is the agent's commit, and the push that follows it.
func (w *smallRun) send() {
	w.t.Helper()
	runCmd(w.t, w.r.Worktree, "git", "add", "-A")
	runCmd(w.t, w.r.Worktree, "git", "commit", "-q", "-m", "Retry the login once")
	mustWrite(w.t, w.dir(), "pr.md", "Retry the login once\n\nA failed login now retries.\n")
	if out := w.step("next", w.id); !strings.Contains(out, "DO     watch") {
		w.t.Fatalf("not pushed:\n%s", out)
	}
}

// asked opens the run's page on a phone, where question waits, and starts the
// exec call that waits for the answer, as the agent does in the background.
func (w *smallRun) asked(out string) (*asking, *runningPrereview, func() string) {
	w.t.Helper()
	if !strings.Contains(out, "DO     ask") || !strings.Contains(out, "exec answer "+w.id+" --question exec-chat-") {
		w.t.Fatalf("no question for the chat:\n%s", out)
	}
	w.noReview()
	wait, _ := w.execUntil(regexp.MustCompile(`(ASK    this waits for the answer)`), "next", w.id)
	p, diag := openOnDevice(w.t, w.execRun, w.field(out, "PAGE"))
	waitJSDiag(w.t, p, `!!document.querySelector('form.ask')`, "the question on the run's page", diag)
	return wait, p, diag
}

// noReview fails the test when the run opened a review, or a browser.
func (w *smallRun) noReview() {
	w.t.Helper()
	if strings.Contains(w.said.String(), "READY ") {
		w.t.Errorf("a review page opened:\n%s", w.said.String())
	}
	if logs, _ := filepath.Glob(filepath.Join(w.dir(), "*-review.log")); len(logs) != 0 {
		w.t.Errorf("a review server ran: %v", logs)
	}
	if links, err := os.ReadFile(w.opened); err == nil {
		w.t.Errorf("a browser opened: %s", links)
	}
}

// pick sends the option named label from the run's page.
func pick(t *testing.T, p *runningPrereview, label string, diag func() string) {
	t.Helper()
	if err := chromedp.Run(p.ctx,
		chromedp.Click(`//form[contains(@class,"ask")]//label[.//input[@value="`+label+`"]]`, chromedp.BySearch),
		chromedp.WaitVisible(`form.ask button[type="submit"]:not([name])`, chromedp.ByQuery),
		chromedp.Click(`form.ask button[type="submit"]:not([name])`, chromedp.ByQuery)); err != nil {
		t.Fatalf("pick %s: %v%s", label, err, diag())
	}
}

// TestE2E_ExecSmallRun: a small change goes from the task to its pull request
// with no stop, and asks once, before the merge. No review page opens, and
// handcar opens no browser. The question is answered on the run's page.
func TestE2E_ExecSmallRun(t *testing.T) {
	w := startSmallRun(t)
	mustWrite(t, w.r.Worktree, "done.txt", "ok\n")
	mustWrite(t, w.r.Worktree, "login.go", "package login\n\nvar retries = 1\n")
	if out := w.step("next", w.id); !strings.Contains(out, "DO     commit") {
		t.Fatalf("a small change with no risk stopped before its push:\n%s", out)
	}
	w.send()
	wait, p, diag := w.asked(w.step("next", w.id))

	head, err := exec.Command("git", "-C", w.r.Worktree, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.TrimSpace(string(head))
	// The question says what is merged, a line for each part.
	prompt := strings.Split(evalStr(t, p, `document.querySelector('.question-prompt').innerText.trim()`), "\n")
	want := []string{"Retry the login once", "Merge pull request 431 at commit " + commit + "? 2 code files, 3 lines. Run " + w.id + ".", "Passed: `make test`."}
	if !slices.Equal(prompt, want) {
		t.Errorf("the question reads %q, want %q%s", prompt, want, diag())
	}
	if got := evalStr(t, p, `[...document.querySelectorAll('form.ask label.question-option .question-option-label')].map(l => l.textContent).join(' | ')`); got != "Merge it | Not yet | Change something | Show me the change" {
		t.Errorf("the options are %q%s", got, diag())
	}
	body := evalStr(t, p, `document.body.innerText`)
	for _, s := range []string{"Small change, sized by handcar: the login gives up after one failed try.", "Waiting on you · Merge", "You can answer here or in the chat."} {
		if !strings.Contains(body, s) {
			t.Errorf("the page does not show %q%s", s, diag())
		}
	}
	if first := evalStr(t, p, `document.querySelector('main.rp > ol > li b').textContent`); first != "Small change" {
		t.Errorf("the first step is %q%s", first, diag())
	}
	if links := evalStr(t, p, `[...document.querySelectorAll('main.rp nav a')].map(a => a.textContent).join(' ')`); links != "Goal Decisions" {
		t.Errorf("the page links to %q, want no plan%s", links, diag())
	}
	if wide := evalInt(t, p, `Math.max(document.documentElement.scrollWidth, ...[...document.querySelectorAll('main.rp *')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("the page reaches %dpx on a 390px screen%s", wide, diag())
	}
	if short := evalInt(t, p, `Math.round(document.documentElement.scrollHeight - document.querySelector('.theme-root').getBoundingClientRect().height)`); short > 1 {
		t.Errorf("the themed background ends %dpx above the page's end%s", short, diag())
	}
	captureShot(t, p.ctx, "exec-small-merge", `document.querySelector('.question-card').scrollIntoView()`)

	pick(t, p, "Merge it", diag)
	out := wait.wait()
	if c, _ := os.ReadFile(w.calls); !strings.Contains(string(c), "pr merge") || w.listed().Stage != execrun.StageDone {
		t.Fatalf("not merged:\n%s\n%s%s", c, out, diag())
	}
	waitJSDiag(t, p, `!document.querySelector('form.ask')`, "the page after the answer", diag)
	if history, _ := os.ReadFile(filepath.Join(w.dir(), execrun.TimelineFile)); !strings.Contains(string(history), "Merge of commit "+commit[:10]+" approved on the run's page.") {
		t.Errorf("the timeline does not say how the merge was approved:\n%s", history)
	}
	w.said.WriteString(out)
	w.noReview()
}

// TestE2E_ExecSmallRisky: a small change that touches a CI file asks before its
// push. Review the code on the run's page opens the change there, and its
// approval pushes. The merge question is then answered in the chat.
func TestE2E_ExecSmallRisky(t *testing.T) {
	w := startSmallRun(t)
	mustWrite(t, w.r.Worktree, "done.txt", "ok\n")
	mustWrite(t, w.r.Worktree, ".github/workflows/ci.yml", "on: push\n")
	wait, p, diag := w.asked(w.step("next", w.id))
	if q := evalStr(t, p, `document.querySelector('.question-prompt').innerText`); !strings.Contains(q, "Push this change?") || !strings.Contains(q, "Look at this first:") || !strings.Contains(q, ".github/workflows/ci.yml") {
		t.Errorf("the question does not name the risk: %q%s", q, diag())
	}
	if c, _ := os.ReadFile(w.calls); strings.Contains(string(c), "pr create") {
		t.Fatalf("pushed before the answer:\n%s", c)
	}
	if err := chromedp.Run(p.ctx, chromedp.Click(`form.ask button[name="review"]`, chromedp.ByQuery)); err != nil {
		t.Fatalf("Review the code: %v%s", err, diag())
	}
	out := wait.wait()
	if !strings.Contains(out, "DO     code-review") {
		t.Fatalf("no page for the change:\n%s%s", out, diag())
	}
	rp, rdiag := w.review(out, "code-review.log")
	w.open(rp, `#files-drawer button.file-btn`, rdiag)
	fineAll(t, rp, 1, rdiag)
	w.approveOnHeader(rp, "Commit and push", rdiag)
	if out = w.exec("next", w.id); !strings.Contains(out, "DO     commit") {
		t.Fatalf("after the approval:\n%s%s", out, rdiag())
	}
	w.send()

	out = w.exec("next", w.id)
	m := regexp.MustCompile(`--question (exec-chat-\w+)`).FindStringSubmatch(out)
	if m == nil || strings.Contains(out, "Look at this first:") {
		t.Fatalf("no merge question, or one that asks about the same risk again:\n%s", out)
	}
	if out = w.exec("answer", w.id, "--question", m[1], "--pick", "Merge it", "--words", "yes, merge it"); !strings.Contains(out, "ANSWER Merge it.") {
		t.Fatalf("exec answer:\n%s", out)
	}
	if out = w.exec("next", w.id); w.listed().Stage != execrun.StageDone {
		t.Fatalf("not merged on the answer from the chat:\n%s", out)
	}
}

// TestE2E_ExecSmallGrew: the finished change is past the limits, so it is no
// longer small. The code page opens before the push, and the review page before
// the merge. No goal or plan page opens, since the work exists.
func TestE2E_ExecSmallGrew(t *testing.T) {
	w := startSmallRun(t)
	mustWrite(t, w.r.Worktree, "done.txt", "ok\n")
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		mustWrite(t, w.r.Worktree, name+".go", "package "+name+"\n")
	}
	w.noReview()
	const grew = "it has 6 code files, and small is at most 5"
	out := w.step("next", w.id)
	if !strings.Contains(out, "DO     code-review") || !strings.Contains(out, "SIZE   The finished change is large: "+grew) {
		t.Fatalf("a change that grew opened no code review:\n%s", out)
	}
	p, diag := w.review(out, "code-review.log")
	w.open(p, `#files-drawer button.file-btn`, diag)
	w.approveOnHeader(p, "Commit and push", diag)
	body := evalStr(t, p, `document.body.innerText`)
	if !strings.Contains(body, "Large change, sized by handcar: "+grew+".") {
		t.Errorf("the run's page does not say that the change is large%s", diag())
	}
	if out = w.step("next", w.id); !strings.Contains(out, "DO     commit") {
		t.Fatalf("after the approval:\n%s%s", out, diag())
	}
	w.send()
	out = w.step("next", w.id)
	if !strings.Contains(out, "DO     merge") || !strings.Contains(out, "READY ") || strings.Contains(out, "exec-chat-") {
		t.Fatalf("no review page before the merge:\n%s", out)
	}
	for _, stage := range []string{"goal-review", "plan-review"} {
		if strings.Contains(w.said.String(), "DO     "+stage) {
			t.Errorf("a %s page opened for work that exists", stage)
		}
	}
}

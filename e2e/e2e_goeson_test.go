//go:build browser

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/livetemplate/handcar/internal/execrun"
)

const mergeQuiz = `{"id":"merge","questions":[{"id":"why","file":"why.go","kind":"line","probe":"rationale","prompt":"Why is the reason a comment?","options":["It sits beside the code it explains","Comments are free"],"answer":0,"why":"The next reader sees it where they need it.","from_line":1,"to_line":1,"side":"new"}]}`

// TestE2E_ExecStopsThreeTimes: a run reviewed before the merge, the default.
// It has one high decision, a bot's comment and a person's comment. It stops
// three times: at the goal, at the high question, and at the review before
// the merge. Everything else goes on by itself: the draft pull request, and
// both rounds of fixes.
//
// TestE2E_ExecMergeDigest is the last stop of the same run: that review
// shows the change pushed without the reviewer, lists both pushes on a card
// with the pull request text, and carries the decision made without them.
func TestE2E_ExecStopsThreeTimes(t *testing.T) { stopsThreeTimes(t) }
func TestE2E_ExecMergeDigest(t *testing.T)     { stopsThreeTimes(t) }

func stopsThreeTimes(t *testing.T) {
	e := newExecRun(t)
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- The login works.\n"
	tools, bare, calls := fakeHost(t, e)
	e.sendsByPR(bare)
	runDir := func() string { return filepath.Join(e.runs, e.id) }
	stops := 0

	// Stop 1: the goal.
	out := e.start("--review", "before-merge", "--no-plan", "--repo", e.repo, "retry the login once")
	p, diag := e.review(out, "goal-review.log")
	stops++
	e.open(p, checksCard, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	e.exec("next", e.id)
	r := e.listed()

	// Stop 2: the one high decision. The low one is listed, not asked.
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 1\n")
	mustWrite(t, runDir(), "decisions.md", "- [high] The sign-in locks after one retry; not after three (1 hour to redo). login.go:3\n- [low] One file for the login. login.go:1\n")
	out = e.exec("next", e.id)
	p, diag = e.review(out, "code-review.log")
	stops++
	e.open(p, `#files-drawer button.file-btn`, diag)
	p.clickFile("login.go")
	tapIn(t, p, highCard+` .question-option-form:nth-of-type(1) button[name='pickQuestionOption']`, "Fine as is on the high card", diag)
	waitJSDiag(t, p, `!!document.querySelector('`+highCard+`.is-sent')`, "the high card answered", diag)
	// What is approved here is pushed: the button says so.
	e.approveOnHeader(p, "Commit and push", diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     commit") {
		t.Fatalf("no commit task:\n%s%s", out, diag())
	}
	runCmd(t, r.Worktree, "git", "add", "-A")
	runCmd(t, r.Worktree, "git", "commit", "-q", "-m", "Retry the login once")
	mustWrite(t, runDir(), "pr.md", "Retry the login once\n\nA failed login now retries.\n")

	// No last review: the draft pull request opens and the run watches it.
	out = e.exec("next", e.id)
	if !strings.Contains(out, "DO     watch") || strings.Contains(out, "READY ") {
		t.Fatalf("the push stopped for a review:\n%s", out)
	}
	if c, _ := os.ReadFile(calls); !strings.Contains(string(c), "pr create") || !strings.Contains(string(c), "--draft") {
		t.Fatalf("no draft pull request:\n%s", c)
	}

	// A bot's comment: fixed and pushed with no stop.
	mustWrite(t, tools, "comments.json", `[[{"id":7,"body":"Close the login.","updated_at":"2026-12-07T10:00:00Z","user":{"login":"claude[bot]","type":"Bot"}}]]`)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     fix") {
		t.Fatalf("no fix task for the bot:\n%s", out)
	}
	mustWrite(t, r.Worktree, "login.go", "package login\n\nvar retries = 1\n\nfunc Close() {}\n")
	runCmd(t, r.Worktree, "git", "commit", "-qam", "Close the login")
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     watch") || strings.Contains(out, "READY ") {
		t.Fatalf("the bot's fix stopped for a review:\n%s", out)
	}

	// A person's comment: fixed and pushed with no stop too. The agent notes
	// a decision it made on the way.
	mustWrite(t, tools, "comments.json", `[[{"id":7,"body":"Close the login.","updated_at":"2026-12-07T10:00:00Z","user":{"login":"claude[bot]","type":"Bot"}},{"id":8,"body":"Say why it retries.","updated_at":"2026-12-07T11:00:00Z","user":{"login":"sam","type":"User"}}]]`)
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     fix") || !strings.Contains(out, "1 from people") {
		t.Fatalf("no fix task for the person:\n%s", out)
	}
	mustWrite(t, r.Worktree, "why.go", "package login\n\n// Why: the first try can fail.\n")
	mustWrite(t, runDir(), "commit.txt", "Say why the login retries\n")
	decisions, _ := os.ReadFile(filepath.Join(runDir(), "decisions.md"))
	mustWrite(t, runDir(), "decisions.md", string(decisions)+"- [low] The reason is a comment; not a page in the docs. why.go:3\n")
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     watch") || strings.Contains(out, "READY ") {
		t.Fatalf("the person's round stopped for a review:\n%s", out)
	}
	if msg, err := exec.Command("git", "-C", bare, "log", "-1", "--format=%s", "exec/"+e.id).Output(); err != nil || strings.TrimSpace(string(msg)) != "Say why the login retries" {
		t.Fatalf("the remote's last commit = %q (%v)", msg, err)
	}

	// Stop 3: the review before the merge.
	if out = e.exec("next", e.id); !strings.Contains(out, "DO     merge") || !strings.Contains(out, "They review it now, once, before the merge") {
		t.Fatalf("no review before the merge:\n%s", out)
	}
	p, diag = e.review(out, "merge.log")
	stops++
	if stops != 3 {
		t.Fatalf("the run stopped %d times, want 3", stops)
	}
	e.open(p, `#files-drawer button.file-btn`, diag)
	// It shows what the reviewer has not seen: both rounds, not the first work.
	var files []string
	if err := chromedp.Run(p.ctx, chromedp.Evaluate(`[...document.querySelectorAll('#files-drawer button.file-btn')].map(b => b.textContent.trim())`, &files)); err != nil {
		t.Fatalf("files: %v%s", err, diag())
	}
	if all := strings.Join(files, " "); len(files) != 2 || !strings.Contains(all, "login.go") || !strings.Contains(all, "why.go") {
		t.Errorf("the review lists %q, want the two files the rounds changed%s", files, diag())
	}
	if title := evalStr(t, p, `document.querySelector('header.bar .tb-run-step').textContent`); !strings.Contains(title, "Run "+e.id) {
		t.Errorf("the header reads %q%s", title, diag())
	}
	phoneWidth(t, p, diag)
	p.clickFile("login.go")
	card := evalStr(t, p, `[...document.querySelectorAll('.question-prompt')].map(e => e.innerText).find(t => t.startsWith('To be merged')) || ''`)
	for _, want := range []string{"Pull request text, now:", "Retry the login once", "Pushed without your review:", "Close the login", "Say why the login retries"} {
		if !strings.Contains(card, want) {
			t.Errorf("the To be merged card has no %q:\n%s%s", want, card, diag())
		}
	}
	// The decision made without the reviewer is listed here, once.
	waitJSDiag(t, p, `!!document.querySelector('`+digestCard+`')`, "the digest at the review before the merge", diag)
	// The page is at phone width since a moment: one tap can miss (tapUntil).
	tapUntil(t, p, digestCard+` button[name='toggleDigest']`,
		`document.querySelector('`+digestCard+` button[name="toggleDigest"]')?.getAttribute('aria-expanded') === 'true'`, "open the list", diag)
	waitJSDiag(t, p, `[...document.querySelectorAll('`+digestCard+` .digest-entry')].some(e => e.innerText.includes('The reason is a comment'))`, "the round's decision in the list", diag)
	if wide := evalInt(t, p, `Math.max(...[...document.querySelectorAll('.question-card, .question-card *')].map(el => Math.round(el.getBoundingClientRect().right)))`); wide > 390 {
		t.Errorf("a card reaches %dpx on a 390px screen%s", wide, diag())
	}
	captureShot(t, p.ctx, "exec-review-before-merge")
	if err := chromedp.Run(p.ctx, chromedp.EmulateReset()); err != nil {
		t.Fatal(err)
	}

	// Its quiz holds the merge until it is answered.
	quiz := filepath.Join(t.TempDir(), "quiz.json")
	if err := os.WriteFile(quiz, []byte(mergeQuiz), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(e.binary, "quiz", "--out", p.store, "--file", quiz)
	cmd.Env = e.env
	if qout, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("handcar quiz: %v\n%s", err, qout)
	}
	p.clickFile("why.go")
	answerQuiz(t, p, diag)
	if c, _ := os.ReadFile(calls); strings.Contains(string(c), "pr merge") {
		t.Fatal("merged before the approval")
	}
	e.approveOnHeader(p, "Merge", diag)
	if out = e.exec("next", e.id); !strings.Contains(out, "MERGE  ") {
		t.Fatalf("after the approval:\n%s%s", out, diag())
	}
	c, _ := os.ReadFile(calls)
	ready, merge := strings.Index(string(c), "pr ready"), strings.Index(string(c), "pr merge")
	if ready < 0 || merge < ready {
		t.Errorf("the draft was not marked ready before the merge:\n%s", c)
	}
	if got := e.listed(); got.Stage != execrun.StageDone {
		t.Errorf("run = %+v", got)
	}
}

// TestE2E_ExecReviewBeforePush: --review before-push keeps a review before
// the first push, with nothing for the reviewer to answer.
func TestE2E_ExecReviewBeforePush(t *testing.T) {
	e := newExecRun(t)
	e.goal = "## Done when\n- `test -f done.txt` exits 0.\n\n## Must stay true\n- The login works.\n"
	_, bare, calls := fakeHost(t, e)
	e.sendsByPR(bare)
	out := e.start("--review", "before-push", "--no-plan", "--repo", e.repo, "retry the login once")
	p, diag := e.review(out, "goal-review.log")
	e.open(p, checksCard, diag)
	e.end(p, "approveAndEnd", execrun.ReviewApproved, diag)
	e.exec("next", e.id)
	r := e.listed()
	mustWrite(t, r.Worktree, "done.txt", "ok\n")
	out = e.exec("next", e.id)
	p, diag = e.review(out, "code-review.log")
	e.open(p, `#files-drawer button.file-btn`, diag)
	// Commit, not Commit and push: the push has a review of its own.
	e.approveOnHeader(p, "Commit", diag)
	if c, _ := os.ReadFile(calls); strings.Contains(string(c), "pr create") {
		t.Fatalf("pushed before the last review:\n%s", c)
	}
}

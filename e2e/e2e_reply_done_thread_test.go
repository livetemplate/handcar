//go:build browser

package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/review"
)

// TestE2E_ReplyOnDoneThread (#348): a reviewer's reply on a thread the agent
// has already worked on reaches the agent with no nudge. An agent blocked in
// `handcar watch` is handed a snapshot that carries the item with the reply
// as its thread's last entry: for a comment marked done, for one that is also
// resolved, and for a question set marked done.
func TestE2E_ReplyOnDoneThread(t *testing.T) {
	p := bootChromeAgainstPrereview(t, 1200, 800, "--agent")
	p.waitReady()
	diag := captureDiag(t, p)
	p.clickFile("edited.go")
	agent := func(args ...string) {
		t.Helper()
		if _, errb, code := runCLI(t, 10*time.Second, p.binary, args...); code != 0 {
			t.Fatalf("handcar %v: %s%s", args, errb, diag())
		}
	}
	lastSeq := func() int {
		data, _ := os.ReadFile(filepath.Join(p.store, "events.jsonl"))
		seq := -1
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var e review.StreamEvent
			if json.Unmarshal([]byte(line), &e) == nil {
				seq = max(seq, e.Seq)
			}
		}
		return seq
	}
	// replyReaches blocks an agent in watch, lets the reviewer reply, and
	// reports what the watch was handed.
	replyReaches := func(what string, reply func(), has func(review.StreamEvent) bool) {
		t.Helper()
		// The agent's own marks emit a snapshot a moment later: start the
		// watch past it, so what it is handed is the reply's.
		since := lastSeq()
		for quiet := time.Now(); time.Since(quiet) < time.Second; time.Sleep(100 * time.Millisecond) {
			if n := lastSeq(); n != since {
				since, quiet = n, time.Now()
			}
		}
		got := make(chan string, 1)
		go func() {
			out, _, _ := runCLI(t, 20*time.Second, p.binary, "watch", "--out", p.store, "--since", strconv.Itoa(since))
			got <- out
		}()
		time.Sleep(500 * time.Millisecond) // the watch is blocked before the reply lands
		reply()
		out := <-got
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			var e review.StreamEvent
			if json.Unmarshal([]byte(line), &e) == nil && e.Event == "snapshot" && has(e) {
				return
			}
		}
		t.Errorf("%s: the blocked watch was not handed the reply; it got %q%s", what, out, diag())
	}
	postReply := func(card, body string) func() {
		return func() {
			tapIn(t, p, card+` button[name='openReply']`, "open the reply box", diag)
			if err := chromedp.Run(p.ctx, chromedp.WaitVisible(`.reply-form textarea`, chromedp.ByQuery), chromedp.SendKeys(`.reply-form textarea`, body, chromedp.ByQuery)); err != nil {
				t.Fatalf("type the reply: %v%s", err, diag())
			}
			tapIn(t, p, `button[name='postReply']`, "post the reply", diag)
		}
	}
	reviewerLast := func(th []review.StreamReply, body string) bool {
		return len(th) > 0 && th[len(th)-1].Author == review.AuthorReviewer && th[len(th)-1].Body == body
	}

	addLineComment(t, p, 3, 3, "make the limit configurable")
	cid := evalStr(t, p, `document.querySelector('.inline-comment').dataset.key`)
	card := `.inline-comment[data-key='` + cid + `']`
	agent("done", "--out", p.store, cid)
	agent("reply", "--out", p.store, cid, "--body", "Made it a flag.")
	waitJSDiag(t, p, `!!document.querySelector("`+card+` .thread .thread-agent")`, "the agent's reply on the done comment", diag)
	commentHas := func(body string) func(review.StreamEvent) bool {
		return func(e review.StreamEvent) bool {
			if e.Comments == nil {
				return false
			}
			for _, c := range *e.Comments {
				if c.ID == cid && reviewerLast(c.Thread, body) {
					return true
				}
			}
			return false
		}
	}
	replyReaches("a done comment", postReply(card, "use an env var instead"), commentHas("use an env var instead"))

	agent("done", "--out", p.store, cid)
	agent("reply", "--out", p.store, cid, "--body", "It reads LIMIT now.")
	waitJSDiag(t, p, `document.querySelectorAll("`+card+` .thread .thread-agent").length === 2`, "the agent's second reply", diag)
	tapIn(t, p, card+` button[name='toggleResolved']`, "resolve the comment", diag)
	p.viewAction("toggleShowResolved")
	waitJSDiag(t, p, `!!document.querySelector("`+card+`.is-resolved button[name='openReply']")`, "the resolved comment, shown", diag)
	replyReaches("a done and resolved comment", postReply(card, "name it HANDCAR_LIMIT"), commentHas("name it HANDCAR_LIMIT"))

	runAgentVerb(t, p, "ask", oneTapSet)
	qcard := `.question-card[data-key='question-q1']`
	tapIn(t, p, qcard+` button[name='pickQuestionOption']`, "answer the question", diag)
	agent("reply", "--out", p.store, "q1", "--body", "Retrying twice.")
	agent("done", "--out", p.store, "q1")
	waitJSDiag(t, p, `!!document.querySelector("`+qcard+` button[name='openReply']")`, "the done question's card offers Reply", diag)
	replyReaches("a done question set", postReply(qcard, "three times, not two"), func(e review.StreamEvent) bool {
		for _, q := range e.Questions {
			if q.ID == "q1" && reviewerLast(q.Thread, "three times, not two") {
				return true
			}
		}
		return false
	})
}

// TestE2E_StopHookHoldsTheTurn (#348): the reply is lost when the agent's turn
// ended and nothing watches. Claude Code's Stop hook holds the turn once while
// the review still hands the agent work, and names the watch command. It lets
// the turn end when a watch is waiting, when the work is done, and on the retry.
func TestE2E_StopHookHoldsTheTurn(t *testing.T) {
	p := bootChromeAgainstPrereview(t, 1200, 800, "--agent")
	p.waitReady()
	diag := captureDiag(t, p)
	p.clickFile("edited.go")
	hook := func(active bool) (int, string) {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"cwd": p.repo, "hook_event_name": "Stop", "stop_hook_active": active})
		cmd := exec.Command(p.binary, "check", "--stop-hook")
		cmd.Env = append(prefsIsolatedEnv(p.repo), "HANDCAR_STOP=")
		cmd.Stdin = strings.NewReader(string(in))
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), stderr.String()
		}
		if err != nil {
			t.Fatalf("run the hook: %v%s", err, diag())
		}
		return 0, stderr.String()
	}
	holds := func(want bool, what string) string {
		t.Helper()
		var code int
		var msg string
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			if code, msg = hook(false); (code == 2) == want {
				return msg
			}
		}
		t.Fatalf("%s: the hook exited %d, held=%v wanted %v: %s%s", what, code, code == 2, want, msg, diag())
		return ""
	}
	holds(false, "a review with no comments")

	addLineComment(t, p, 3, 3, "make the limit configurable")
	cid := evalStr(t, p, `document.querySelector('.inline-comment').dataset.key`)
	msg := holds(true, "a comment nobody watches for")
	if !strings.Contains(msg, "1 item waits") || !strings.Contains(msg, "handcar watch --out") || !strings.Contains(msg, p.store) {
		t.Errorf("the message does not name the work and the command: %s", msg)
	}
	if code, msg := hook(true); code != 0 {
		t.Errorf("the hook held the retry too (exit %d): %s", code, msg)
	}

	// A watch blocked on the stream: the agent is already listening.
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		// Past the comment's snapshot, so it blocks.
		data, _ := os.ReadFile(filepath.Join(p.store, "events.jsonl"))
		seq := 0
		for _, e := range parseStreamEvents(string(data)) {
			seq = max(seq, e.Seq)
		}
		runCLI(t, 6*time.Second, p.binary, "watch", "--out", p.store, "--since", strconv.Itoa(seq))
	}()
	holds(false, "a watch is waiting")
	<-watching

	// The work done: nothing waits.
	if _, errb, code := runCLI(t, 10*time.Second, p.binary, "done", "--out", p.store, cid); code != 0 {
		t.Fatalf("handcar done: %s%s", errb, diag())
	}
	holds(false, "the comment is done")
}

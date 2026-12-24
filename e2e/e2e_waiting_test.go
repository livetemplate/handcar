//go:build browser

// End-to-end for the notice that the agent waits in its chat, and for the
// agent's notes on a comment it works on (#346).
//
// Run: go test -tags=browser -run 'TestE2E_WaitingNotice|TestE2E_RunPageWaitingNotice|TestE2E_ProgressNotes' ./e2e/...

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/livetemplate/handcar/internal/execrun"
	"github.com/livetemplate/handcar/internal/review"
)

// claudeHook runs one of handcar's Claude Code hooks as Claude Code does, and
// returns a wait for its end.
func claudeHook(t *testing.T, binary string, env []string, flag, event, session, cwd string, more map[string]any) (wait func()) {
	t.Helper()
	in := map[string]any{"hook_event_name": event, "session_id": session, "cwd": cwd}
	for k, v := range more {
		in[k] = v
	}
	data, _ := json.Marshal(in)
	cmd := exec.Command(binary, "check", flag)
	cmd.Env = append(append([]string{}, env...), "CLAUDE_PID="+strconv.Itoa(os.Getpid()), "HANDCAR_STOP=")
	cmd.Stdin = strings.NewReader(string(data))
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return func() {
		t.Helper()
		select {
		case err := <-ended:
			if err != nil || out.Len() > 0 {
				t.Fatalf("%s hook: err %v, printed %q (it must print nothing)", event, err, out.String())
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the %s hook did not end", event)
		}
	}
}

// openPrompt opens a prompt of tool as Claude Code shows one, and returns what
// answers it in the chat: the call's result reaches the transcript.
func openPrompt(t *testing.T, binary string, env []string, session, cwd, tool string) (answer func()) {
	t.Helper()
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	line := func(part map[string]any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"message": map[string]any{"content": []any{part}}})
		f, err := os.OpenFile(transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		_, _ = f.Write(append(b, '\n'))
	}
	input := map[string]any{"text": "s3cret-marker"}
	line(map[string]any{"type": "tool_use", "id": "call", "name": tool, "input": input})
	wait := claudeHook(t, binary, env, "--waiting-hook", "PermissionRequest", session, cwd, map[string]any{"tool_name": tool, "tool_input": input, "transcript_path": transcript})
	return func() {
		t.Helper()
		line(map[string]any{"type": "tool_result", "tool_use_id": "call"})
		wait()
	}
}

const noticeShown = `!!document.querySelector('.waits-notice')`

// goneSoon checks that js turns true within the three seconds the plan promises.
func goneSoon(t *testing.T, p *runningPrereview, js, what string, diag func() string) {
	t.Helper()
	start := time.Now()
	waitJSDiag(t, p, js, what, diag)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("%s took %v, want under 3s%s", what, took, diag())
	}
}

// TestE2E_WaitingNotice: each way the agent can wait in its chat shows one
// notice at once, with nothing of what it asked, and the notice goes by itself
// when the agent is answered there.
func TestE2E_WaitingNotice(t *testing.T) {
	for _, vp := range []struct {
		name string
		w, h int
	}{{"desktop", 1200, 800}, {"phone", 390, 844}} {
		t.Run(vp.name, func(t *testing.T) {
			p := bootChromeAgainstPrereview(t, vp.w, vp.h, "--agent")
			diag := captureDiag(t, p)
			p.waitReadyAt(vp.w, vp.h)
			env := prefsIsolatedEnv(p.repo)
			check := func(what string) {
				t.Helper()
				waitJSDiag(t, p, noticeShown, "the notice for "+what, diag)
				text := evalStr(t, p, `document.querySelector('.waits-notice').innerText`)
				if !strings.Contains(text, "The agent waits for you") || !strings.Contains(text, "Answer in its chat.") || !strings.Contains(text, "Since ") {
					t.Errorf("%s: the notice reads %q%s", what, text, diag())
				}
				if evalInt(t, p, `document.querySelectorAll('.waits-notice').length + 10 * document.querySelectorAll('.waits-notice button, .waits-notice a').length`) != 1 {
					t.Errorf("%s: want one notice, with nothing to tap%s", what, diag())
				}
				if evalInt(t, p, `document.documentElement.outerHTML.includes('s3cret-marker') ? 1 : 0`) != 0 {
					t.Errorf("%s: the page holds what the agent asked", what)
				}
				// On screen, and no wider than it.
				if evalInt(t, p, `(() => { const r = document.querySelector('.waits-notice').getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight && r.left >= 0 && r.right <= innerWidth && document.documentElement.scrollWidth <= innerWidth ? 1 : 0; })()`) != 1 {
					t.Errorf("%s: the notice is not whole on the screen%s", what, diag())
				}
			}
			for _, tool := range []string{"Bash", "AskUserQuestion", "ExitPlanMode"} {
				answer := openPrompt(t, p.binary, env, "s1", p.repo, tool)
				check(tool)
				if tool == "Bash" {
					waitPhase(t, p, "waiting", "Answer in its chat", 5*time.Second, diag)
					captureShot(t, p.ctx, "agent-waits-"+vp.name)
				}
				answer()
				goneSoon(t, p, "!"+noticeShown, tool+" answered", diag)
			}
			claudeHook(t, p.binary, env, "--waiting-hook", "Elicitation", "s1", p.repo, nil)()
			check("a form")
			claudeHook(t, p.binary, env, "--waiting-hook", "ElicitationResult", "s1", p.repo, nil)()
			goneSoon(t, p, "!"+noticeShown, "the form answered", diag)

			claudeHook(t, p.binary, env, "--stop-hook", "Stop", "s1", p.repo, nil)()
			check("a turn that ended")
			// A watch listens: the next comment reaches the agent.
			stop := heartbeat(t, p, 0, 200*time.Millisecond)
			goneSoon(t, p, "!"+noticeShown, "a watch listens", diag)
			// An open prompt blocks the agent all the same.
			answer := openPrompt(t, p.binary, env, "s1", p.repo, "Write")
			check("a prompt while a watch listens")
			answer()
			goneSoon(t, p, "!"+noticeShown, "that prompt answered", diag)
			stop()
			_ = os.Remove(filepath.Join(storeOf(p), review.AgentCursorFileName))
			check("the turn, once nothing listens")
			claudeHook(t, p.binary, env, "--waiting-hook", "UserPromptSubmit", "s1", p.repo, nil)()
			goneSoon(t, p, "!"+noticeShown, "your next message", diag)
		})
	}
}

// TestE2E_ProgressNotes: the newest note shows on the comment while the agent
// is on it and changes no count. The agent's reply folds the notes away.
func TestE2E_ProgressNotes(t *testing.T) {
	for _, vp := range []struct {
		name string
		w, h int
	}{{"desktop", 1200, 800}, {"phone", 390, 844}} {
		t.Run(vp.name, func(t *testing.T) {
			p := bootChromeAgainstPrereview(t, 1200, 800, "--agent")
			diag := captureDiag(t, p)
			p.waitReady()
			p.clickFile("edited.go")
			addLineComment(t, p, 3, 3, "rename this everywhere")
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(int64(vp.w), int64(vp.h))); err != nil {
				t.Fatal(err)
			}
			id := evalStr(t, p, `document.querySelector('.inline-comment').dataset.key`)
			cli := func(args ...string) {
				t.Helper()
				if out, err := exec.Command(p.binary, args...).CombinedOutput(); err != nil {
					t.Fatalf("handcar %v: %v\n%s%s", args, err, out, diag())
				}
			}
			counts := func() string {
				t.Helper()
				return evalStr(t, p, `(document.querySelector('.queue-trigger .queue-counts') || {textContent: ''}).textContent + '|' + document.querySelectorAll('.inline-comment .thread-entry').length + '|' + document.querySelector('.inline-comment header').innerText`)
			}
			before := counts()
			note := func(text string) {
				t.Helper()
				cli("status", "--out", p.store, "--for", id, text)
				waitJSDiag(t, p, `(document.querySelector('.inline-comment .progress-text') || {textContent: ''}).textContent === `+strconv.Quote(text), "the note", diag)
			}
			note("Finding the callers.")
			note("Updating the callers. The tests are left.")
			if n := evalInt(t, p, `document.querySelectorAll('.progress-note').length + 10 * document.querySelectorAll('.progress-past').length`); n != 1 {
				t.Errorf("want the newest note alone%s", diag())
			}
			if after := counts(); after != before {
				t.Errorf("a note changed the counts or the card's header: %q, was %q%s", after, before, diag())
			}
			if evalInt(t, p, `(() => { const r = document.querySelector('.progress-note').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth ? 1 : 0; })()`) != 1 {
				t.Errorf("the note is wider than the screen%s", diag())
			}
			captureShot(t, p.ctx, "progress-note-"+vp.name)

			cli("done", "--out", p.store, id)
			cli("reply", "--out", p.store, id, "--body", "Renamed it in 6 files.")
			waitJSDiag(t, p, `!document.querySelector('.progress-note') && (document.querySelector('.progress-past summary') || {textContent: ''}).textContent === '2 progress notes'`, "the notes to fold", diag)
			// An open fold stays open when the page updates.
			evalStr(t, p, `(document.querySelector('.progress-past').open = true, '')`)
			cli("status", "--out", p.store, "working", "Something else")
			waitJSDiag(t, p, `!!document.querySelector('.llm-working')`, "a live update", diag)
			if evalInt(t, p, `document.querySelector('.progress-past').open && document.querySelectorAll('.progress-past li').length === 2 ? 1 : 0`) != 1 {
				t.Errorf("the open notes closed, or lack one%s", diag())
			}
			captureShot(t, p.ctx, "progress-past-"+vp.name)
		})
	}
}

// TestE2E_RunPageWaitingNotice: while the agent builds no review is open, so
// the run's page says that the agent waits, by a push, and stops saying it.
func TestE2E_RunPageWaitingNotice(t *testing.T) {
	w := startPaceRun(t)
	p, diag := w.page, w.diag
	origin := p.url[:strings.Index(p.url, "/?")]
	r, err := (execrun.Store{Root: w.e.runs}).Load(w.e.id)
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "HANDCAR_LIBRARY_DIR="+filepath.Dir(w.e.runs))
	for _, vp := range []struct {
		name string
		w, h int64
	}{{"desktop", 1200, 800}, {"phone", 390, 844}} {
		if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(vp.w, vp.h), chromedp.Navigate(origin+"/_run/")); err != nil {
			t.Fatal(err)
		}
		waitJSDiag(t, p, `!!document.querySelector('.rp-status.is-agent')`, "the run at work", diag)
		answer := openPrompt(t, p.binary, env, "s1", r.Dir(), "Bash")
		waitJSDiag(t, p, `!!document.querySelector('.rp-status.is-you')`, "the notice on the run's page", diag)
		body := evalStr(t, p, `document.body.innerText`)
		for _, want := range []string{"The agent waits for you", "Answer in its chat", "waiting for you"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the page lacks %q%s", vp.name, want, diag())
			}
		}
		if strings.Contains(body, "Nothing needs you") || strings.Contains(body, "s3cret-marker") {
			t.Errorf("%s: the page reads %q%s", vp.name, body, diag())
		}
		if evalInt(t, p, `document.documentElement.scrollWidth <= innerWidth ? 1 : 0`) != 1 {
			t.Errorf("%s: the page scrolls sideways%s", vp.name, diag())
		}
		captureShot(t, p.ctx, "run-agent-waits-"+vp.name)
		answer()
		goneSoon(t, p, `!!document.querySelector('.rp-status.is-agent')`, "answered", diag)
	}
}

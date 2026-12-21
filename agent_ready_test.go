package main

import (
	"bufio"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
)

// agentPreamble launches an agent-mode review of repo with args and returns
// its REPO and STORE lines and the ready event's repo. The review is stopped.
func agentPreamble(t *testing.T, repo string, args ...string) (repoLine, storeLine, readyRepo string) {
	t.Helper()
	cmd := exec.Command(prereviewBin(t), append(append([]string{"--agent", "--port", "0", "--host", "127.0.0.1"}, args...), repo)...)
	cmd.Env = isolatedEnv(t.TempDir())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	stop := time.AfterFunc(60*time.Second, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "REPO "); ok {
			repoLine = v
		}
		if v, ok := strings.CutPrefix(line, "STORE "); ok {
			storeLine = v
		}
		var ev struct{ Event, Repo string }
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &ev) == nil && ev.Event == "ready" {
			return repoLine, storeLine, ev.Repo
		}
	}
	t.Fatalf("no ready event (REPO %q, STORE %q)", repoLine, storeLine)
	return
}

// TestAgentReadyRepoWithoutOut: with no --out, REPO and the ready event name
// the reviewed folder, and the store is under it.
func TestAgentReadyRepoWithoutOut(t *testing.T) {
	repo := execruntest.GitRepo(t)
	repoLine, storeLine, readyRepo := agentPreamble(t, repo)
	if repoLine != repo || readyRepo != repo || storeLine != filepath.Join(repo, ".handcar") {
		t.Errorf("REPO %q, ready repo %q, STORE %q; want REPO and repo %q", repoLine, readyRepo, storeLine, repo)
	}
}

// TestAgentReadyRepoWithOut: #395. With --out, REPO and the ready event still
// name the reviewed folder, so an agent finds the reviewed files there; only
// STORE moves to --out.
func TestAgentReadyRepoWithOut(t *testing.T) {
	repo := execruntest.GitRepo(t)
	out := t.TempDir()
	repoLine, storeLine, readyRepo := agentPreamble(t, repo, "--out", out)
	if repoLine != repo || readyRepo != repo {
		t.Errorf("REPO %q, ready repo %q; want the reviewed folder %q", repoLine, readyRepo, repo)
	}
	if storeLine != filepath.Join(out, ".handcar") {
		t.Errorf("STORE %q, want it under --out %q", storeLine, out)
	}
}

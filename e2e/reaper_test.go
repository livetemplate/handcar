//go:build browser

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A test stops its servers and browsers in t.Cleanup, which runs only when the
// test process ends by itself. A run that is killed, or that hits go test's
// -timeout, skips it: the servers then ran for days, and their folders filled
// the disk. So everything the suite writes goes into one folder, and a small
// shell outside the suite waits for the suite to end, in any way. Then it kills
// what still runs from that folder and removes it.

// reaperScript waits on file 3, a pipe whose other end only the suite holds: it
// closes when the suite is gone, however it went. The shell leaves a child that
// belongs to init, so killing the suite with all its children misses it. The
// folder comes in the environment, or pkill would match this shell too.
const reaperScript = `(
	read _ <&3
	for i in 1 2 3 4 5 6 7 8 9 10; do
		pkill -KILL -f -- "$E2E_ROOT/"
		rm -rf -- "$E2E_ROOT" 2>/dev/null
		[ -e "$E2E_ROOT" ] || exit 0
		sleep 0.3
	done
) &`

// keptDir is the temporary folder outside the suite's own, for a file that must
// outlive the run.
var keptDir = os.TempDir()

// suiteFolder makes the suite's folder, sends every temporary file of this
// process and its children there, and starts its reaper. done ends the suite's
// use of it.
func suiteFolder() (root string, done func(), err error) {
	// Short: Chromium puts a socket below it, and a socket's path is limited.
	if root, err = os.MkdirTemp("", "hc-e2e-"); err != nil {
		return "", nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return "", nil, err
	}
	defer r.Close()
	cmd := exec.Command("sh", "-c", reaperScript)
	cmd.Env = append(os.Environ(), "E2E_ROOT="+root)
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{r}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // a signal to the suite's group is not for it
	if err := cmd.Run(); err != nil {                    // no output taken: the child holds it open, and Run would wait for it
		return "", nil, fmt.Errorf("start the reaper: %w", err)
	}
	if err := os.Setenv("TMPDIR", root); err != nil {
		return "", nil, err
	}
	return root, func() { _ = w.Close() }, nil
}

// reaperChildEnv makes this test binary a suite that starts a server and hangs.
// It names the file that gets the server's pid and the suite's folder.
const reaperChildEnv = "E2E_REAPER_CHILD"

func reaperChild(root string) {
	server := filepath.Join(root, "server")
	_ = os.WriteFile(server, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o755)
	cmd := exec.Command(server)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // as a run's page is, on its own
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.WriteFile(os.Getenv(reaperChildEnv), []byte(fmt.Sprintf("%d %s\n", cmd.Process.Pid, root)), 0o600)
	select {}
}

// A suite that is killed runs no cleanup. Its servers stop all the same, and
// its folder goes.
func TestE2E_KilledSuiteLeavesNothing(t *testing.T) {
	note := filepath.Join(t.TempDir(), "started")
	suite := exec.Command(os.Args[0], "-test.run=^$")
	suite.Env = append(os.Environ(), reaperChildEnv+"="+note)
	suite.Stderr = os.Stderr
	if err := suite.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = suite.Process.Kill(); _ = suite.Wait() })
	soon := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatalf("not in time: %s", what)
	}
	var pid int
	var root string
	soon("the suite starts its server", func() bool {
		data, _ := os.ReadFile(note)
		first, rest, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
		pid, _ = strconv.Atoi(first)
		root = rest
		return ok && strings.HasSuffix(string(data), "\n")
	})
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the server does not run: %v", err)
	}
	if err := suite.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	soon("the server stops", func() bool { return syscall.Kill(pid, 0) != nil })
	soon("the folder goes", func() bool { _, err := os.Stat(root); return os.IsNotExist(err) })
}

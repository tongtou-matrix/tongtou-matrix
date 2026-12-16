package main

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestRealTmuxExactPaneTargetCaptureAndSendKeys verifies that tmux 3.6+ accepts
// tmuxExactPaneTarget(session) ("=<session>:") for pane-level capture-pane and
// send-keys, whereas bare "=<session>" fails with "can't find pane".
func TestRealTmuxExactPaneTargetCaptureAndSendKeys(t *testing.T) {
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	sock := fmt.Sprintf("tongtou-exact-pane-test-%d", time.Now().UnixNano())
	sess := "tongtou-exact-a"
	defer func() { _ = exec.Command(tmuxPath, "-L", sock, "kill-server").Run() }()

	if out, err := exec.Command(tmuxPath, "-L", sock, "new-session", "-d", "-s", sess, "/bin/sh", "-c", "printf 'dev@host ~ %% '; sleep 5").CombinedOutput(); err != nil {
		t.Fatalf("new-session failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	paneTarget := tmuxExactPaneTarget(sess)
	if paneTarget != "="+sess+":" {
		t.Fatalf("unexpected exact pane target: %q", paneTarget)
	}

	ready := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		out, err := exec.Command(tmuxPath, "-L", sock, "capture-pane", "-p", "-t", paneTarget).Output()
		if err == nil && shellPromptReady(string(out)) {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("capture-pane -t %q failed to observe ready shell prompt", paneTarget)
	}

	if out, err := exec.Command(tmuxPath, "-L", sock, "send-keys", "-l", "-t", paneTarget, "--", "echo ok").CombinedOutput(); err != nil {
		t.Fatalf("send-keys -t %q failed: %v (%s)", paneTarget, err, strings.TrimSpace(string(out)))
	}
}

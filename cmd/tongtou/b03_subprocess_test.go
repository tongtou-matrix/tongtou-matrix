package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const b03HelperArg = "-test.run=^TestB03TreeHelper$"

func b03Command(dir, role string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], b03HelperArg)
	cmd.Dir = dir
	cmd.Env = setEnv(os.Environ(), "GORACE", "atexit_sleep_ms=0")
	cmd.Env = setEnv(cmd.Env, "TONGTOU_TEST_B03_ROLE", role)
	return cmd
}

// The grandchild keeps both output pipes open even after the leader exits.
// Its ready file is published only after it has written to both pipes.
func TestB03TreeHelper(t *testing.T) {
	if len(os.Args) != 2 || os.Args[1] != b03HelperArg {
		return
	}
	switch os.Getenv("TONGTOU_TEST_B03_ROLE") {
	case "neighbor":
		b03AwaitRelease(t, "neighbor-exit")
	case "leaf":
		fmt.Fprint(os.Stdout, "leaf stdout")
		fmt.Fprint(os.Stderr, "leaf stderr")
		pids := fmt.Sprintf("%d %d", os.Getppid(), os.Getpid())
		if err := os.WriteFile("ready.tmp", []byte(pids), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename("ready.tmp", "ready"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
	case "leader":
		cmd := b03Command(".", "leaf")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		b03AwaitRelease(t, "release")
	}
}

func b03AwaitRelease(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		if _, err := os.Stat(path); err == nil {
			os.Exit(0)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("did not see %s", path)
}

// A PID probe alone could mistake a killed, unreaped neighbor for a survivor.
func b03Neighbor(t *testing.T, dir string) func() {
	t.Helper()
	neighbor := b03Command(dir, "neighbor")
	if err := neighbor.Start(); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(filepath.Join(dir, "neighbor-exit"), nil, 0600); err != nil {
			_ = neighbor.Process.Kill()
			t.Error(err)
		}
		watchdog := time.AfterFunc(3*time.Second, func() { _ = neighbor.Process.Kill() })
		defer watchdog.Stop()
		if err := neighbor.Wait(); err != nil {
			t.Errorf("unrelated same-path process could not exit normally: %v", err)
		}
	}
}

type b03Result struct {
	stdout, stderr string
	readErr, err   error
	returnedAt     time.Time
}

func b03Run(ctx context.Context, cmd *exec.Cmd, stream bool) b03Result {
	var out, diagnostic bytes.Buffer
	var r b03Result
	if stream {
		r.stderr, r.readErr, r.err = drainOwned(ctx, cmd, nil, nil, func(src io.Reader) error {
			_, err := io.Copy(&out, src)
			return err
		})
	} else {
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		r.err = runOwned(ctx, cmd, "b03-test")
		r.stderr = diagnostic.String()
	}
	r.stdout = out.String()
	r.returnedAt = time.Now()
	return r
}

func b03WaitPIDs(t *testing.T, dir string, done <-chan b03Result) (int, int) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		if data, err := os.ReadFile(filepath.Join(dir, "ready")); err == nil {
			var leader, leaf int
			if n, err := fmt.Sscan(string(data), &leader, &leaf); n != 2 || err != nil ||
				leader <= 1 || leaf <= 1 || leader == leaf || !processAlive(leader) || !processAlive(leaf) {
				t.Fatalf("expected live leader and leaf, got %q", data)
			}
			return leader, leaf
		}
		select {
		case r := <-done:
			t.Fatalf("command returned before ready: %+v", r)
		case <-time.After(5 * time.Millisecond):
		}
	}
	t.Fatal("no readiness signal from grandchild")
	return 0, 0
}

func b03Exercise(t *testing.T, stream bool, action string) {
	dir := t.TempDir()
	checkNeighbor := b03Neighbor(t, dir)
	defer checkNeighbor()
	limit := 12 * time.Second
	if action == "timeout" {
		limit = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	done := make(chan b03Result, 1)
	go func() { done <- b03Run(ctx, b03Command(dir, "leader"), stream) }()
	leader, leaf := b03WaitPIDs(t, dir, done)
	if action == "exit" || action == "race" {
		if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if action == "cancel" || action == "race" {
		cancel()
	}
	if action == "timeout" {
		<-ctx.Done()
	}
	select {
	case r := <-done:
		if deadline, _ := ctx.Deadline(); action == "timeout" && r.returnedAt.Before(deadline) {
			t.Errorf("returned before deadline: %+v", r)
		}
		b03CheckResult(t, action, r)
	case <-time.After(directChildShutdown + 500*time.Millisecond):
		t.Fatal("shutdown exceeded a single budget")
	}
	if processAlive(leader) || processAlive(leaf) {
		t.Fatalf("managed process still alive: leader=%d leaf=%d", leader, leaf)
	}
}

func b03CheckResult(t *testing.T, action string, r b03Result) {
	t.Helper()
	if r.stdout != "leaf stdout" || r.stderr != "leaf stderr" || r.readErr != nil {
		t.Errorf("inherited pipes were not drained: %+v", r)
	}
	if errors.Is(r.err, errGroupUnconfirmed) {
		t.Errorf("shutdown not confirmed: %v", r.err)
	}
	if action == "exit" && r.err != nil {
		t.Errorf("unexpected exit error: %v", r.err)
	}
	if (action == "cancel" || action == "timeout") && r.err == nil {
		t.Errorf("%s reported success", action)
	}
}

func TestB03TreeSubprocess(t *testing.T) {
	b03RunMatrix(t)
}

// The native windows-latest job selects TestWin* from this package.
func TestWinB03TreeSubprocess(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("native Windows Job Objects")
	}
	b03RunMatrix(t)
}

func b03RunMatrix(t *testing.T) {
	for _, path := range []string{"oneshot", "stream"} {
		for _, action := range []string{"exit", "cancel", "timeout", "race"} {
			t.Run(path+"/"+action, func(t *testing.T) {
				b03Exercise(t, path == "stream", action)
			})
		}
	}
}

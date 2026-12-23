//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestProcJobHelper(t *testing.T) {
	mode := os.Getenv("TONGTOU_PROC_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "eof":
		winReady()
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "group":
		spawnWinGrand()
		winReady()
		time.Sleep(30 * time.Second)
	case "sleep":
		winReady()
		time.Sleep(30 * time.Second)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func winReady() {
	path := os.Getenv("TONGTOU_PROC_READY")
	if path == "" {
		return
	}
	_ = os.WriteFile(path, []byte("1"), 0o644)
}

func spawnWinGrand() {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcJobHelper$", "-test.v=false")
	cmd.Env = setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "sleep")
	cmd.Env = setEnv(cmd.Env, "TONGTOU_PROC_READY", "")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		os.Exit(3)
	}
	path := os.Getenv("TONGTOU_PROC_PIDFILE")
	if path == "" {
		return
	}
	born := winBorn(cmd.Process.Pid)
	text := strconv.Itoa(cmd.Process.Pid)
	if born != 0 {
		text += " " + strconv.FormatInt(born, 10)
	}
	_ = os.WriteFile(path, []byte(text), 0o644)
}

func winBorn(pid int) int64 {
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		born, ok := lookupProcessCreateTime(pid)
		if ok && born != 0 {
			return born
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func launchWin(t *testing.T, mode string, opt TreeOptions) (*ManagedProcessTree, string) {
	t.Helper()
	dir := t.TempDir()
	pidfile := dir + `\grand.pid`
	ready := dir + `\ready`
	env := setEnv(os.Environ(), "TONGTOU_PROC_HELPER", mode)
	env = setEnv(env, "TONGTOU_PROC_PIDFILE", pidfile)
	env = setEnv(env, "TONGTOU_PROC_READY", ready)
	opt.Env = env
	if opt.Grace == 0 {
		opt.Grace = directChildShutdown
	}
	tree, err := LaunchManagedTree(os.Args[0], []string{"-test.run=^TestProcJobHelper$", "-test.v=false"}, opt)
	if err != nil {
		t.Fatal(err)
	}
	winWait(t, ready)
	captured := tree.Direct().CreateTimeUnixNano
	t.Cleanup(func() {
		_, _ = tree.Shutdown()
		pid, born := winPIDFile(pidfile)
		if pid > 4 && born != 0 {
			_ = terminatePID(pid, born)
		}
		id := tree.Direct()
		if captured != 0 && id.PID > 4 {
			_ = terminatePID(id.PID, captured)
		}
	})
	return tree, pidfile
}

func winWait(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", path)
}

func winPIDFile(path string) (int, int64) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0, 0
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0, 0
	}
	var born int64
	if len(fields) > 1 {
		born, _ = strconv.ParseInt(fields[1], 10, 64)
	}
	return pid, born
}

func TestAJob01JobModeReapsGrandchild(t *testing.T) {
	tree, pidfile := launchWin(t, "group", TreeOptions{Grace: directChildShutdown})
	gpid, gborn := winPIDFile(pidfile)
	if gpid <= 4 || gborn == 0 {
		t.Fatalf("grandchild %d %d", gpid, gborn)
	}
	start := time.Now()
	app, con := tree.Shutdown()
	if time.Since(start) > directChildShutdown+500*time.Millisecond {
		t.Fatalf("budget %s", time.Since(start))
	}
	if app.Mode != modeJob || app.Code == con.Code {
		t.Fatalf("mode %s codes %s %s", app.Mode, app.Code, con.Code)
	}
	if !app.ZeroOrphansInScope || processAlive(tree.Direct().PID) || processAlive(gpid) {
		t.Fatalf("app %+v leader %v grand %v", app, processAlive(tree.Direct().PID), processAlive(gpid))
	}
}

func TestAJob01DenyJobPreservesMismatchedPID(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcJobHelper$", "-test.v=false")
	cmd.Env = setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "sleep")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	born := winBorn(cmd.Process.Pid)
	if born == 0 {
		_ = cmd.Process.Kill()
		t.Fatal("no create time")
	}
	t.Cleanup(func() {
		_ = terminatePID(cmd.Process.Pid, born)
		_ = cmd.Wait()
	})
	tree, _ := launchWin(t, "eof", TreeOptions{DenyJob: true, Grace: time.Second})
	if tree.UserDiagnostic() != JobDeniedDiagnostic {
		t.Fatal(tree.UserDiagnostic())
	}
	tree.NoteIdentity(ProcIdentity{PID: cmd.Process.Pid, CreateTimeUnixNano: born + 1})
	app, _ := tree.Shutdown()
	if app.Mode != modeFallback || app.Diagnostic != JobDeniedDiagnostic {
		t.Fatalf("mode %s diag %s", app.Mode, app.Diagnostic)
	}
	if !processAlive(cmd.Process.Pid) {
		t.Fatal("mismatched pid was killed")
	}
	found := false
	for _, row := range app.Direct {
		if row.Identity.PID == cmd.Process.Pid && row.Outcome == outcomeSkippedReuse {
			found = true
		}
	}
	if !found {
		t.Fatalf("direct %+v", app.Direct)
	}
}

func TestAJob01DenyJobReapsMatchedDescendant(t *testing.T) {
	tree, pidfile := launchWin(t, "group", TreeOptions{DenyJob: true, Grace: directChildShutdown})
	gpid, gborn := winPIDFile(pidfile)
	if gpid <= 4 || gborn == 0 {
		t.Fatalf("grandchild %d %d", gpid, gborn)
	}
	tree.NoteIdentity(ProcIdentity{PID: gpid, CreateTimeUnixNano: gborn})
	start := time.Now()
	app, _ := tree.Shutdown()
	elapsed := time.Since(start)
	if elapsed < time.Second || elapsed > directChildShutdown+500*time.Millisecond {
		t.Fatalf("elapsed %s", elapsed)
	}
	if app.Mode != modeFallback || app.Diagnostic != JobDeniedDiagnostic {
		t.Fatalf("mode %s diag %s", app.Mode, app.Diagnostic)
	}
	found := false
	for _, row := range app.Direct {
		if row.Identity.PID != gpid {
			continue
		}
		found = true
		if row.Outcome != outcomeKilled && row.Outcome != outcomeExited {
			t.Fatalf("descendant outcome %s", row.Outcome)
		}
	}
	if !found || processAlive(gpid) || processAlive(tree.Direct().PID) {
		t.Fatalf("matched descendant still tracked %+v alive %v", app.Direct, processAlive(gpid))
	}
}

func TestAJob01AssignDenialConfirmsTermination(t *testing.T) {
	SetAssignDenialHook(func() bool { return true })
	t.Cleanup(func() { SetAssignDenialHook(nil) })
	before := assignDenialConfirmed.Load()
	tree, _ := launchWin(t, "sleep", TreeOptions{Grace: time.Second})
	if assignDenialConfirmed.Load() <= before {
		t.Fatal("suspended child termination was not confirmed")
	}
	if tree.UserDiagnostic() != JobDeniedDiagnostic {
		t.Fatal(tree.UserDiagnostic())
	}
	app, _ := tree.Shutdown()
	if app.Mode != modeFallback || app.Diagnostic != JobDeniedDiagnostic {
		t.Fatalf("mode %s diag %s", app.Mode, app.Diagnostic)
	}
}

func TestWorktreeRMStructSize(t *testing.T) {
	if unsafe.Sizeof(rmProcessInfo{}) != 668 {
		t.Fatalf("size %d", unsafe.Sizeof(rmProcessInfo{}))
	}
}

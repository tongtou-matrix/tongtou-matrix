//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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
	case "combined":
		_, _ = io.WriteString(os.Stdout, "out1")
		_, _ = io.WriteString(os.Stderr, "err")
		_, _ = io.WriteString(os.Stdout, "out2")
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

func TestWinB03AssignDenialConfirmsTermination(t *testing.T) {
	for _, denied := range []string{"job", "assign"} {
		t.Run(denied, func(t *testing.T) {
			SetJobDenialHook(func() bool { return denied == "job" })
			SetAssignDenialHook(func() bool { return denied == "assign" })
			t.Cleanup(func() {
				SetJobDenialHook(nil)
				SetAssignDenialHook(nil)
			})
			before := assignDenialConfirmed.Load()
			ready := t.TempDir() + "\\ready"
			env := setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "sleep")
			env = setEnv(env, "TONGTOU_PROC_READY", ready)
			tree, err := LaunchManagedTree(os.Args[0], []string{"-test.run=^TestProcJobHelper$"}, TreeOptions{Env: env})
			if tree != nil {
				tree.Shutdown()
				t.Fatal("unmanaged fallback returned")
			}
			if !errors.Is(err, errJobPolicyDenied) || errors.Is(err, errGroupUnconfirmed) {
				t.Fatalf("job denial: %v", err)
			}
			want := uint32(0)
			if denied == "assign" {
				want = 1
			}
			if got := assignDenialConfirmed.Load() - before; got != want {
				t.Fatalf("confirmed suspended terminations %d, want %d", got, want)
			}
			if _, err := os.Stat(ready); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("suspended process ran: %v", err)
			}
		})
	}
}

func TestWinB03PrivateJob(t *testing.T) {
	tree, _ := launchWin(t, "eof", TreeOptions{})
	w := tree.rt.(*winTree)
	var flags uint32
	getFlags := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetHandleInformation")
	ok, _, err := getFlags.Call(uintptr(w.job), uintptr(unsafe.Pointer(&flags)))
	if ok == 0 || flags&windows.HANDLE_FLAG_INHERIT != 0 || !jobLimitsConfirmed(w.job) {
		t.Fatalf("job flags=%x ok=%d error=%v", flags, ok, err)
	}
	if jobEmpty(w.job) || !w.identityMatches(w.Direct()) {
		t.Fatal("expected active leader in private job")
	}
	app, _ := tree.Shutdown()
	if !app.ZeroOrphansInScope || !app.ResourceLimitsEnforced || w.job != 0 {
		t.Fatalf("shutdown did not verify and release job: %+v", app)
	}
}

func TestWinB03CombinedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcJobHelper$")
	cmd.Env = setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "combined")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := runOwned(ctx, cmd, ""); err != nil || buf.String() != "out1errout2" {
		t.Fatalf("combined output=%q err=%v", buf.String(), err)
	}
}

func TestWinB03BareJobExecutable(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "Git tools")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "git.exe"), image, 0700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	t.Chdir(cwd)
	t.Setenv("PATH", cwd)
	t.Setenv("PATHEXT", ".CMD")
	if jobSearchPath("git", nil) != cwd || jobSearchPath("git", []string{}) != "" {
		t.Fatal("explicitly empty environment inherited PATH or nil environment lost PATH")
	}
	if err := os.WriteFile("git.exe", []byte("CWD decoy"), 0600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "pAtH=;.;"+cwd+";"+bin, "TONGTOU_PROC_HELPER=combined")
	args := []string{"-test.run=^TestProcJobHelper$"}
	// Native Git needs separate data and diagnostics, even for a bare name.
	out, diag, app, _, err := RunManagedCommand("git", args, TreeOptions{Env: env})
	if err != nil || out != "out1out2" || diag != "err" || app.Mode != modeJob || !app.ZeroOrphansInScope {
		t.Fatalf("bare launch: stdout=%q stderr=%q report=%+v err=%v", out, diag, app, err)
	}
	// A shared writer requests a single pipe and must preserve write order.
	var combined lockedBuffer
	tree, err := LaunchManagedTree("git", args, TreeOptions{Env: env, Stdout: &combined, Stderr: &combined})
	if err != nil {
		t.Fatal(err)
	}
	waitErr := tree.rt.WaitFor(10 * time.Second)
	app, _ = tree.Shutdown()
	if waitErr != nil || tree.ExitError() != nil || tree.rt.OutputIncomplete() ||
		combined.String() != "out1errout2" || app.Mode != modeJob || !app.ZeroOrphansInScope {
		t.Fatalf("combined bare launch: output=%q report=%+v wait=%v exit=%v", combined.String(), app, waitErr, tree.ExitError())
	}
}

func TestWorktreeRMStructSize(t *testing.T) {
	if unsafe.Sizeof(rmProcessInfo{}) != 668 {
		t.Fatalf("size %d", unsafe.Sizeof(rmProcessInfo{}))
	}
}

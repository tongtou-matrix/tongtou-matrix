//go:build !windows

package main

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestProcJobHelper(t *testing.T) {
	mode := os.Getenv("TONGTOU_PROC_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "eof":
		helperReady()
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "ignore":
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM)
		helperReady()
		time.Sleep(30 * time.Second)
	case "group":
		spawnGrand(false)
		helperReady()
		time.Sleep(30 * time.Second)
	case "escape":
		spawnGrand(true)
		helperReady()
		time.Sleep(30 * time.Second)
	case "sleep":
		helperReady()
		time.Sleep(30 * time.Second)
	case "leaderexit":
		spawnGrand(false)
		helperReady()
		os.Exit(0)
	case "pace":
		helperReady()
		time.Sleep(4 * time.Second)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func helperReady() {
	path := os.Getenv("TONGTOU_PROC_READY")
	if path == "" {
		return
	}
	_ = os.WriteFile(path, []byte("1"), 0o644)
}

func spawnGrand(setsid bool) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcJobHelper$", "-test.v=false")
	cmd.Env = setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "sleep")
	cmd.Env = setEnv(cmd.Env, "TONGTOU_PROC_READY", "")
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if setsid {
		cmd.SysProcAttr.Setsid = true
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		os.Exit(3)
	}
	pidfile := os.Getenv("TONGTOU_PROC_PIDFILE")
	if pidfile != "" {
		born := waitCreateTime(cmd.Process.Pid)
		text := strconv.Itoa(cmd.Process.Pid)
		if born != 0 {
			text += " " + strconv.FormatInt(born, 10)
		}
		_ = os.WriteFile(pidfile, []byte(text), 0o644)
	}
}

func launchHelper(t *testing.T, mode string, opt TreeOptions) (*ManagedProcessTree, string) {
	t.Helper()
	dir := t.TempDir()
	pidfile := dir + "/grand.pid"
	ready := dir + "/ready"
	env := setEnv(os.Environ(), "TONGTOU_PROC_HELPER", mode)
	env = setEnv(env, "TONGTOU_PROC_PIDFILE", pidfile)
	env = setEnv(env, "TONGTOU_PROC_READY", ready)
	opt.Env = env
	opt.Dir = dir
	if opt.Grace == 0 && mode != "ignore" {
		opt.Grace = 800 * time.Millisecond
	}
	tree, err := LaunchManagedTree(os.Args[0], []string{"-test.run=^TestProcJobHelper$", "-test.v=false"}, opt)
	if err != nil {
		t.Fatal(err)
	}
	waitFile(t, ready, 8*time.Second)
	captured := tree.Direct().CreateTimeUnixNano
	t.Cleanup(func() {
		_, _ = tree.Shutdown()
		reapPIDFile(pidfile)
		id := tree.Direct()
		if captured != 0 && id.PID > 1 {
			_ = terminatePID(id.PID, captured)
		}
	})
	return tree, pidfile
}

func waitFile(t *testing.T, path string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", path)
}

func pollPIDFile(t *testing.T, path string) int {
	t.Helper()
	waitFile(t, path, 8*time.Second)
	pid, born := readPIDFile(path)
	if pid <= 1 {
		t.Fatalf("pidfile %d", pid)
	}
	if born == 0 {
		t.Fatal("pidfile missing create time")
	}
	return pid
}

func readPIDFile(path string) (int, int64) {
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

func reapPIDFile(path string) {
	pid, born := readPIDFile(path)
	if pid <= 1 || born == 0 {
		return
	}
	_ = terminatePID(pid, born)
}

func waitDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pid %d still alive", pid)
}

func TestProcJobStdinEOFExits(t *testing.T) {
	tree, _ := launchHelper(t, "eof", TreeOptions{Grace: time.Second})
	start := time.Now()
	app, con := tree.Shutdown()
	if time.Since(start) > 2*time.Second {
		t.Fatalf("eof shutdown took %s", time.Since(start))
	}
	if app.Code != reportApp || con.Code != reportConsole {
		t.Fatalf("codes %s %s", app.Code, con.Code)
	}
	if app.Direct[0].Outcome != outcomeExited {
		t.Fatalf("outcome %s", app.Direct[0].Outcome)
	}
	if !app.ZeroOrphansInScope {
		t.Fatalf("scope %+v", app.Direct)
	}
}

func TestProcJobIgnoreTermThenForce(t *testing.T) {
	tree, _ := launchHelper(t, "ignore", TreeOptions{})
	if tree.grace != directChildShutdown {
		t.Fatalf("grace %s", tree.grace)
	}
	start := time.Now()
	app, _ := tree.Shutdown()
	elapsed := time.Since(start)
	if elapsed < 1500*time.Millisecond || elapsed > directChildShutdown+500*time.Millisecond {
		t.Fatalf("elapsed %s outcome %s", elapsed, app.Direct[0].Outcome)
	}
	if app.Direct[0].Outcome != outcomeKilled {
		t.Fatalf("outcome %s", app.Direct[0].Outcome)
	}
	if processAlive(tree.Direct().PID) {
		t.Fatal("leader still alive")
	}
}

func TestProcJobAvailableGroupReapsGrandchild(t *testing.T) {
	tree, pidfile := launchHelper(t, "group", TreeOptions{Grace: 2 * time.Second})
	gpid := pollPIDFile(t, pidfile)
	app, con := tree.Shutdown()
	if app.Mode != modeProcessGroup {
		t.Fatalf("mode %s", app.Mode)
	}
	if app.Diagnostic != "" || con.ExternalConsoleGuaranteed || app.ResourceLimitsEnforced {
		t.Fatalf("app %+v con %+v", app, con)
	}
	if !app.ZeroOrphansInScope {
		t.Fatalf("direct %+v", app.Direct)
	}
	waitDead(t, tree.Direct().PID)
	waitDead(t, gpid)
	if con.AuditResiduals[0].Detail != residualClaimWithdrawn {
		t.Fatal(con.AuditResiduals[0].Detail)
	}
}

func TestProcJobDeniedEscapeAuditsResidual(t *testing.T) {
	tree, pidfile := launchHelper(t, "escape", TreeOptions{DenyJob: true, Grace: time.Second})
	if tree.UserDiagnostic() != JobDeniedDiagnostic {
		t.Fatal(tree.UserDiagnostic())
	}
	gpid := pollPIDFile(t, pidfile)
	app, con := tree.Shutdown()
	if app.Mode != modeFallback || app.Code == con.Code {
		t.Fatalf("mode %s codes %s %s", app.Mode, app.Code, con.Code)
	}
	if app.Diagnostic != JobDeniedDiagnostic || app.ResourceLimitsEnforced || con.ExternalConsoleGuaranteed {
		t.Fatalf("app %+v con %+v", app, con)
	}
	if !hasResidual(app.AuditResiduals, residualUnenumerated, residualNotGuaranteed) {
		t.Fatalf("residuals %+v", app.AuditResiduals)
	}
	if con.AuditResiduals[0].Detail != residualNotGuaranteed {
		t.Fatal(con.AuditResiduals[0].Detail)
	}
	if !app.ZeroOrphansInScope || processAlive(tree.Direct().PID) {
		t.Fatalf("direct %+v alive %v", app.Direct, processAlive(tree.Direct().PID))
	}
	_ = gpid
}

func TestManagedTimeoutSurvivesCleanEOF(t *testing.T) {
	env := setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "eof")
	_, _, _, _, err := RunManagedCommand(os.Args[0], []string{"-test.run=^TestProcJobHelper$", "-test.v=false"}, TreeOptions{
		Env:         env,
		ExecTimeout: 150 * time.Millisecond,
	})
	if err != errWaitTimeout {
		t.Fatalf("timeout swallowed: %v", err)
	}
}

func TestManagedSlowCommandIsNotKilledAtThreeSeconds(t *testing.T) {
	env := setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "pace")
	start := time.Now()
	_, _, app, con, err := RunManagedCommand(os.Args[0], []string{"-test.run=^TestProcJobHelper$", "-test.v=false"}, TreeOptions{Env: env})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("slow command: %v diag %s residuals %s elapsed %s", err, app.Diagnostic, managedFailureText(app, con), elapsed)
	}
	if elapsed < 4*time.Second || elapsed > 8*time.Second {
		t.Fatalf("elapsed %s", elapsed)
	}
	if len(app.Direct) == 0 || app.Direct[0].Outcome != outcomeExited {
		t.Fatalf("outcome %+v", app.Direct)
	}
}

func TestManagedTimeoutKeepsThreeSecondShutdown(t *testing.T) {
	env := setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "ignore")
	opt := TreeOptions{Env: env, ExecTimeout: 300 * time.Millisecond, Grace: directChildShutdown}
	start := time.Now()
	_, _, app, con, err := RunManagedCommand(os.Args[0], []string{"-test.run=^TestProcJobHelper$", "-test.v=false"}, opt)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("timed out command succeeded")
	}
	if elapsed < opt.ExecTimeout+time.Second {
		t.Fatalf("shutdown budget collapsed: %s failure %s", elapsed, managedFailureText(app, con))
	}
	if elapsed > opt.ExecTimeout+directChildShutdown+500*time.Millisecond {
		t.Fatalf("shutdown exceeded grace: %s", elapsed)
	}
	if len(app.Direct) == 0 || app.Direct[0].Outcome != outcomeKilled {
		t.Fatalf("outcome %+v", app.Direct)
	}
	if managedFailureText(app, con) == "" && len(reportResiduals(app, con)) == 0 && app.Diagnostic == "" && con.Diagnostic == "" {
		t.Fatal("teardown report was dropped")
	}
}

func TestProcJobLeaderExitReapsSameGroupGrandchild(t *testing.T) {
	tree, pidfile := launchHelper(t, "leaderexit", TreeOptions{Grace: time.Second})
	gpid := pollPIDFile(t, pidfile)
	_, born := readPIDFile(pidfile)
	tree.rt.NoteRegistered([]ProcIdentity{{PID: gpid, CreateTimeUnixNano: born}})
	app, _ := tree.Shutdown()
	if app.Mode != modeProcessGroup {
		t.Fatalf("mode %s", app.Mode)
	}
	if !app.ZeroOrphansInScope {
		t.Fatalf("direct %+v grands %+v", app.Direct, app.EnumeratedGrandchildren)
	}
	waitDead(t, gpid)
}

func TestProcJobMissingBirthIsNotClean(t *testing.T) {
	tree, _ := launchHelper(t, "sleep", TreeOptions{DenyJob: true, Grace: 300 * time.Millisecond})
	id := tree.Direct()
	real := id.CreateTimeUnixNano
	if real == 0 {
		t.Fatal("missing create time")
	}
	t.Cleanup(func() {
		_ = terminatePID(id.PID, real)
	})
	tree.StampCreateTime(0)
	app, _ := tree.Shutdown()
	if !processAlive(id.PID) {
		t.Fatal("unverified leader was signaled")
	}
	if app.Direct[0].Outcome != outcomeUnknown || app.ZeroOrphansInScope {
		t.Fatalf("outcome %s clean %v", app.Direct[0].Outcome, app.ZeroOrphansInScope)
	}
}

func TestProcJobPIDReuseSkipsKill(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcJobHelper$", "-test.v=false")
	cmd.Env = setEnv(os.Environ(), "TONGTOU_PROC_HELPER", "sleep")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	born := waitCreateTime(cmd.Process.Pid)
	if born == 0 {
		_ = cmd.Process.Kill()
		t.Fatal("no create time")
	}
	t.Cleanup(func() {
		_ = terminatePID(cmd.Process.Pid, born)
		_ = cmd.Wait()
	})
	tree, _ := launchHelper(t, "eof", TreeOptions{DenyJob: true, Grace: time.Second})
	tree.NoteIdentity(ProcIdentity{PID: cmd.Process.Pid, CreateTimeUnixNano: born + 1})
	app, _ := tree.Shutdown()
	if !processAlive(cmd.Process.Pid) {
		t.Fatal("mismatched pid was killed")
	}
	found := false
	for _, d := range app.Direct {
		if d.Identity.PID == cmd.Process.Pid && d.Outcome == outcomeSkippedReuse {
			found = true
		}
	}
	if !found {
		t.Fatalf("direct %+v", app.Direct)
	}
}

func TestProcJobStaleLeaderIdentityIsNotSignaled(t *testing.T) {
	tree, _ := launchHelper(t, "sleep", TreeOptions{DenyJob: true, Grace: 300 * time.Millisecond})
	id := tree.Direct()
	real := id.CreateTimeUnixNano
	if real == 0 {
		t.Fatal("missing create time")
	}
	t.Cleanup(func() {
		_ = terminatePID(id.PID, real)
	})
	tree.StampCreateTime(real + 1)
	app, _ := tree.Shutdown()
	if !processAlive(id.PID) {
		t.Fatal("stale leader was signaled")
	}
	if app.Direct[0].Outcome != outcomeSkippedReuse {
		t.Fatalf("outcome %s", app.Direct[0].Outcome)
	}
}

func TestProcJobDenialHookDowngrades(t *testing.T) {
	SetJobDenialHook(func() bool { return true })
	t.Cleanup(func() { SetJobDenialHook(nil) })
	tree, _ := launchHelper(t, "eof", TreeOptions{Grace: time.Second})
	if tree.UserDiagnostic() != JobDeniedDiagnostic {
		t.Fatal(tree.UserDiagnostic())
	}
	app, con := tree.Shutdown()
	if app.Mode != modeFallback || con.Mode != modeFallback {
		t.Fatalf("%s %s", app.Mode, con.Mode)
	}
}

func TestProcJobShutdownIdempotent(t *testing.T) {
	tree, _ := launchHelper(t, "eof", TreeOptions{Grace: time.Second})
	a1, c1 := tree.Shutdown()
	a2, c2 := tree.Shutdown()
	if a1.Direct[0].Outcome != a2.Direct[0].Outcome || c1.Code != c2.Code || a1.Mode != a2.Mode {
		t.Fatalf("%+v %+v", a1, a2)
	}
}

func hasResidual(list []AuditResidual, kind, detail string) bool {
	for _, r := range list {
		if r.Kind == kind && r.Detail == detail {
			return true
		}
	}
	return false
}

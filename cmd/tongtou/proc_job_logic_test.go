package main

import (
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProcJobMayTerminate(t *testing.T) {
	if mayTerminate(1, 10, 10, true) {
		t.Fatal("pid 1")
	}
	if mayTerminate(0, 10, 10, true) {
		t.Fatal("pid 0")
	}
	if mayTerminate(10, 0, 10, true) {
		t.Fatal("missing expect")
	}
	if mayTerminate(10, 10, 10, false) {
		t.Fatal("unverified")
	}
	if mayTerminate(10, 10, 11, true) {
		t.Fatal("mismatch")
	}
	if !mayTerminate(10, 10, 10, true) {
		t.Fatal("match")
	}
}

func TestProcJobDirectChildShutdownIsThreeSeconds(t *testing.T) {
	if directChildShutdown != 3*time.Second {
		t.Fatalf("grace %s", directChildShutdown)
	}
}

func TestAJobCodesStaySeparate(t *testing.T) {
	if reportApp == reportConsole {
		t.Fatal("codes merged")
	}
	if reportApp != "A-JOB-01" || reportConsole != "A-JOB-02" {
		t.Fatalf("%s %s", reportApp, reportConsole)
	}
	if JobDeniedDiagnostic != "受系统策略限制，已切换为兼容回收方式" {
		t.Fatal(JobDeniedDiagnostic)
	}
	if NativeGitDisabledDiagnostic != "检测到 Git 版本低于 2.54.0，原生 Worktree 功能已禁用（不降级至不安全路径）" {
		t.Fatal(NativeGitDisabledDiagnostic)
	}
}

func TestProcJobExternalConsoleNames(t *testing.T) {
	if !isExternalConsole(`C:\Windows\System32\conhost.exe`) {
		t.Fatal("conhost")
	}
	if !isExternalConsole(`/opt/OpenConsole.exe`) {
		t.Fatal("openconsole")
	}
	if isExternalConsole("tongtou") || isExternalConsole("conhost") {
		t.Fatal("false positive")
	}
}

func TestWorktreeParseGitVersion(t *testing.T) {
	cases := []struct {
		line string
		ok   bool
		maj  int
		min  int
		pat  int
		pass bool
	}{
		{"git version 2.54.0", true, 2, 54, 0, true},
		{"git version 2.54.0.windows.1", true, 2, 54, 0, true},
		{"git version 2.54.0.vfs.0.0", true, 2, 54, 0, true},
		{"git version 2.54.1 (Apple Git-155)", true, 2, 54, 1, true},
		{"git version 2.54", false, 0, 0, 0, false},
		{"git version 2.53.9", true, 2, 53, 9, false},
		{"git version 2.50.1 (Apple Git-155)", true, 2, 50, 1, false},
		{"git version 3.0.0", true, 3, 0, 0, true},
		{"git version 1.9", false, 0, 0, 0, false},
		{"git version 2.54.0-rc0", false, 0, 0, 0, false},
		{"git version 2.54.0.rc1", false, 0, 0, 0, false},
		{"git version 2.54.invalid", false, 0, 0, 0, false},
		{"git version 2.54.0-beta1", false, 0, 0, 0, false},
		{"not a version", false, 0, 0, 0, false},
	}
	for _, tc := range cases {
		v, ok := ParseGitVersion(tc.line)
		if ok != tc.ok {
			t.Fatalf("%q ok %v", tc.line, ok)
		}
		if !ok {
			continue
		}
		if v.Major != tc.maj || v.Minor != tc.min || v.Patch != tc.pat {
			t.Fatalf("%q parsed %+v", tc.line, v)
		}
		if gitVersionAtLeast(v, 2, 54, 0) != tc.pass {
			t.Fatalf("%q pass %v", tc.line, tc.pass)
		}
	}
}

func TestWorktreeFeatureEnabledSplitsEvidence(t *testing.T) {
	if nativeFeatureEnabled("windows", true) || nativeFeatureEnabled("darwin", false) {
		t.Fatal("feature gate")
	}
	if !nativeFeatureEnabled("darwin", true) || !nativeFeatureEnabled("linux", true) {
		t.Fatal("unix feature")
	}
}

func TestLinuxStatField22(t *testing.T) {
	stat := []byte("7 (we)ird) S 42 1 1 0 -1 0 0 0 0 0 0 0 0 20 0 1 0 0 99")
	ppid, ok := linuxPPIDFromStat(stat)
	if !ok || ppid != 42 {
		t.Fatalf("ppid %d %v", ppid, ok)
	}
	ticks, ok := linuxStartTicks(stat)
	if !ok || ticks != 99 {
		t.Fatalf("ticks %d %v", ticks, ok)
	}
	_, pgrp, start, ppidOK, ticksOK := linuxIDsFromStat(stat)
	if !ppidOK || !ticksOK || pgrp != 1 || start != 99 {
		t.Fatalf("identity ppidOK %v pgrp %d start %d ticksOK %v", ppidOK, pgrp, start, ticksOK)
	}
	if _, ok := linuxStartTicks([]byte("1 (short) S 1")); ok {
		t.Fatal("short stat")
	}
}

func TestMemberBirthMustFollowLeader(t *testing.T) {
	known := []ProcIdentity{{PID: 20, CreateTimeUnixNano: 12}}
	older := childProc{PID: 20, PPID: 10, Born: 5, BornOK: true}
	if memberMatchesSnapshot(older, 10, 9, known, nil) {
		t.Fatal("birth before leader")
	}
	child := childProc{PID: 20, PPID: 10, Born: 12, BornOK: true}
	if !memberMatchesSnapshot(child, 10, 9, known, nil) {
		t.Fatal("registered direct child")
	}
	unreg := childProc{PID: 21, PPID: 10, Born: 12, BornOK: true}
	if memberMatchesSnapshot(unreg, 10, 9, known, nil) {
		t.Fatal("unregistered direct child")
	}
	reparented := childProc{PID: 21, PPID: 1, Born: 12, BornOK: true}
	if memberMatchesSnapshot(reparented, 10, 9, known, nil) {
		t.Fatal("reparented without snapshot")
	}
}

func TestMemberReusedPGIDRefusesUnregisteredInit(t *testing.T) {
	known := []ProcIdentity{{PID: 20, CreateTimeUnixNano: 120}}
	live := map[int]childProc{
		20: {PID: 20, PPID: 1, Born: 120, BornOK: true},
		30: {PID: 30, PPID: 1, Born: 200, BornOK: true},
		31: {PID: 31, PPID: 20, Born: 180, BornOK: true},
	}
	if memberMatchesSnapshot(live[30], 10, 100, known, live) {
		t.Fatal("unregistered init child in reused pgid")
	}
	if !memberMatchesSnapshot(live[20], 10, 100, known, live) {
		t.Fatal("registered member")
	}
	if !memberMatchesSnapshot(live[31], 10, 100, known, live) {
		t.Fatal("chain from registered parent")
	}
	orphan := map[int]childProc{
		40: {PID: 40, PPID: 1, Born: 150, BornOK: true},
		41: {PID: 41, PPID: 40, Born: 160, BornOK: true},
	}
	if memberMatchesSnapshot(orphan[40], 10, 100, known, orphan) || memberMatchesSnapshot(orphan[41], 10, 100, known, orphan) {
		t.Fatal("unregistered parent lineage")
	}
}

type blockingWriter struct {
	release <-chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(p), nil
}

func TestManagedDrainStuckWriterReturnsIncomplete(t *testing.T) {
	if drainWithin(time.Second, func() {}, nil) {
		t.Fatal("fast wait was cut")
	}
	release := make(chan struct{})
	defer close(release)
	blocker := &blockingWriter{release: release, entered: make(chan struct{})}
	var buf lockedBuffer
	stop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stop:
				_ = buf.String()
				return
			default:
				_ = buf.String()
			}
		}
	}()
	limit := 150 * time.Millisecond
	start := time.Now()
	cut := drainWithin(limit, func() {
		_, _ = buf.Write([]byte("partial"))
		_, _ = io.Copy(blocker, strings.NewReader("stuck-output"))
	}, nil)
	elapsed := time.Since(start)
	close(stop)
	readers.Wait()
	if !cut {
		t.Fatal("stuck writer was waited out")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("drain blocked %s", elapsed)
	}
	failures := appendOutputCut(nil, cut)
	if len(failures) != 1 || failures[0].Kind != residualIncompleteOutput || failures[0].Detail != residualNotGuaranteed {
		t.Fatalf("residual %+v", failures)
	}
	select {
	case <-blocker.entered:
	case <-time.After(time.Second):
		t.Fatal("writer was not entered")
	}
}

func TestSplitEnumeratedKeepsSnapshotBirth(t *testing.T) {
	grand, _ := splitEnumerated(10, []childProc{{PID: 20, Image: "child", Born: 42, BornOK: true}})
	if len(grand) != 1 || grand[0].CreateTimeUnixNano != 42 {
		t.Fatalf("%+v", grand)
	}
	grand, _ = splitEnumerated(10, []childProc{{PID: 21, Image: "child"}})
	if len(grand) != 1 || grand[0].CreateTimeUnixNano != 0 {
		t.Fatalf("fresh stamp %+v", grand)
	}
}

func TestGracefulBudgetReservesForceWindow(t *testing.T) {
	if gracefulBudget(3*time.Second) != 2*time.Second {
		t.Fatalf("budget %s", gracefulBudget(3*time.Second))
	}
	if scopeClean(nil) || scopeClean([]directOutcome{{Outcome: outcomeUnknown}}) || scopeClean([]directOutcome{{Outcome: outcomeAlive}}) {
		t.Fatal("unclean scope accepted")
	}
	if !scopeClean([]directOutcome{{Outcome: outcomeSkippedReuse}}) {
		t.Fatal("verified reuse")
	}
}

func TestWorktreeLongpathsPrefix(t *testing.T) {
	got := managedWorktreeGitPrefix("windows")
	if len(got) != 2 || got[0] != "-c" || got[1] != "core.longpaths=true" {
		t.Fatalf("windows prefix %q", got)
	}
	if managedWorktreeGitPrefix("linux") != nil || managedWorktreeGitPrefix("darwin") != nil {
		t.Fatal("non-windows prefix")
	}
}

func TestWorktreeNativeSourceForbidsUnsafeCleanup(t *testing.T) {
	b, err := os.ReadFile("worktree_native.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "worktree remove") || strings.Contains(string(b), `"remove"`) {
		t.Fatal("native git file contains a forbidden cleanup token")
	}
}

func TestWorktreeRestartManagerSourceIsDiagnosticOnly(t *testing.T) {
	b, err := os.ReadFile("worktree_rm_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "RmShutdown") {
		t.Fatal("restart manager file names a destructive entrypoint")
	}
	text := string(b)
	for _, needle := range []string{"RmStartSession", "RmRegisterResources", "RmGetList", "RmEndSession"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("missing %s", needle)
		}
	}
	if !strings.Contains(text, "unsafe.Sizeof(rmProcessInfo{}) == 668") {
		t.Fatal("missing size gate")
	}
}

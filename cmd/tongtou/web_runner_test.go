package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	runnerRun      = "/api/v1/tests/run"
	runnerKill     = "/api/v1/processes/kill"
	runnerEvidence = "/api/v1/tests/evidence"
	runnerList     = "/api/v1/processes"
)

type runnerFixture struct {
	wtFixture
	handler http.Handler
}

type runnerReply struct {
	Process   managedProcess
	Processes []managedProcess
	Running   int  `json:"running_count"`
	Disabled  bool `json:"privileged_disabled"`
	Env       bool `json:"privileged_disabled_env"`
	Evidence  []localTestEvidence
	Presets   []struct {
		Preset      string
		Command     string `json:"command_summary"`
		Recommended bool
	}
}

func newRunnerFixture(t *testing.T, mode string) runnerFixture {
	wt := newWTFixture(t)
	f := runnerFixture{wt, wt.app.handler()}
	f.app.runner.command = func(ctx context.Context, bin string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWebRunnerHelper$")
		cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0", "TONGTOU_TEST_RUNNER="+mode,
			"TONGTOU_TEST_ARGV="+strings.Join(append([]string{bin}, args...), " "))
		return cmd
	}
	t.Cleanup(f.app.runner.shutdown)
	return f
}

// Use a real OS child even for deterministic test output and mutations.
func TestWebRunnerHelper(t *testing.T) {
	if len(os.Args) != 2 || os.Args[1] != "-test.run=^TestWebRunnerHelper$" {
		return
	}
	switch os.Getenv("TONGTOU_TEST_RUNNER") {
	case "print":
		fmt.Fprint(os.Stdout, passTestEvents)
		fmt.Fprintln(os.Stdout, "discard-prefix", strings.Repeat("row\n", 5000))
		fmt.Fprintln(os.Stdout, "argv", os.Getenv("TONGTOU_TEST_ARGV"))
		fmt.Fprintln(os.Stderr, "stderr password=runner-fixture-value")
	case "dirty":
		hunkTestWrite(t, ".", "notes.txt", "modified by test\n")
	case "head":
		wtCommit(t, ".")
	case "fail":
		os.Exit(7)
	case "sleep":
		time.Sleep(time.Minute)
	case "group":
		child := exec.Command(os.Args[0], "-test.run=^TestWebRunnerHelper$")
		child.Env = append(os.Environ(), "TONGTOU_TEST_RUNNER=sleep")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		hunkTestWrite(t, ".", "child.pid", strconv.Itoa(child.Process.Pid))
		if err := child.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func (f runnerFixture) send(req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

func (f runnerFixture) callRunner(t *testing.T, route string, body any, code int) runnerReply {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	w := f.send(f.request(t, method, route, body))
	briefStatus(t, w, code)
	var reply runnerReply
	if code < 400 {
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatalf("%s: %v: %s", route, err, w.Body.String())
		}
	}
	if code == 202 || route == runnerList {
		m := f.app.runner
		m.mu.Lock()
		restorePID := func(p *managedProcess) {
			if internal := m.active[p.ID]; internal != nil {
				if p.Worktree != wtDisplayID(internal.Worktree) {
					t.Error("expected opaque worktree identifier")
				}
				p.PID, p.PGID, p.Worktree = internal.PID, internal.PGID, internal.Worktree
			}
		}
		restorePID(&reply.Process)
		for i := range reply.Processes {
			restorePID(&reply.Processes[i])
		}
		m.mu.Unlock()
	}
	return reply
}

func runPreset(name string) map[string]any {
	return map[string]any{"confirmed": true, "preset": name}
}

func (f runnerFixture) finished(t *testing.T, id, state string) managedProcess {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		for _, p := range f.callRunner(t, runnerList, nil, 200).Processes {
			if p.ID != id || p.State == "running" || p.EvidencePending {
				continue
			}
			if p.State != state || p.EvidenceID == "" {
				t.Fatalf("expected %s with evidence, got %+v", state, p)
			}
			return p
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("process %s did not finish", id)
	return managedProcess{}
}

func runnerSnapshot(t *testing.T, dir string) (string, string) {
	head := hunkTestGit(t, dir, "rev-parse", "--verify", "HEAD")
	status := hunkTestGit(t, dir, "status", "--porcelain=v1", "-z")
	diff := hunkTestGit(t, dir, "diff", "--no-ext-diff", "--binary", "HEAD")
	return strings.TrimSpace(string(head)), fmt.Sprintf("%x", sha256.Sum256(append(status, diff...)))
}

func TestWebRunnerEvidence(t *testing.T) {
	f := newRunnerFixture(t, "print")
	hunkTestWrite(t, f.repo, "go.mod", "module example.test/runner\n")
	hunkTestWrite(t, f.repo, "notes.txt", "pending change\n")
	head, diff := runnerSnapshot(t, f.repo)
	p := f.callRunner(t, runnerRun, runPreset("go_test"), 202).Process
	done := f.finished(t, p.ID, "passed")
	result := f.callRunner(t, runnerEvidence, nil, 200)
	if len(result.Evidence) != 1 {
		t.Fatalf("evidence count %d", len(result.Evidence))
	}
	ev := result.Evidence[0]
	if ev.EvidenceClass != "local_test_execution" || !ev.SeparateFromModelOpinions || ev.ID != done.EvidenceID ||
		ev.Preset != "go_test" || ev.ExitCode != 0 || !ev.Passed || ev.DurationMS < 0 ||
		ev.HeadSHA != head || ev.PostHeadSHA != head || ev.DiffSHA256 != diff || ev.PostDiffSHA256 != diff || !ev.TreeUnchanged {
		t.Fatalf("invalid evidence for %s at %s", p.ID, head)
	}
	if len(ev.OutputTail) > 16<<10 || strings.Contains(ev.OutputTail, "discard-prefix") ||
		!strings.Contains(ev.OutputTail, "argv go test -json -count=1 ./...") || !strings.Contains(ev.OutputTail, "stderr") ||
		strings.Contains(ev.OutputTail, "runner-fixture-value") || redact.VerifyCleanFinalBytes([]byte(ev.OutputTail)) != nil {
		t.Fatal("missing, excessive or unsanitized tail")
	}
	f.checkRunnerSeal(t, ev)
}

func (f runnerFixture) checkRunnerSeal(t *testing.T, ev localTestEvidence) {
	path := filepath.Join(f.app.state.dir, "test-evidence", ev.ID+".json")
	raw, err := os.ReadFile(path)
	want, _ := json.Marshal(ev)
	if err != nil || !bytes.Equal(bytes.TrimSpace(raw), want) || redact.VerifyCleanFinalBytes(raw) != nil {
		t.Fatalf("invalid persisted evidence: %v", err)
	}
	got := ev.SealedSHA16
	ev.SealedSHA16 = ""
	body, _ := json.Marshal(ev)
	_, digest, err := seal.SealBytes(body, path)
	if err != nil || len(got) != 16 || digest.SHA256_16 != got {
		t.Fatalf("invalid seal: %v", err)
	}
	reload := func() []localTestEvidence {
		app := makeBriefTestApp(t)
		app.state = f.app.state
		app.studio = newStudioState(f.repo, app.state.dir)
		app.worktree = f.repo
		fresh := runnerFixture{wtFixture: wtFixture{app: app, repo: f.repo}, handler: app.handler()}
		return fresh.callRunner(t, "/api/tests/evidence", nil, 200).Evidence
	}
	if got := reload(); len(got) != 1 || got[0].ID != ev.ID {
		t.Fatal("missing after restart")
	}
	ev.SealedSHA16 = got
	ev.ExitCode = 19
	altered, _ := json.Marshal(ev)
	if err := os.WriteFile(path, altered, 0600); err != nil {
		t.Fatal(err)
	}
	if len(reload()) != 0 {
		t.Fatal("tampered result survived reload")
	}
}

func TestWebRunnerPresetDetection(t *testing.T) {
	f := newRunnerFixture(t, "print")
	hunkTestWrite(t, f.repo, "go.mod", "module example.test/runner\n")
	want := map[string]string{
		"go_test": "go test -json -count=1 ./...", "go_test_race": "go test -race -json -count=1 ./...", "go_vet": "go vet ./...",
		"npm_test": "npm test", "pytest": "pytest -q", "cargo_test": "cargo test",
	}
	for _, item := range f.callRunner(t, runnerEvidence, nil, 200).Presets {
		if want[item.Preset] == "" || item.Command != want[item.Preset] || item.Recommended != strings.HasPrefix(item.Preset, "go_") {
			t.Fatalf("unexpected preset %+v", item)
		}
		delete(want, item.Preset)
	}
	if len(want) != 0 {
		t.Fatalf("missing %v", want)
	}
}

func TestWebRunnerChangedTreeAndFailure(t *testing.T) {
	for _, tc := range []struct {
		mode, state string
		code        int
	}{{"dirty", "passed", 0}, {"head", "passed", 0}, {"fail", "failed", 7}} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newRunnerFixture(t, tc.mode)
			head, diff := runnerSnapshot(t, f.repo)
			p := f.callRunner(t, "/api/tests/run", runPreset("pytest"), 202).Process
			f.finished(t, p.ID, tc.state)
			postHead, postDiff := runnerSnapshot(t, f.repo)
			if (head != postHead) != (tc.mode == "head") || (diff != postDiff) != (tc.mode == "dirty") {
				t.Fatal("fixture changed unexpected part of Git snapshot")
			}
			ev := f.callRunner(t, runnerEvidence, nil, 200).Evidence[0]
			if ev.HeadSHA != head || ev.PostHeadSHA != postHead || ev.DiffSHA256 != diff || ev.PostDiffSHA256 != postDiff ||
				ev.TreeUnchanged != (tc.mode == "fail") || ev.ExitCode != tc.code || (tc.code != 0 && ev.Passed) {
				t.Fatalf("inaccurate result: %+v", ev)
			}
		})
	}
}

func TestWebRunnerGuards(t *testing.T) {
	f := newRunnerFixture(t, "fail")
	for _, route := range []string{runnerRun, runnerKill} {
		for _, tc := range []struct {
			code int
			edit func(*http.Request)
		}{
			{401, func(r *http.Request) { r.Header.Del("X-Tongtou-CSRF") }},
			{403, func(r *http.Request) { r.Host = "127.0.0.1:1" }},
			{403, func(r *http.Request) { r.Header.Set("Origin", "http://localhost:17788") }},
			{403, func(r *http.Request) { r.Header.Del("Origin") }},
			{415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		} {
			req := f.request(t, "POST", route, runPreset("go_vet"))
			tc.edit(req)
			briefStatus(t, f.send(req), tc.code)
		}
	}
	for _, bad := range []string{"sh -c id", "rm -rf", "go_test -v", "go_test\n"} {
		f.callRunner(t, runnerRun, runPreset(bad), 400)
	}
	dup := json.RawMessage(`{"preset":"go_test","confirmed":false,"confirmed":true}`)
	f.callRunner(t, runnerRun, dup, 400)
	f.expectReject(t, map[string]any{"preset": "go_test", "confirmed": false}, 400, "confirmation_required")
	f.expectReject(t, map[string]any{"preset": "go_test"}, 400, "confirmation_required")
	for _, key := range []string{"args", "command", "flags", "screen_text"} {
		body := runPreset("go_test")
		body[key] = "-v"
		f.callRunner(t, runnerRun, body, 400)
	}
	body := runPreset("go_test")
	body["timeout_seconds"] = 301
	f.callRunner(t, runnerRun, body, 400)
	f.callRunner(t, runnerKill, map[string]any{"id": "other", "all": true}, 400)
	other := hunkTestRepo(t, "unrelated")
	f.callRunner(t, runnerRun+"?worktree="+url.QueryEscape(other), runPreset("go_test"), 409)
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "1")
	f.expectReject(t, runPreset("go_test"), 403, "privileged_disabled")
	if list := f.callRunner(t, "/api/processes", nil, 200); !list.Env || !list.Disabled || len(list.Processes) != 0 {
		t.Fatalf("unexpected process status: %+v", list)
	}
}

func (f runnerFixture) expectReject(t *testing.T, body any, code int, reason string) {
	w := f.send(f.request(t, "POST", runnerRun, body))
	briefStatus(t, w, code)
	var data struct{ Error string }
	if json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Error != reason {
		t.Fatalf("want %s, got %s", reason, w.Body.String())
	}
}

func TestWebRunnerConcurrentStartAndKill(t *testing.T) {
	f := newRunnerFixture(t, "sleep")
	var wg sync.WaitGroup
	responses := make([]*httptest.ResponseRecorder, 8)
	for i := range responses {
		req := f.request(t, "POST", runnerRun, runPreset("go_test_race"))
		wg.Go(func() { responses[i] = f.send(req) })
	}
	wg.Wait()
	started := 0
	for _, w := range responses {
		if w.Code == 202 {
			started++
		} else if w.Code != 409 || !strings.Contains(w.Body.String(), "test_already_running") {
			t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
		}
	}
	list := f.callRunner(t, runnerList, nil, 200)
	if started != 1 || list.Running != 1 || len(list.Processes) != 1 {
		t.Fatalf("starts %d list %+v", started, list)
	}
	p := list.Processes[0]
	if p.Kind != "test_evidence" || p.State != "running" || p.PID <= 0 || p.Worktree != f.repo ||
		p.CommandSummary != "go test -race -json -count=1 ./..." || p.StartedAt.IsZero() {
		t.Fatalf("invalid process: %+v", p)
	}
	foreign := newRunnerFixture(t, "fail")
	byID := map[string]string{"id": p.ID}
	foreign.callRunner(t, runnerKill, byID, 404)
	f.callRunner(t, runnerKill, map[string]string{"id": strconv.Itoa(p.PID)}, 404)
	f.expectReject(t, runPreset("go_vet"), 409, "test_already_running")
	f.callRunner(t, "/api/processes/kill", byID, 202)
	f.assertStopped(t, p, "user_kill")
	f.callRunner(t, runnerKill, byID, 200)
	next := f.callRunner(t, runnerRun, runPreset("npm_test"), 202).Process
	f.callRunner(t, runnerKill, map[string]bool{"all": true}, 202)
	f.assertStopped(t, next, "user_kill_all")
	if list := f.callRunner(t, runnerList, nil, 200); list.Running != 0 || list.Disabled {
		t.Fatal("process-only stop should leave privileges enabled")
	}
}

func requireRunnerExit(t *testing.T, pid int) {
	if runtime.GOOS == "windows" {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Release()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		err = proc.Signal(syscall.Signal(0))
		if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("PID %d not reaped: %v", pid, err)
}

func (f runnerFixture) assertStopped(t *testing.T, p managedProcess, reason string) {
	state := "killed"
	if reason == "timeout" {
		state = "timed_out"
	}
	done := f.finished(t, p.ID, state)
	if done.KillReason != reason || done.EndedAt.Before(done.StartedAt) || done.ExitCode == 0 {
		t.Fatalf("unexpected stop: %+v", done)
	}
	requireRunnerExit(t, p.PID)
}

func TestWebRunnerTimeout(t *testing.T) {
	f := newRunnerFixture(t, "sleep")
	body := runPreset("cargo_test")
	body["timeout_seconds"] = 1
	p := f.callRunner(t, runnerRun, body, 202).Process
	f.assertStopped(t, p, "timeout")
	if f.callRunner(t, runnerEvidence, nil, 200).Evidence[0].Passed {
		t.Fatal("timeout reported as pass")
	}
}

func TestWebRunnerAssets(t *testing.T) {
	f := newRunnerFixture(t, "print")
	for path, marker := range map[string]string{"/": "process-bar", "/process_bar.js?v=" + Version: "initProcessBar", "/app.js": "./process_bar.js", "/app.css": ".test-ev-badge"} {
		w := webRequest(f.app, path, nil)
		briefStatus(t, w, 200)
		if !strings.Contains(w.Body.String(), marker) {
			t.Errorf("missing %s", marker)
		}
	}
}

func TestWebRunnerBindings(t *testing.T) {
	f := newRunnerFixture(t, "print")
	path := f.create(t, "old")
	if err := os.Rename(path, filepath.Join(filepath.Dir(f.repo), "moved")); err != nil {
		t.Fatal(err)
	}
	hunkTestGit(t, filepath.Dir(f.repo), "init", "-q", path)
	wtCommit(t, path)
	f.callRunner(t, runnerRun+"?worktree="+url.QueryEscape(path), runPreset("go_test"), 409)
	other := hunkTestRepo(t, "tab")
	f.callRunner(t, "/api/v1/workspace", map[string]any{"path": other, "tab_only": true}, 200)
	f.callRunner(t, runnerEvidence+"?worktree="+url.QueryEscape(other), nil, 200)
	var out testOutput
	out.Write([]byte("-----BE"))
	out.Write([]byte("GIN PRIVATE KEY-----" + strings.Repeat("x", testTailLimit) + "\nprivate-material"))
	if strings.Contains(out.clean(), "private-material") {
		t.Fatal("truncated PEM")
	}
}

func runnerChildPID(t *testing.T, p managedProcess) int {
	if p.PID <= 0 || p.PGID != p.PID {
		t.Fatalf("missing group: %+v", p)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		data, _ := os.ReadFile(filepath.Join(p.Worktree, "child.pid"))
		if pid, err := strconv.Atoi(string(data)); err == nil && pid > 0 {
			return pid
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("no child for %s", p.ID)
	return 0
}

func TestWebRunnerPrivilegedStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix process groups")
	}
	f := newRunnerFixture(t, "group")
	query := "?worktree=" + url.QueryEscape(f.create(t, "parallel"))
	a := f.callRunner(t, runnerRun, runPreset("go_test"), 202).Process
	b := f.callRunner(t, runnerRun+query, runPreset("go_vet"), 202).Process
	childA, childB := runnerChildPID(t, a), runnerChildPID(t, b)
	if f.callRunner(t, runnerList, nil, 200).Running != 2 {
		t.Fatal("expected two running groups")
	}
	f.callRunner(t, "/api/v1/autonomous/kill-all", map[string]any{}, 200)
	f.expectReject(t, runPreset("go_test"), 403, "privileged_disabled")
	for _, p := range []managedProcess{a, b} {
		f.assertStopped(t, p, "kill_all_privileged")
	}
	requireRunnerExit(t, childA)
	requireRunnerExit(t, childB)
	if list := f.callRunner(t, runnerList, nil, 200); list.Running != 0 || !list.Disabled || list.Env {
		t.Fatalf("unexpected process list: %+v", list)
	}
	for _, tc := range []struct{ query, preset string }{{"", "go_test"}, {query, "go_vet"}} {
		ev := f.callRunner(t, runnerEvidence+tc.query, nil, 200).Evidence
		if len(ev) != 1 || ev[0].Preset != tc.preset || ev[0].Passed || ev[0].State != "killed" {
			t.Fatalf("unexpected worktree evidence: %+v", ev)
		}
	}
}

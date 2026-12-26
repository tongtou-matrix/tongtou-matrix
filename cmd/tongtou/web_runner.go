package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"time"
)

type managedProcess struct {
	progressView
	RunID           string    `json:"run_id,omitempty"`
	ExecID          string    `json:"exec_id,omitempty"`
	Role            string    `json:"role,omitempty"`
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	Worktree        string    `json:"worktree"`
	Preset          string    `json:"preset"`
	CommandSummary  string    `json:"command_summary"`
	PID             int       `json:"-"`
	PGID            int       `json:"-"`
	State           string    `json:"state"`
	ExitCode        int       `json:"exit_code"`
	StartedAt       time.Time `json:"started_at"`
	EndedAt         time.Time `json:"ended_at,omitzero"`
	KillReason      string    `json:"kill_reason,omitempty"`
	EvidenceID      string    `json:"evidence_id,omitempty"`
	EvidenceError   string    `json:"evidence_error,omitempty"`
	EvidencePending bool      `json:"evidence_pending,omitempty"`
}

type managedProcessRegistry struct {
	mu       sync.Mutex
	controls *controlHub
	tabs     []runnerTab
	active   map[string]*managedProcess
	recent   []localTestEvidence
	command  func(context.Context, string, ...string) *exec.Cmd
}

func (a *webApp) ensureRunnerInit() {
	a.runnerOnce.Do(func() {
		if a.runner == nil {
			a.runner = &managedProcessRegistry{}
		}
		if a.runner.active == nil {
			a.runner.active = make(map[string]*managedProcess)
		}
		a.runner.controls = &a.controls
	})
}

func (a *webApp) registerRunner(mux webRoutes) {
	a.ensureRunnerInit()
	for _, prefix := range []string{"/api/v1/", "/api/"} {
		mux.HandleFunc("GET "+prefix+"processes", a.serveProcesses)
		mux.HandleFunc("POST "+prefix+"processes/kill", a.serveProcessKill)
		mux.HandleFunc("GET "+prefix+"tests/evidence", a.serveTestEvidence)
		mux.HandleFunc("POST "+prefix+"tests/run", a.serveTestRun)
	}
}

func (m *managedProcessRegistry) shutdown() { m.controls.shutdown() }

type localTestRun struct {
	entry      *execution
	group      *ownedGroup
	cancel     context.CancelFunc
	proc       managedProcess
	pre        testTree
	timeout    time.Duration
	generation uint64
	cmd        *exec.Cmd
	ctx        context.Context
	output     testOutput
	drained    chan error
	reader     *os.File
	argv       []string
	root       os.FileInfo
	workspace  string
}

// Share the studio write lease with worktree removal, revert and model
// writes. The lease spans both snapshots and publication of the result.
func (a *webApp) startTest(w http.ResponseWriter, r *http.Request, run *localTestRun) {
	p := &run.proc
	p.ID = rand.Text()
	run.workspace = a.studio.getWorkspace()
	root, err := os.Stat(p.Worktree)
	if err != nil {
		worktreeError(w, 409, "worktree_unavailable")
		return
	}
	run.root = root
	if !a.studio.tryAcquireWorktreeWrite(p.Worktree, p.ID) {
		worktreeError(w, 409, "test_already_running")
		return
	}
	p.StartedAt = time.Now().UTC()
	p.State, p.ExitCode = "running", -1
	run.ctx, run.cancel = context.WithTimeout(executionContext(r.Context()), run.timeout)
	run.ctx = a.controls.register(run.ctx, *p, run.cancel)
	run.entry = currentExecution(run.ctx)
	if run.entry == nil {
		a.studio.releaseWorktreeWrite(p.Worktree, p.ID)
		worktreeError(w, 409, "test_cancelled")
		return
	}
	a.controls.mu.Lock()
	run.entry.holdsWriteLock = true
	a.controls.mu.Unlock()
	launched := false
	defer func() {
		if !launched {
			a.studio.releaseWorktreeWrite(p.Worktree, p.ID)
			run.abortPreparation()
		}
	}()
	stop := context.AfterFunc(r.Context(), run.cancel)
	pre, err := snapshotTestTree(run.ctx, p.Worktree)
	stop()
	if err != nil {
		worktreeError(w, 409, "snapshot_failed")
		return
	}
	if current := a.testWorktree(w, r); current != p.Worktree {
		if current != "" {
			worktreeError(w, 409, "worktree_unavailable")
		}
		return
	}
	run.pre = pre
	initial, err := a.launchTest(r, run)
	if err != nil {
		if errors.Is(err, errRunnerBinding) {
			worktreeError(w, 409, "worktree_unavailable")
		} else if errors.Is(err, errPrivilegedDisabled) {
			worktreeError(w, 403, "privileged_disabled")
		} else {
			worktreeError(w, 500, "test_start_failed")
		}
		return
	}
	launched = true
	initial.Worktree = wtDisplayID(initial.Worktree)
	writeJSONStatus(w, 202, map[string]any{"process": initial})
}

// Serialize the last permission check and Start with the same file lock
// used to persist kill-all. A stop followed by re-enable invalidates any
// request still taking its pre-run snapshot.
func (a *webApp) launchTest(request *http.Request, run *localTestRun) (managedProcess, error) {
	path, err := autonomousPrefPath(a.autonomousStateDir())
	if err != nil {
		return managedProcess{}, err
	}
	unlock, err := lockAutonomousStore(path)
	if err != nil {
		return managedProcess{}, err
	}
	defer unlock()
	store, err := readAutonomousLocked(path)
	if err != nil || store.PrivilegedDisabled || isPrivilegedDisabledEnv() || store.StopGeneration != run.generation {
		return managedProcess{}, errPrivilegedDisabled
	}
	s := a.studio
	s.mu.RLock()
	defer s.mu.RUnlock()
	dir := run.proc.Worktree
	now, err := os.Stat(dir)
	if err != nil || !os.SameFile(now, run.root) || !realWorktreeDir(dir) || s.workspace != run.workspace {
		return managedProcess{}, errRunnerBinding
	}
	if request.URL.Query().Get("thread_id") != "" || request.URL.Query().Get("worktree") == "" {
		if current, _, err := s.studioBoundWorktreeLocked(request); err != nil || current != dir {
			return managedProcess{}, errRunnerBinding
		}
	}
	m := a.runner
	if request.Context().Err() != nil || run.ctx.Err() != nil {
		return managedProcess{}, errPrivilegedDisabled
	}
	if err := m.launch(run); err != nil {
		return managedProcess{}, err
	}
	m.mu.Lock()
	m.active[run.proc.ID] = &run.proc
	m.mu.Unlock()
	initial := run.proc
	a.controls.mu.Lock()
	initial.progressView = run.entry.viewLocked(time.Now()).progressView
	a.controls.mu.Unlock()
	go a.waitTest(run)
	return initial, nil
}

func (m *managedProcessRegistry) launch(run *localTestRun) error {
	p := &run.proc
	rd, wr, err := os.Pipe()
	if err != nil {
		return err
	}
	defer wr.Close()

	args := run.argv
	var cmd *exec.Cmd
	if m.command != nil {
		cmd = m.command(run.ctx, args[0], args[1:]...)
	} else {
		cmd = exec.Command(args[0], args[1:]...)
	}
	cmd.Dir = p.Worktree
	if cmd.Env == nil {
		cmd.Env = testCommandEnv()
	}
	cmd.Stdout, cmd.Stderr = wr, wr
	run.group, err = startOwned(run.ctx, cmd)
	if err != nil {
		rd.Close()
		return err
	}
	p.PID = cmd.Process.Pid
	if runtime.GOOS != "windows" && cmd.SysProcAttr != nil {
		p.PGID = p.PID
	}
	run.cmd, run.reader, run.drained = cmd, rd, make(chan error, 1)
	go func() {
		defer rd.Close()
		lines := &progressLines{p: &run.entry.track, goTest: p.Preset == "go_test" || p.Preset == "go_test_race"}
		_, err := io.Copy(io.MultiWriter(&run.output, lines), rd)
		lines.flush(time.Now())
		run.drained <- err
	}()
	return nil
}

func testCommandEnv() []string {
	env := []string{"NO_COLOR=1", "TERM=dumb"}
	for _, key := range []string{"PATH", "HOME", "USER", "LANG", "TMPDIR", "TMP", "TEMP", "SystemRoot",
		"USERPROFILE", "LOCALAPPDATA", "APPDATA", "PATHEXT", "GOPATH", "GOCACHE", "GOMODCACHE", "GOPROXY",
		"GOROOT", "VIRTUAL_ENV", "CARGO_HOME", "RUSTUP_HOME"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func (run *localTestRun) abortPreparation() {
	e := run.entry
	e.hub.mu.Lock()
	e.holdsWriteLock = false
	e.proc.EndedAt = time.Now().UTC()
	e.proc.State = "failed"
	if e.stopping || run.ctx.Err() == context.Canceled {
		e.stopping = true
		e.proc.State = "killed"
	}
	e.proc.EvidenceError = "test_not_started"
	e.finishLocked()
	e.hub.mu.Unlock()
	run.cancel()
}

func (a *webApp) waitTest(run *localTestRun) {
	err, confirmed := run.group.wait(run.ctx, run.cmd)
	e := run.entry
	e.hub.mu.Lock()
	p := &run.proc
	p.EndedAt = time.Now().UTC()
	p.ExitCode = run.cmd.ProcessState.ExitCode()
	p.State = "passed"
	switch {
	case e.stopping || run.ctx.Err() == context.Canceled:
		p.State, p.KillReason = "killed", e.proc.KillReason
		e.stopping = true
	case errors.Is(run.ctx.Err(), context.DeadlineExceeded):
		p.State, p.KillReason = "timed_out", "timeout"
	case err != nil || p.ExitCode != 0 || !confirmed:
		p.State = "failed"
	}
	p.EvidencePending = true
	e.proc = *p
	e.failed = !confirmed
	e.hub.prune(time.Now())
	e.hub.mu.Unlock()
	run.cancel()
	a.finishTestEvidence(run, *p, confirmed)
}

func (a *webApp) finishTestEvidence(run *localTestRun, result managedProcess, confirmed bool) {
	var err error
	result.EvidencePending = false
	postCtx, postCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer postCancel()
	post, postErr := snapshotTestTree(postCtx, result.Worktree)
	if !run.drain() {
		result.EvidenceError = "output_incomplete"
	}
	if postErr != nil {
		result.EvidenceError = "post_snapshot_failed"
	}
	if !confirmed {
		result.EvidenceError = "cleanup_unconfirmed"
	}
	var ev localTestEvidence
	if result.EvidenceError == "" {
		ev, err = saveTestEvidenceFromStream(a.autonomousStateDir(), result, run.pre, post, &run.output)
		if err != nil {
			result.EvidenceError = "evidence_save_failed"
		} else {
			result.EvidenceID = ev.ID
		}
	}
	m := a.runner
	m.mu.Lock()
	delete(m.active, result.ID)
	if ev.ID != "" {
		m.recent = append([]localTestEvidence{ev}, m.recent[:min(len(m.recent), 19)]...)
	}
	m.mu.Unlock()
	if confirmed {
		a.studio.releaseWorktreeWrite(result.Worktree, result.ID)
	}
	e := run.entry
	e.hub.mu.Lock()
	if confirmed {
		e.holdsWriteLock = false
	}
	e.proc = result
	e.finishLocked()
	e.hub.mu.Unlock()
}

func (run *localTestRun) drain() bool {
	select {
	case err := <-run.drained:
		return err == nil
	case <-time.After(2 * time.Second):
		run.reader.Close()
		<-run.drained
		return false
	}
}

var errRunnerBinding = errors.New("test worktree binding changed")

// A tab-only workspace selection does not update the shared workspace.
// Remember canonical paths from successful workspace responses only.
type runnerTab struct {
	dir  string
	root os.FileInfo
}

func (m *managedProcessRegistry) rememberTab(dir string, root os.FileInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tabs = slices.DeleteFunc(m.tabs, func(tab runnerTab) bool { return tab.dir == dir })
	m.tabs = append([]runnerTab{{dir, root}}, m.tabs[:min(len(m.tabs), 63)]...)
}

func (m *managedProcessRegistry) tabSelected(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.tabs, func(tab runnerTab) bool { return tab.dir == dir && os.SameFile(tab.root, info) })
}

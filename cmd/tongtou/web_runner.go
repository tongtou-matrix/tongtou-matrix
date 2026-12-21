package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"
)

type managedProcess struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	Worktree        string    `json:"worktree"`
	Preset          string    `json:"preset"`
	CommandSummary  string    `json:"command_summary"`
	PID             int       `json:"pid"`
	PGID            int       `json:"pgid"`
	State           string    `json:"state"`
	ExitCode        int       `json:"exit_code"`
	StartedAt       time.Time `json:"started_at"`
	EndedAt         time.Time `json:"ended_at,omitzero"`
	KillReason      string    `json:"kill_reason,omitempty"`
	EvidenceID      string    `json:"evidence_id,omitempty"`
	EvidenceError   string    `json:"evidence_error,omitempty"`
	EvidencePending bool      `json:"evidence_pending,omitempty"`
	cancel          context.CancelFunc
	exited          chan struct{}
}

type managedProcessRegistry struct {
	mu       sync.Mutex
	closed   bool
	tabs     []runnerTab
	jobs     sync.WaitGroup
	active   map[string]*managedProcess
	finished []managedProcess
	recent   []localTestEvidence
	command  func(context.Context, string, ...string) *exec.Cmd
}

func (a *webApp) registerRunner(mux *http.ServeMux) {
	a.runnerOnce.Do(func() {
		if a.runner == nil {
			a.runner = &managedProcessRegistry{active: make(map[string]*managedProcess)}
		}
	})
	for _, prefix := range []string{"/api/v1/", "/api/"} {
		mux.HandleFunc("GET "+prefix+"processes", a.serveProcesses)
		mux.HandleFunc("POST "+prefix+"processes/kill", a.serveProcessKill)
		mux.HandleFunc("GET "+prefix+"tests/evidence", a.serveTestEvidence)
		mux.HandleFunc("POST "+prefix+"tests/run", a.serveTestRun)
	}
}

func (m *managedProcessRegistry) snapshot() ([]managedProcess, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]managedProcess, 0, len(m.active)+len(m.finished))
	running := 0
	for _, p := range m.active {
		if p.State == "running" {
			running++
		}
		list = append(list, *p)
	}
	return append(list, m.finished...), running
}

func (a *webApp) serveProcesses(w http.ResponseWriter, r *http.Request) {
	list, n := a.runner.snapshot()
	jsonReply(w, map[string]any{
		"processes": list, "running_count": n,
		"privileged_disabled": a.worktreesDisabled(), "privileged_disabled_env": isPrivilegedDisabledEnv(),
	})
}

func (a *webApp) serveProcessKill(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if !a.allowAutonomousWrite(w, r) || !readJSON(w, r, &in) {
		return
	}
	if in.All == (in.ID != "") {
		worktreeError(w, 400, "specify_id_or_all")
		return
	}
	var ids []string
	if in.All {
		ids = a.runner.KillAll("user_kill_all")
	} else if a.runner.Kill(in.ID, "user_kill") {
		ids = []string{in.ID}
	} else {
		worktreeError(w, 404, "process_not_running")
		return
	}
	jsonReply(w, map[string]any{"killed": ids})
}

// Only the command's own context reaches exec.Cmd.Cancel. On Unix the
// configured callback targets its private process group, never a caller PID.
func (m *managedProcessRegistry) stopLocked(id, reason string) chan struct{} {
	p := m.active[id]
	if p == nil || p.ID != id || p.State != "running" || p.cancel == nil || p.KillReason != "" {
		return nil
	}
	p.KillReason = reason
	p.cancel()
	return p.exited
}

func (m *managedProcessRegistry) Kill(id, reason string) bool {
	m.mu.Lock()
	done := m.stopLocked(id, reason)
	m.mu.Unlock()
	if done == nil {
		return false
	}
	<-done
	return true
}

func (m *managedProcessRegistry) KillAll(reason string) []string {
	m.mu.Lock()
	ids := make([]string, 0, len(m.active))
	var exits []chan struct{}
	for id, p := range m.active {
		if m.stopLocked(id, reason) != nil {
			ids = append(ids, id)
		}
		exits = append(exits, p.exited)
	}
	m.mu.Unlock()
	for _, done := range exits {
		<-done
	}
	return ids
}

func (m *managedProcessRegistry) shutdown() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.KillAll("server_shutdown")
	m.jobs.Wait()
}

type localTestRun struct {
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
	pre, err := snapshotTestTree(r.Context(), p.Worktree)
	if err != nil {
		a.studio.releaseWorktreeWrite(p.Worktree, p.ID)
		worktreeError(w, 409, "snapshot_failed")
		return
	}
	if current := a.testWorktree(w, r); current != p.Worktree {
		a.studio.releaseWorktreeWrite(p.Worktree, p.ID)
		if current != "" {
			worktreeError(w, 409, "worktree_unavailable")
		}
		return
	}
	run.pre = pre
	initial, err := a.launchTest(r, run)
	if err != nil {
		a.studio.releaseWorktreeWrite(p.Worktree, p.ID)
		if errors.Is(err, errRunnerBinding) {
			worktreeError(w, 409, "worktree_unavailable")
		} else if errors.Is(err, errPrivilegedDisabled) {
			worktreeError(w, 403, "privileged_disabled")
		} else {
			worktreeError(w, 500, "test_start_failed")
		}
		return
	}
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || request.Context().Err() != nil {
		return managedProcess{}, errPrivilegedDisabled
	}
	if err := m.launch(run); err != nil {
		return managedProcess{}, err
	}
	m.active[run.proc.ID] = &run.proc
	m.jobs.Add(1)
	initial := run.proc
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
	run.ctx, p.cancel = context.WithTimeout(context.Background(), run.timeout)
	args := run.argv
	var cmd *exec.Cmd
	if m.command != nil {
		cmd = m.command(run.ctx, args[0], args[1:]...)
	} else {
		cmd = exec.CommandContext(run.ctx, args[0], args[1:]...)
	}
	cmd.Dir = p.Worktree
	if cmd.Env == nil {
		cmd.Env = testCommandEnv()
	}
	cmd.Stdout, cmd.Stderr = wr, wr
	configureSubprocessGroup(cmd)
	// Reap the leader without waiting for descendants to close inherited
	// pipes. Share one group signal between cancellation and normal exit.
	if cmd.SysProcAttr != nil {
		cmd.Cancel = sync.OnceValue(cmd.Cancel)
	}
	p.StartedAt = time.Now().UTC()
	if err = cmd.Start(); err != nil {
		p.cancel()
		rd.Close()
		return err
	}
	p.PID = cmd.Process.Pid
	if cmd.SysProcAttr != nil {
		p.PGID = p.PID
	}
	p.State, p.ExitCode, p.exited = "running", -1, make(chan struct{})
	run.cmd, run.reader, run.drained = cmd, rd, make(chan error, 1)
	go func() {
		defer rd.Close()
		_, err := io.Copy(&run.output, rd)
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

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr != nil && cmd.Cancel != nil {
		_ = cmd.Cancel()
	}
}

func (a *webApp) waitTest(run *localTestRun) {
	m := a.runner
	defer m.jobs.Done()
	err := run.cmd.Wait()
	killProcessGroup(run.cmd)
	m.mu.Lock()
	p := &run.proc
	p.EndedAt = time.Now().UTC()
	p.ExitCode = run.cmd.ProcessState.ExitCode()
	p.State = "passed"
	switch {
	case errors.Is(run.ctx.Err(), context.DeadlineExceeded):
		p.State, p.KillReason = "timed_out", "timeout"
	case p.KillReason != "":
		p.State = "killed"
	case err != nil || p.ExitCode != 0:
		p.State = "failed"
	}
	p.cancel()
	p.cancel = nil
	p.EvidencePending = true
	close(p.exited)
	result := *p
	m.mu.Unlock()

	result.EvidencePending = false
	post, postErr := snapshotTestTree(context.Background(), result.Worktree)
	if !run.drain() {
		result.EvidenceError = "output_incomplete"
	}
	if postErr != nil {
		result.EvidenceError = "post_snapshot_failed"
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
	m.finish(a.studio, result, ev)
}

func (m *managedProcessRegistry) finish(s *studioState, p managedProcess, ev localTestEvidence) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, p.ID)
	m.finished = append([]managedProcess{p}, m.finished[:min(len(m.finished), 19)]...)
	if ev.ID != "" {
		m.recent = append([]localTestEvidence{ev}, m.recent[:min(len(m.recent), 19)]...)
	}
	s.releaseWorktreeWrite(p.Worktree, p.ID)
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

type runnerWorkspaceReply struct {
	http.ResponseWriter
	runner *managedProcessRegistry
}

func (w runnerWorkspaceReply) Write(b []byte) (int, error) {
	var reply struct{ Path string }
	if json.Unmarshal(b, &reply) == nil && reply.Path != "" {
		root, err := os.Stat(reply.Path)
		if err != nil {
			return w.ResponseWriter.Write(b)
		}
		m := w.runner
		m.mu.Lock()
		m.tabs = slices.DeleteFunc(m.tabs, func(tab runnerTab) bool { return tab.dir == reply.Path })
		m.tabs = append([]runnerTab{{reply.Path, root}}, m.tabs[:min(len(m.tabs), 63)]...)
		m.mu.Unlock()
	}
	return w.ResponseWriter.Write(b)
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

package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type controlHub struct {
	persistent   persistentSeats
	mu           sync.Mutex
	closed       bool
	jobs         sync.WaitGroup
	entries      []*execution
	runs         map[string]*runControl
	stoppedRuns  map[string]struct{}
	stoppedOrder []string
}

type runControl struct {
	ctx     context.Context
	cancel  context.CancelFunc
	owner   [32]byte
	stopped bool
	refs    int
}

type execution struct {
	hub                                     *controlHub
	owner                                   [32]byte
	proc                                    managedProcess
	track                                   progressTracker
	cancel                                  context.CancelFunc
	done, failed, stopping                  bool
	holdsWriteLock                          bool
	replyRoute, replyInstallation, replyDir string
	healthGeneration                        uint64
}

type executionKey struct{}

func currentExecution(ctx context.Context) *execution {
	e, _ := ctx.Value(executionKey{}).(*execution)
	return e
}

// Detach only at the authenticated dispatch boundary. The SSE writer remains
// page-bound, and child seats still inherit cancellation from their parent.
func executionContext(ctx context.Context) context.Context {
	if webIdentityFrom(ctx).session == ([32]byte{}) {
		return ctx
	}
	return context.WithoutCancel(ctx)
}

// Keep the run cancellable even between seats, when only completed entries exist.
func (h *controlHub) beginRun(ctx context.Context, runID string) (context.Context, func()) {
	parent := executionContext(ctx)
	owner := webIdentityFrom(ctx).session
	h.mu.Lock()
	defer h.mu.Unlock()
	run := h.runs[runID]
	_, stopped := h.stoppedRuns[runID]
	if h.closed || stopped || run != nil && (run.stopped || run.owner != owner) {
		cancelled, cancel := context.WithCancel(parent)
		cancel()
		return cancelled, func() {}
	}
	if run == nil {
		if h.runs == nil {
			h.runs = make(map[string]*runControl)
		}
		run = &runControl{owner: owner}
		run.ctx, run.cancel = context.WithCancel(parent)
		h.runs[runID] = run
	}
	run.refs++
	return run.ctx, sync.OnceFunc(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		run.refs--
		if run.refs == 0 {
			delete(h.runs, runID)
			run.cancel()
		}
	})
}

// Remember distinct stops across requests without retaining contexts or owners.
const stoppedRunLimit = 256

func (h *controlHub) markRunStoppedLocked(runID string) {
	if _, seen := h.stoppedRuns[runID]; seen {
		return
	}
	if h.stoppedRuns == nil {
		h.stoppedRuns = make(map[string]struct{})
	}
	if len(h.stoppedOrder) == stoppedRunLimit {
		delete(h.stoppedRuns, h.stoppedOrder[0])
		h.stoppedOrder = slices.Delete(h.stoppedOrder, 0, 1)
	}
	h.stoppedRuns[runID] = struct{}{}
	h.stoppedOrder = append(h.stoppedOrder, runID)
}

func (h *controlHub) isRunStopped(runID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, stopped := h.stoppedRuns[runID]
	return stopped
}

func (h *controlHub) stopRunLocked(runID string) {
	h.markRunStoppedLocked(runID)
	if run := h.runs[runID]; run != nil && !run.stopped {
		run.stopped = true
		run.cancel()
	}
}

// Each instance has its own hub. The zero identity belongs to non-Web work.
func sameControlScope(a, b [32]byte) bool {
	return (a == [32]byte{}) == (b == [32]byte{})
}

// A test may already be reaped while its evidence writer still owns a job.
func (e *execution) ended() bool { return e.done || e.proc.EvidencePending }

func (h *controlHub) prune(now time.Time) {
	kept, unresolved := 0, 0
	h.entries = slices.DeleteFunc(h.entries, func(e *execution) bool {
		if e.holdsWriteLock || !e.ended() {
			return false
		}
		if e.failed || e.proc.EvidencePending {
			if now.Sub(e.proc.EndedAt) >= time.Hour {
				return true
			}
			unresolved++
			return unresolved > 64
		}
		if now.Sub(e.proc.EndedAt) >= 10*time.Minute {
			return true
		}
		kept++
		return kept > 256
	})
}

func (h *controlHub) register(ctx context.Context, p managedProcess, cancel context.CancelFunc) context.Context {
	e := &execution{hub: h, owner: webIdentityFrom(ctx).session, proc: p, cancel: cancel}
	h.mu.Lock()
	h.prune(time.Now())
	if h.closed || ctx.Err() != nil {
		h.mu.Unlock()
		cancel()
		return context.WithValue(ctx, executionKey{}, (*execution)(nil))
	}
	h.jobs.Add(1)
	h.entries = append([]*execution{e}, h.entries...)
	h.mu.Unlock()
	return context.WithValue(ctx, executionKey{}, e)
}

func (a *webApp) beginSeat(ctx context.Context, run, execID, role, route string) (context.Context, context.CancelFunc) {
	kind := "http"
	if strings.HasPrefix(route, "cli:") {
		kind = "cli"
	} else if route == "sim:offline" {
		kind = "sim"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	p := managedProcess{ID: rand.Text(), RunID: run, ExecID: execID, Role: role, Kind: kind, CommandSummary: role,
		State: "running", StartedAt: time.Now().UTC(), ExitCode: -1}
	ctx = a.controls.register(ctx, p, cancel)
	if currentExecution(ctx) != nil {
		a.studio.registerSeatCancel(execID, role, cancel)
	}
	return ctx, cancel
}

func (a *webApp) directSeat(ctx context.Context, spec seatExecSpec) (context.Context, context.CancelFunc) {
	run := "run-" + rand.Text()
	return a.beginSeat(ctx, run, run+":direct:"+spec.Role, spec.Role, spec.Route)
}

func (a *webApp) endSeat(ctx context.Context, err error) bool {
	e := currentExecution(ctx)
	if e == nil {
		return false
	}
	h := e.hub
	h.mu.Lock()
	if e.done {
		h.mu.Unlock()
		return false
	}
	p := &e.proc
	stopped := e.stopping || context.Cause(ctx) == context.Canceled
	switch {
	case stopped:
		e.stopping = true
		p.State = "stopped"
	case err != nil || ctx.Err() != nil || e.failed:
		p.State = "error"
	default:
		p.State = "done"
	}
	p.EndedAt = time.Now().UTC()
	e.finishLocked()
	h.mu.Unlock()
	finished := a.studio.clearSeatCancel(p.ExecID, p.Role) && !stopped
	if finished && p.State == "done" && e.replyRoute != "" {
		e.healthGeneration = e.recordBoundReply()
	}
	return finished
}

// finishStreamSeat reports whether stop won, even if a disconnect or transport
// deadline raced with cancellation. A deadline before registration has no stop.
func (a *webApp) finishStreamSeat(ctx context.Context, err error) (stopped bool) {
	if currentExecution(ctx) == nil {
		return context.Cause(ctx) == context.Canceled
	}
	return !a.endSeat(ctx, err)
}

func (e *execution) finishLocked() {
	if e.done {
		return
	}
	e.done = true
	e.cancel = nil
	e.track.mu.Lock()
	e.track.phases = nil
	e.track.mu.Unlock()
	e.hub.prune(time.Now())
	e.hub.jobs.Done()
}

func (e *execution) viewLocked(now time.Time) managedProcess {
	p := e.proc
	p.progressView = e.track.view(now, e.stopping, e.ended(), e.failed)
	if p.Worktree != "" {
		p.Worktree = wtDisplayID(p.Worktree)
	}
	return p
}

func (h *controlHub) snapshot(owner [32]byte) (list []managedProcess, running, pending int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	h.prune(now)
	list = []managedProcess{}
	for _, e := range h.entries {
		if !sameControlScope(e.owner, owner) {
			continue
		}
		p := e.viewLocked(now)
		list = append(list, p)
		if p.State == "running" {
			running++
		}
		if p.EvidencePending || p.ProgressState == progressCancelling {
			pending++
		}
	}
	return
}

func (a *webApp) serveProcesses(w http.ResponseWriter, r *http.Request) {
	list, n, pending := a.controls.snapshot(webIdentityFrom(r.Context()).session)
	jsonReply(w, map[string]any{
		"processes": list, "running_count": n, "pending_count": pending,
		"privileged_disabled": a.worktreesDisabled(), "privileged_disabled_env": isPrivilegedDisabledEnv(),
	})
}

type stopResult struct {
	OK            bool     `json:"ok"`
	ID            string   `json:"id,omitempty"`
	Accepted      bool     `json:"accepted"`
	Stopped       bool     `json:"stopped"`
	Killed        []string `json:"killed"`
	ProgressState string   `json:"progress_state"`
	ReapConfirmed bool     `json:"reap_confirmed"`
}

type stopTarget struct {
	owner                       [32]byte
	id, run, exec, role, reason string
	all, global                 bool
}

func (t stopTarget) wholeRun() bool {
	return t.run != "" && t.role == "" && t.exec == ""
}

func (t stopTarget) match(e *execution) bool {
	p := &e.proc
	if t.global {
		return !e.ended()
	}
	if !sameControlScope(e.owner, t.owner) {
		return false
	}
	if t.wholeRun() {
		return p.RunID == t.run
	}
	if t.role == "" {
		return p.Kind == "test_evidence" && ((t.all && !e.ended()) || p.ID == t.id)
	}
	return p.Role == t.role && (t.run == "" || t.run == p.RunID) && (t.exec == "" || t.exec == p.ExecID)
}

func (h *controlHub) matchesLocked(t stopTarget) []*execution {
	var matches []*execution
	for _, e := range h.entries {
		if t.match(e) {
			matches = append(matches, e)
		}
	}
	if t.run != "" && t.role != "" && t.exec == "" && len(matches) > 1 {
		if slices.ContainsFunc(matches, func(e *execution) bool { return !e.ended() }) {
			matches = slices.DeleteFunc(matches, (*execution).ended)
		}
	}
	return matches
}

// register prepends entries. Replay the retained IDs oldest first so the
// newest executions win even if a run already had a stop record.
func (h *controlHub) stopAllRunsLocked() bool {
	for id := range h.runs {
		h.stopRunLocked(id)
	}
	accepted := len(h.runs) != 0
	for i := len(h.entries) - 1; i >= 0; i-- {
		id := h.entries[i].proc.RunID
		if id == "" {
			continue
		}
		if idx := slices.Index(h.stoppedOrder, id); idx >= 0 {
			h.stoppedOrder = slices.Delete(h.stoppedOrder, idx, idx+1)
			delete(h.stoppedRuns, id)
		}
		h.markRunStoppedLocked(id)
		accepted = true
	}
	return accepted
}

// Validate the complete key before cancelling anything. Explicit run stops
// also work in the gap between drafts and cross-examination.
func (h *controlHub) resolveStopLocked(t stopTarget, res *stopResult) ([]*execution, int) {
	matches := h.matchesLocked(t)
	if t.global {
		res.Accepted = h.stopAllRunsLocked()
		return matches, 0
	}
	if t.all {
		return matches, 0
	}
	runID := t.run
	if !t.wholeRun() {
		if len(matches) == 0 {
			return nil, 404
		}
		if len(matches) > 1 {
			return nil, 409
		}
		e := matches[0]
		res.ID = e.proc.ID
		// A late seat acknowledgement never widens to a run stop.
		if e.ended() || t.role == "" || e.proc.RunID == "" {
			return matches, 0
		}
		runID = e.proc.RunID
		matches = h.matchesLocked(stopTarget{run: runID, owner: t.owner})
	}
	run := h.runs[runID]
	if run == nil && len(matches) == 0 || run != nil && !sameControlScope(run.owner, t.owner) {
		return nil, 404
	}
	h.stopRunLocked(runID)
	res.Accepted = true
	return matches, 0
}

func (h *controlHub) stop(t stopTarget) (stopResult, int) {
	h.mu.Lock()
	h.prune(time.Now())
	res := stopResult{OK: true, Killed: []string{}, ProgressState: progressCancelled, ReapConfirmed: true}
	matches, status := h.resolveStopLocked(t, &res)
	if status != 0 {
		h.mu.Unlock()
		return stopResult{}, status
	}
	var callbacks []context.CancelFunc
	for _, e := range matches {
		if !e.ended() && !e.stopping {
			e.stopping = true
			e.proc.KillReason = t.reason
			callbacks = append(callbacks, e.cancel)
		}
		res.Accepted = res.Accepted || e.stopping
		if !e.ended() || e.failed {
			res.ProgressState = progressCancelling
			res.ReapConfirmed = false
		} else if e.stopping && e.proc.Kind == "test_evidence" {
			res.Killed = append(res.Killed, e.proc.ID)
		}
	}
	h.mu.Unlock()
	for _, cancel := range callbacks {
		cancel()
	}
	if t.global && t.reason != "server_shutdown" && !h.persistent.drain(false) {
		res.ProgressState = progressCancelling
		res.ReapConfirmed = false
	}
	if !res.ReapConfirmed {
		return res, 202
	}
	res.Stopped = res.Accepted
	return res, 200
}

func (a *webApp) stopReply(w http.ResponseWriter, r *http.Request, t stopTarget) {
	t.owner = webIdentityFrom(r.Context()).session
	res, status := a.controls.stop(t)
	if status >= 400 {
		worktreeError(w, status, "execution_not_unique_or_unknown")
		return
	}
	writeJSONStatus(w, status, res)
}

func (a *webApp) serveStopSeat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RunID  string `json:"run_id"`
		Role   string `json:"role"`
		ExecID string `json:"exec_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.RunID == "" && in.ExecID == "" || in.Role == "" && in.ExecID != "" {
		worktreeError(w, 400, "execution_key_required")
		return
	}
	a.stopReply(w, r, stopTarget{run: in.RunID, role: in.Role, exec: in.ExecID, reason: "user_stop"})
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
	reason := "user_kill"
	if in.All {
		reason = "user_kill_all"
	}
	a.stopReply(w, r, stopTarget{id: in.ID, all: in.All, reason: reason})
}

func (h *controlHub) shutdown() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.stop(stopTarget{global: true, reason: "server_shutdown"})
	h.persistent.drain(true)
	h.jobs.Wait()
}

func (a *webApp) beginDrafts(parent context.Context, run string, seats []streamSeatReq) ([]context.Context, []context.CancelFunc, []string) {
	ctxs := make([]context.Context, len(seats))
	cancels := make([]context.CancelFunc, len(seats))
	ids := make([]string, len(seats))
	for i, seat := range seats {
		ids[i] = fmt.Sprintf("%s:s%d:%s", run, i, seat.Role)
		ctxs[i], cancels[i] = a.beginSeat(parent, run, ids[i], seat.Role, seat.Route)
	}
	return ctxs, cancels, ids
}

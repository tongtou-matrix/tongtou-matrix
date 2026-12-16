package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	watchStateWatching   = "WATCHING"
	watchStateNeedsUser  = "NEEDS_USER"
	watchStateCompacting = "COMPACTING"
	watchStateStalled    = "STALLED"
	watchStateExited     = "EXITED"

	watchMaxAutoRestarts = 2
)

type watchSeatState struct {
	State             string
	LastHash          string
	LastProgressAt    time.Time
	PausedAt          time.Time
	CompactStartedAt  time.Time
	CompactAlerted    bool
	StallAlerted      bool
	LastNeedsUserHash string
	ApprovedPrompts   map[string]bool
	ExitedEmitted     bool
	LastActivePID     int
	RestartedShellKey string
}

type trioWatchdog struct {
	StateDir          string
	Session           string
	Interval          time.Duration
	StallTimeout      time.Duration
	CompactTimeout    time.Duration
	Autonomous        bool
	ForceNoAutonomous bool

	Now         func() time.Time
	Runner      tmuxExecFn
	Lister      procListFn
	AuditWriter func(watchAuditEntry) error
	BusEmit     func(kind, stage, toRole, summary string) error

	seats           map[string]*watchSeatState
	persistedDedup  map[string]bool
}

func newTrioWatchdog(stateDir, session string, interval, stallTimeout, compactTimeout time.Duration, autonomous bool) *trioWatchdog {
	if interval < 2*time.Second {
		interval = 2 * time.Second
	}
	if stallTimeout <= 0 {
		stallTimeout = 8 * time.Minute
	}
	if compactTimeout <= 0 {
		compactTimeout = 15 * time.Minute
	}
	return &trioWatchdog{
		StateDir:       stateDir,
		Session:        session,
		Interval:       interval,
		StallTimeout:   stallTimeout,
		CompactTimeout: compactTimeout,
		Autonomous:     autonomous,
		seats:          map[string]*watchSeatState{},
		persistedDedup: loadApprovedPromptKeys(stateDir, session),
	}
}

func (w *trioWatchdog) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *trioWatchdog) seatState(role string) *watchSeatState {
	if w.seats == nil {
		w.seats = map[string]*watchSeatState{}
	}
	st, ok := w.seats[role]
	if !ok {
		st = &watchSeatState{
			State:           watchStateWatching,
			ApprovedPrompts: map[string]bool{},
		}
		w.seats[role] = st
	}
	return st
}

func (w *trioWatchdog) queryPaneInMode(tmuxBin, paneID string) (bool, error) {
	execFn := w.Runner
	if execFn == nil {
		execFn = defaultTmuxRunner
	}
	out, err := execFn(tmuxBin, "display-message", "-p", "-t", tmuxExactPaneTarget(paneID), "#{pane_in_mode}")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "1", nil
}

func (w *trioWatchdog) sendKeys(tmuxBin, paneID string, keys []string) error {
	execFn := w.Runner
	if execFn == nil {
		execFn = defaultTmuxRunner
	}
	for _, k := range keys {
		if _, err := execFn(tmuxBin, "send-keys", "-t", paneID, k); err != nil {
			return err
		}
	}
	return nil
}

func (w *trioWatchdog) effectiveAutonomous(worktree string) bool {
	if w.ForceNoAutonomous {
		return false
	}
	if strings.TrimSpace(worktree) != "" {
		pref, ok, err := loadAutonomousPrefWithState(w.StateDir, worktree)
		if err != nil {
			return false
		}
		if ok {
			return pref.Enabled
		}
	}
	return w.Autonomous
}

func (w *trioWatchdog) Tick() (watchTickResult, error) {
	now := w.now()
	res := watchTickResult{Session: w.Session, Timestamp: now.UTC()}
	manifest, err := loadTrioManifestFromState(w.StateDir, w.Session)
	if err != nil {
		return res, err
	}
	effAuto := w.effectiveAutonomous(manifest.Worktree)
	res.Autonomous = effAuto
	tmuxBin := manifest.TmuxPath
	if tmuxBin != "" && (!filepath.IsAbs(tmuxBin) || filepath.Base(tmuxBin) != "tmux") {
		tmuxBin = ""
	}
	if tmuxBin == "" {
		tmuxBin, _ = exec.LookPath("tmux")
	}

	reachableCount := 0
	for _, pane := range manifest.Panes {
		if strings.TrimSpace(pane.TmuxSession) == "" {
			continue
		}
		snap, reachable := w.inspectSeat(tmuxBin, manifest, pane, now, effAuto)
		if reachable {
			reachableCount++
		}
		res.Seats = append(res.Seats, snap)
	}
	res.SessionAlive = reachableCount > 0
	return res, nil
}

func (w *trioWatchdog) inspectSeat(tmuxBin string, manifest trioSessionManifest, pane trioPaneManifest, now time.Time, autonomous bool) (watchSeatSnapshot, bool) {
	st := w.seatState(pane.Role)
	snap := watchSeatSnapshot{Role: pane.Role, CLI: pane.CLI, State: st.State}

	unlock, lerr := acquireTrioSendLock(w.StateDir, w.Session, pane.Role)
	if lerr != nil {
		snap.Probe = seatStatusUnknown
		snap.Detail = "seat dispatch lock busy; skipped tick"
		return snap, true
	}
	defer unlock()

	probe := probeTmuxSeatWithDeps(tmuxBin, pane.TmuxSession, w.Session, pane.Role, pane.CLI, w.Runner, w.Lister)
	snap.PaneID = probe.PaneID
	snap.Probe = probe.Status
	snap.Detail = probe.Detail

	if probe.Status == seatStatusOffline && probe.PaneID == "" {
		return snap, false
	}
	if probe.Status == seatStatusWatermarkMismatch || !worktreesMatchCanonical(probe.WatermarkWT, manifest.Worktree) {
		snap.Probe = seatStatusWatermarkMismatch
		snap.Detail = "watermark or canonical worktree mismatch; auto-actions frozen"
		st.CompactStartedAt = time.Time{}
		return snap, true
	}
	if !isTmuxPaneID(probe.PaneID) || probe.PanePID <= 0 {
		snap.Probe = seatStatusUnknown
		snap.Detail = "unpinned pane ID/PID; auto-actions frozen"
		return snap, true
	}

	// Copy-mode check: NEVER send keys when pane_in_mode == 1.
	if inMode, merr := w.queryPaneInMode(tmuxBin, probe.PaneID); merr == nil && inMode {
		st.State = watchStateNeedsUser
		st.StallAlerted = false
		st.CompactStartedAt = time.Time{}
		snap.State = st.State
		snap.Detail = "pane_in_mode=1 (copy-mode active); keys blocked"
		h := "copy-mode:" + probe.PaneID
		if st.LastNeedsUserHash != h {
			st.LastNeedsUserHash = h
			_ = w.emitBus("handoff", "watch", "lead", fmt.Sprintf("SEAT_NEEDS_USER seat=%s pane=%s reason=copy_mode_active", pane.Role, probe.PaneID))
		}
		return snap, true
	}

	if (probe.Status == seatStatusBusy || probe.Status == seatStatusUnknown) && isCompactingScreen(probe.ScreenText) {
		st.RestartedShellKey = ""
		w.handleCompacting(pane, probe, st, now, &snap)
		return snap, true
	}

	switch probe.Status {
	case seatStatusHasDraft, seatStatusUnknown, seatStatusOffline:
		st.CompactStartedAt = time.Time{}
		if probe.Status == seatStatusHasDraft {
			st.RestartedShellKey = ""
		}
		snap.State = st.State
		return snap, true

	case seatStatusAwaitingUser:
		st.RestartedShellKey = ""
		if pid := probe.MatchedPID; pid > 0 {
			st.LastActivePID = pid
		}
		w.handleAwaitingUser(tmuxBin, pane, probe, st, now, autonomous, &snap)
		return snap, true

	case seatStatusShellOnly:
		w.handleShellOnly(tmuxBin, pane, probe, st, autonomous, &snap)
		return snap, true

	case seatStatusReadyIdle:
		st.State = watchStateWatching
		st.LastProgressAt = now
		st.PausedAt = time.Time{}
		st.CompactStartedAt = time.Time{}
		st.CompactAlerted = false
		st.StallAlerted = false
		st.LastNeedsUserHash = ""
		st.ExitedEmitted = false
		st.RestartedShellKey = ""
		if pid := probe.MatchedPID; pid > 0 {
			st.LastActivePID = pid
		}
		snap.State = st.State
		return snap, true

	case seatStatusBusy:
		st.RestartedShellKey = ""
		if pid := probe.MatchedPID; pid > 0 {
			st.LastActivePID = pid
		}
		w.handleBusy(tmuxBin, pane, probe, st, now, &snap)
		return snap, true
	}

	snap.State = st.State
	return snap, true
}

func (w *trioWatchdog) handleAwaitingUser(tmuxBin string, pane trioPaneManifest, probe seatLiveProbe, st *watchSeatState, now time.Time, autonomous bool, snap *watchSeatSnapshot) {
	// Pause stall timer while awaiting user confirmation (resumed with offset on BUSY).
	if !st.LastProgressAt.IsZero() && st.PausedAt.IsZero() {
		st.PausedAt = now
	}
	st.State = watchStateNeedsUser
	st.StallAlerted = false
	st.CompactStartedAt = time.Time{}
	st.CompactAlerted = false
	snap.State = st.State

	promptHash := watchScreenHash(probe.ScreenText)
	if st.LastNeedsUserHash != promptHash {
		st.LastNeedsUserHash = promptHash
		_ = w.emitBus("handoff", "watch", "lead", fmt.Sprintf("SEAT_NEEDS_USER seat=%s pane=%s hash=%s detail=%s", pane.Role, probe.PaneID, promptHash, probe.Detail))
	}
	if !autonomous {
		return
	}
	keySeq, reason, ok := evaluateSafeAutoApproval(pane.CLI, probe.ScreenText)
	if !ok {
		snap.Detail = "auto-approval declined: " + reason
		return
	}
	fgPID := probe.MatchedPID
	if fgPID <= 0 {
		fgPID = probe.PanePID
	}
	dedupKey := fmt.Sprintf("%s|%s|%d|%s", w.Session, probe.PaneID, fgPID, promptHash)
	baseKey := fmt.Sprintf("%s|%s|%s", w.Session, probe.PaneID, promptHash)
	if st.ApprovedPrompts[dedupKey] || st.ApprovedPrompts[baseKey] || w.persistedDedup[dedupKey] || w.persistedDedup[baseKey] {
		return
	}
	// Fail-closed: write audit log FIRST; if audit write fails, send 0 keys!
	if err := w.writeAudit(watchAuditEntry{
		Session:    w.Session,
		Role:       pane.Role,
		CLI:        pane.CLI,
		PaneID:     probe.PaneID,
		FgPID:      fgPID,
		Action:     "auto_approve",
		Keys:       keySeq,
		Reason:     reason,
		PromptHash: promptHash,
		DedupKey:   dedupKey,
	}); err != nil {
		snap.Detail = "audit write failed; 0 keys sent: " + err.Error()
		return
	}
	st.ApprovedPrompts[dedupKey] = true
	st.ApprovedPrompts[baseKey] = true
	if w.persistedDedup == nil {
		w.persistedDedup = map[string]bool{}
	}
	w.persistedDedup[dedupKey] = true
	w.persistedDedup[baseKey] = true
	if err := w.sendKeys(tmuxBin, probe.PaneID, keySeq); err != nil {
		snap.Detail = "auto-approve send-keys failed: " + err.Error()
		return
	}
	snap.Detail = "auto-approved once: " + reason
}

func (w *trioWatchdog) handleCompacting(pane trioPaneManifest, probe seatLiveProbe, st *watchSeatState, now time.Time, snap *watchSeatSnapshot) {
	st.State = watchStateCompacting
	st.PausedAt = time.Time{}
	st.StallAlerted = false
	st.LastNeedsUserHash = ""
	if st.CompactStartedAt.IsZero() {
		st.CompactStartedAt = now
	}
	snap.State = st.State
	snap.Detail = "compacting context"
	if now.Sub(st.CompactStartedAt) >= w.CompactTimeout && !st.CompactAlerted {
		st.CompactAlerted = true
		_ = w.emitBus("handoff", "watch", "lead", fmt.Sprintf("COMPACT_TIMEOUT_ALERT seat=%s pane=%s elapsed=%s note=do_not_auto_esc_inspect_manually", pane.Role, probe.PaneID, now.Sub(st.CompactStartedAt).Round(time.Second)))
		snap.Detail = "compacting timeout reached (do NOT auto-Esc)"
	}
}

func (w *trioWatchdog) handleBusy(tmuxBin string, pane trioPaneManifest, probe seatLiveProbe, st *watchSeatState, now time.Time, snap *watchSeatSnapshot) {
	if !st.PausedAt.IsZero() {
		if !st.LastProgressAt.IsZero() {
			if paused := now.Sub(st.PausedAt); paused > 0 {
				st.LastProgressAt = st.LastProgressAt.Add(paused)
			}
		}
		st.PausedAt = time.Time{}
	}
	st.CompactStartedAt = time.Time{}
	st.CompactAlerted = false
	st.LastNeedsUserHash = ""
	st.ExitedEmitted = false

	h := watchBottomHash(probe.ScreenText)
	if st.LastProgressAt.IsZero() || h != st.LastHash {
		st.LastHash = h
		st.LastProgressAt = now
		st.StallAlerted = false
		st.State = watchStateWatching
		snap.State = st.State
		return
	}
	if now.Sub(st.LastProgressAt) >= w.StallTimeout && !st.StallAlerted {
		// Double-probe once before emitting STALL_ALERT (NEVER send Esc automatically).
		probe2 := probeTmuxSeatWithDeps(tmuxBin, probe.PaneID, w.Session, pane.Role, pane.CLI, w.Runner, w.Lister)
		h2 := watchBottomHash(probe2.ScreenText)
		if probe2.Status == seatStatusBusy && !isCompactingScreen(probe2.ScreenText) && h2 == h {
			st.State = watchStateStalled
			st.StallAlerted = true
			snap.State = st.State
			snap.Detail = "stalled with zero progress after double-probe (no auto-Esc)"
			_ = w.emitBus("handoff", "watch", "lead", fmt.Sprintf("STALL_ALERT seat=%s pane=%s hash=%s elapsed=%s", pane.Role, probe.PaneID, h, now.Sub(st.LastProgressAt).Round(time.Second)))
			return
		}
		st.LastHash = h2
		st.LastProgressAt = now
		st.State = watchStateWatching
		snap.State = st.State
		return
	}
	snap.State = st.State
}

func (w *trioWatchdog) handleShellOnly(tmuxBin string, pane trioPaneManifest, probe seatLiveProbe, st *watchSeatState, autonomous bool, snap *watchSeatSnapshot) {
	st.State = watchStateExited
	st.PausedAt = time.Time{}
	st.CompactStartedAt = time.Time{}
	st.StallAlerted = false
	snap.State = st.State

	if !st.ExitedEmitted {
		st.ExitedEmitted = true
		_ = w.emitBus("handoff", "watch", "lead", fmt.Sprintf("SEAT_EXITED seat=%s pane=%s cli=%s", pane.Role, probe.PaneID, pane.CLI))
	}
	if !autonomous {
		return
	}
	shellKey := fmt.Sprintf("%s|%d|%d", probe.PaneID, probe.PanePID, st.LastActivePID)
	if st.RestartedShellKey == shellKey {
		snap.Detail = "bare-shell restart already sent; awaiting CLI boot"
		return
	}
	restartCmd := strings.TrimSpace(pane.Command)
	if restartCmd == "" {
		if _, derived, _, err := trioSeatCommand(pane.CLI, w.Session, pane.Role); err == nil {
			restartCmd = derived
		}
	}
	if restartCmd == "" {
		return
	}
	counts, cerr := loadWatchRestartCounts(w.StateDir, w.Session)
	if cerr != nil {
		snap.Detail = "restart counter corrupt/unreadable; 0 keys sent: " + cerr.Error()
		_ = w.emitBus("handoff", "watch", "lead", fmt.Sprintf("RESTART_COUNTER_ERROR seat=%s pane=%s err=%s", pane.Role, probe.PaneID, cerr.Error()))
		return
	}
	cur := counts[pane.Role]
	if cur >= watchMaxAutoRestarts {
		snap.Detail = fmt.Sprintf("restart cap (%d) reached; stopped", watchMaxAutoRestarts)
		return
	}
	// Fail-closed: write audit log BEFORE sending restart command.
	if err := w.writeAudit(watchAuditEntry{
		Session: w.Session, Role: pane.Role, CLI: pane.CLI, PaneID: probe.PaneID,
		Action: "auto_restart", Keys: []string{restartCmd, "Enter"},
		Reason: fmt.Sprintf("auto-restart %d/%d after bare shell exit", cur+1, watchMaxAutoRestarts),
	}); err != nil {
		snap.Detail = "audit write failed; 0 keys sent: " + err.Error()
		return
	}
	if err := saveWatchRestartCount(w.StateDir, w.Session, pane.Role, cur+1); err != nil {
		snap.Detail = "restart count persist failed; 0 keys sent: " + err.Error()
		return
	}
	execFn := w.Runner
	if execFn == nil {
		execFn = defaultTmuxRunner
	}
	if _, err := execFn(tmuxBin, "send-keys", "-l", "-t", probe.PaneID, "--", restartCmd); err != nil {
		snap.Detail = "auto-restart literal send failed: " + err.Error()
		return
	}
	if _, err := execFn(tmuxBin, "send-keys", "-t", probe.PaneID, "Enter"); err != nil {
		snap.Detail = "auto-restart Enter failed: " + err.Error()
		return
	}
	st.RestartedShellKey = shellKey
	snap.Detail = fmt.Sprintf("auto-restarted (%d/%d)", cur+1, watchMaxAutoRestarts)
}

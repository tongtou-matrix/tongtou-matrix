package transcript

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	// WALMaxFileBytes caps a single recovery WAL file to prevent unbounded reads.
	WALMaxFileBytes = 16 * 1024 * 1024

	// SameDiskRollbackNote records the explicit §6.5 / EG-30 boundary.
	SameDiskRollbackNote = "same-disk MAC cannot defend against whole-disk snapshot rollback (EG-30); external witness or explicit warning required"

	PhaseSessionCleared  protocol.DispatchPhase = "session_cleared"
	PhaseSessionForked   protocol.DispatchPhase = "session_forked"
	PhaseSessionRollback protocol.DispatchPhase = "session_rollback"
)

var (
	ErrWALKeyInvalid       = errors.New("recovery WAL requires a 32-byte MAC key")
	ErrWALGenRollback      = errors.New("recovery WAL generation rollback detected")
	ErrWALOrderViolation   = errors.New("dispatch_started requires durable intent_recorded first")
	ErrWALCorruptOrMissing = errors.New("recovery WAL corrupted or MAC verification failed")
)

// RecoveryWALRecord is one HMAC-chained, monotonic-generation JSONL record
// enforcing Plan V3.6 §6.1 persistence-before-dispatch and §6.3 anti-rollback.
type RecoveryWALRecord struct {
	Seq                 uint64                 `json:"seq"`
	Gen                 uint64                 `json:"gen"`
	SessionID           string                 `json:"session_id"`
	TaskID              string                 `json:"task_id,omitempty"`
	Phase               protocol.DispatchPhase `json:"phase"`
	ClearEpoch          uint64                 `json:"clear_epoch"`
	BranchID            string                 `json:"branch_id,omitempty"`
	WorktreeFingerprint string                 `json:"worktree_fingerprint,omitempty"`
	Summary             string                 `json:"summary,omitempty"`
	RecordedAtUnix      int64                  `json:"recorded_at_unix"`
	PrevMAC             string                 `json:"prev_mac"`
	MAC                 string                 `json:"mac"`
}

// WALReplayResult summarizes verified WAL history and §6.2 classification.
type WALReplayResult struct {
	Records            []RecoveryWALRecord
	LastSeq            uint64
	LastGen            uint64
	LastClearEpoch     uint64
	LastFingerprint    string
	LastRecordedAtUnix int64
	State              protocol.RecoveryState
	TailTruncated      bool
	AntiRollbackFailed bool
	Forked             bool
	Cleared            bool
	RolledBack         bool
	Diagnostic         string
}

func computeWALRecordMAC(key []byte, rec RecoveryWALRecord) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrWALKeyInvalid
	}
	m := hmac.New(sha256.New, key)
	canon := fmt.Sprintf("seq=%d|gen=%d|sess=%s|task=%s|phase=%s|ce=%d|br=%s|fp=%s|sum=%s|ts=%d|prev=%s",
		rec.Seq, rec.Gen, rec.SessionID, rec.TaskID, rec.Phase,
		rec.ClearEpoch, rec.BranchID, rec.WorktreeFingerprint, rec.Summary,
		rec.RecordedAtUnix, rec.PrevMAC)
	m.Write([]byte(canon))
	return m.Sum(nil), nil
}

// RecoveryWAL manages durable, MAC-chained session dispatch records on disk.
type RecoveryWAL struct {
	path string
	key  []byte
}

// OpenRecoveryWAL returns a WAL handle bound to path and a 32-byte MAC key.
func OpenRecoveryWAL(path string, key []byte) (*RecoveryWAL, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("WAL path required")
	}
	if len(key) != 32 {
		return nil, ErrWALKeyInvalid
	}
	cp := make([]byte, 32)
	copy(cp, key)
	return &RecoveryWAL{path: filepath.Clean(path), key: cp}, nil
}

// Close zeroes the in-memory MAC key copy.
func (w *RecoveryWAL) Close() {
	if w == nil {
		return
	}
	clear(w.key)
	w.key = nil
}

// AppendDurable validates monotonic seq/gen and §6.1 phase ordering, writes
// the MAC-signed record, fsyncs file & parent dir, and rolls back unsynced
// tail bytes on Write/SyncFile errors without deleting prior records.
func (w *RecoveryWAL) AppendDurable(rec RecoveryWALRecord) (RecoveryWALRecord, error) {
	if w == nil || len(w.key) != 32 {
		return RecoveryWALRecord{}, ErrWALKeyInvalid
	}
	if strings.TrimSpace(rec.SessionID) == "" {
		return RecoveryWALRecord{}, errors.New("session_id required")
	}
	if len(rec.Summary) > protocol.MaxSummaryBytes {
		return RecoveryWALRecord{}, errors.New("WAL summary exceeds MaxSummaryBytes")
	}

	replay := ReplayRecoveryWAL(w.path, w.key, 0)
	if replay.AntiRollbackFailed || replay.TailTruncated || replay.State == protocol.RecoveryHalted {
		return RecoveryWALRecord{}, fmt.Errorf("%w: %s", ErrWALCorruptOrMissing, replay.Diagnostic)
	}
	var prevMAC string
	if len(replay.Records) > 0 {
		last := replay.Records[len(replay.Records)-1]
		prevMAC = last.MAC
		if rec.Gen < last.Gen {
			return RecoveryWALRecord{}, fmt.Errorf("%w: got %d < %d", ErrWALGenRollback, rec.Gen, last.Gen)
		}
		if rec.Phase == protocol.PhaseDispatchStarted {
			if rec.TaskID == "" || last.TaskID != rec.TaskID || last.Phase != protocol.PhaseIntentRecorded {
				return RecoveryWALRecord{}, ErrWALOrderViolation
			}
		}
	} else if rec.Phase == protocol.PhaseDispatchStarted {
		return RecoveryWALRecord{}, ErrWALOrderViolation
	}

	rec.Seq = replay.LastSeq + 1
	if rec.Gen == 0 {
		if replay.LastGen == 0 {
			rec.Gen = 1
		} else {
			rec.Gen = replay.LastGen
		}
	}
	if rec.RecordedAtUnix == 0 {
		rec.RecordedAtUnix = time.Now().UTC().Unix()
	}
	rec.PrevMAC = prevMAC
	macBytes, err := computeWALRecordMAC(w.key, rec)
	if err != nil {
		return RecoveryWALRecord{}, err
	}
	rec.MAC = hex.EncodeToString(macBytes)

	line, err := json.Marshal(rec)
	if err != nil {
		return RecoveryWALRecord{}, err
	}
	line = append(line, '\n')

	if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
		return RecoveryWALRecord{}, err
	}
	st, stErr := os.Lstat(w.path)
	if stErr != nil && !errors.Is(stErr, os.ErrNotExist) {
		return RecoveryWALRecord{}, fmt.Errorf("inspect WAL: %w", stErr)
	}
	created := errors.Is(stErr, os.ErrNotExist)
	var origSize int64
	flags := os.O_APPEND | os.O_WRONLY
	if created {
		flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	} else {
		if !st.Mode().IsRegular() {
			return RecoveryWALRecord{}, errors.New("WAL path is not a regular file")
		}
		origSize = st.Size()
	}
	f, err := os.OpenFile(w.path, flags, 0o600)
	if err != nil {
		return RecoveryWALRecord{}, err
	}
	rollback := func(cause error) error {
		var rErr error
		if created {
			rErr = errors.Join(f.Close(), os.Remove(w.path))
		} else {
			tErr := f.Truncate(origSize)
			var sErr error
			if tErr == nil {
				sErr = f.Sync()
			}
			rErr = errors.Join(tErr, sErr, f.Close())
		}
		return errors.Join(cause, rErr)
	}
	if _, err := f.Write(line); err != nil {
		return RecoveryWALRecord{}, rollback(err)
	}
	if err := brand.SyncFile(f); err != nil {
		return RecoveryWALRecord{}, rollback(err)
	}
	if err := f.Close(); err != nil {
		return RecoveryWALRecord{}, err
	}
	if err := brand.SyncDir(filepath.Dir(w.path)); err != nil {
		return RecoveryWALRecord{}, err
	}
	return rec, nil
}

// ExecuteGuardedDispatch enforces §6.1: intent_recorded and dispatch_started
// MUST both persist durably BEFORE dispatchFn is invoked; any persistence
// failure guarantees ZERO external invocation.
func (w *RecoveryWAL) ExecuteGuardedDispatch(sessionID, taskID, worktreeFP, summary string, gen, clearEpoch uint64, dispatchFn func() error) error {
	if strings.TrimSpace(taskID) == "" {
		return errors.New("task_id required for guarded dispatch")
	}
	if dispatchFn == nil {
		return errors.New("dispatch function required")
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: gen, SessionID: sessionID, TaskID: taskID,
		Phase: protocol.PhaseIntentRecorded, ClearEpoch: clearEpoch,
		WorktreeFingerprint: worktreeFP, Summary: summary,
	}); err != nil {
		return fmt.Errorf("persist intent_recorded before dispatch: %w", err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: gen, SessionID: sessionID, TaskID: taskID,
		Phase: protocol.PhaseDispatchStarted, ClearEpoch: clearEpoch,
		WorktreeFingerprint: worktreeFP, Summary: summary,
	}); err != nil {
		return fmt.Errorf("persist dispatch_started before dispatch: %w", err)
	}
	if err := dispatchFn(); err != nil {
		return err
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: gen, SessionID: sessionID, TaskID: taskID,
		Phase: protocol.PhaseReceiptSealed, ClearEpoch: clearEpoch,
		WorktreeFingerprint: worktreeFP, Summary: summary,
	}); err != nil {
		return fmt.Errorf("persist receipt_sealed after dispatch: %w", err)
	}
	return nil
}

// ReplayRecoveryWAL verifies the HMAC chain, monotonic gen anti-rollback anchor,
// and trailing-line integrity per Plan V3.6 §6.1–§6.3 & T-R-01.
func ReplayRecoveryWAL(path string, key []byte, expectedMinGen uint64) WALReplayResult {
	if len(key) != 32 {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: ErrWALKeyInvalid.Error()}
	}
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if expectedMinGen > 0 {
			return WALReplayResult{
				State:              protocol.RecoveryHalted,
				AntiRollbackFailed: true,
				Diagnostic:         "WAL missing while expected generation > 0 (anti-rollback)",
			}
		}
		return WALReplayResult{State: protocol.RecoveryClean}
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > WALMaxFileBytes {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "WAL unreadable, non-regular, or oversized"}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: err.Error()}
	}
	if len(raw) == 0 {
		if expectedMinGen > 0 {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "empty WAL violates expected generation"}
		}
		return WALReplayResult{State: protocol.RecoveryClean}
	}

	// Detect trailing partial line (crash mid-append such as T-R-01 dispatch_started).
	var lines []string
	tailTruncated := false
	if raw[len(raw)-1] != '\n' {
		tailTruncated = true
		if idx := strings.LastIndexByte(string(raw), '\n'); idx >= 0 {
			raw = raw[:idx+1]
		} else {
			return WALReplayResult{
				State:         protocol.RecoveryUnknown,
				TailTruncated: true,
				Diagnostic:    "WAL tail truncated on first record; dispatch state unconfirmed",
			}
		}
	}

	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: err.Error()}
	}

	var out WALReplayResult
	out.TailTruncated = tailTruncated
	var prevMAC string
	for i, line := range lines {
		var r RecoveryWALRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			// If ONLY the very last line is malformed JSON, treat as crash-tail unknown (T-R-01).
			if i == len(lines)-1 && !tailTruncated {
				out.TailTruncated = true
				out.State = protocol.RecoveryUnknown
				out.Diagnostic = "WAL tail JSON corrupted mid-write; dispatch state unconfirmed"
				return out
			}
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "malformed interior WAL record"}
		}
		if r.Seq != uint64(i+1) || r.Gen < out.LastGen || r.PrevMAC != prevMAC {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "WAL sequence, generation, or prev_mac chain broken"}
		}
		gotMAC, dErr := hex.DecodeString(r.MAC)
		wantMAC, cErr := computeWALRecordMAC(key, r)
		if dErr != nil || cErr != nil || !hmac.Equal(gotMAC, wantMAC) {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "WAL record MAC verification failed"}
		}
		out.Records = append(out.Records, r)
		out.LastSeq = r.Seq
		out.LastGen = r.Gen
		if r.ClearEpoch > out.LastClearEpoch {
			out.Cleared = true
			out.LastClearEpoch = r.ClearEpoch
		}
		if r.WorktreeFingerprint != "" {
			out.LastFingerprint = r.WorktreeFingerprint
		}
		out.LastRecordedAtUnix = r.RecordedAtUnix
		switch r.Phase {
		case PhaseSessionCleared:
			out.Cleared = true
		case PhaseSessionForked:
			out.Forked = true
		case PhaseSessionRollback:
			out.RolledBack = true
		}
		prevMAC = r.MAC
	}

	if out.LastGen < expectedMinGen {
		return WALReplayResult{
			State:              protocol.RecoveryHalted,
			AntiRollbackFailed: true,
			LastGen:            out.LastGen,
			Diagnostic:         fmt.Sprintf("WAL generation rollback: got %d < expected %d", out.LastGen, expectedMinGen),
		}
	}
	if tailTruncated {
		out.State = protocol.RecoveryUnknown
		out.Diagnostic = "WAL tail truncated mid-write; cannot confirm whether external dispatch started"
		return out
	}
	if len(out.Records) == 0 {
		out.State = protocol.RecoveryClean
		return out
	}
	last := out.Records[len(out.Records)-1]
	switch last.Phase {
	case protocol.PhaseDispatchStarted:
		out.State = protocol.RecoveryUnknown
		out.Diagnostic = "dispatch_started recorded without sealed receipt"
	case protocol.PhaseIntentRecorded:
		out.State = protocol.RecoveryPending
		out.Diagnostic = "intent_recorded persisted without dispatch_started"
	default:
		out.State = protocol.RecoveryClean
	}
	return out
}

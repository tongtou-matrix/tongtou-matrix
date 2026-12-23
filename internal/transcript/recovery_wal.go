package transcript

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	// WALMaxFileBytes caps a single recovery WAL file (16 MiB).
	WALMaxFileBytes = 16 * 1024 * 1024
	// WALMaxRecordBytes caps a single JSONL WAL line (1 MiB, matching Scanner cap).
	WALMaxRecordBytes = 1024 * 1024

	// SameDiskRollbackNote records the explicit §6.5 / EG-30 boundary.
	SameDiskRollbackNote = "same-disk MAC cannot defend against whole-disk snapshot rollback (EG-30); external witness or explicit warning required"

	PhaseSessionCleared  protocol.DispatchPhase = "session_cleared"
	PhaseSessionForked   protocol.DispatchPhase = "session_forked"
	PhaseSessionRollback protocol.DispatchPhase = "session_rollback"
)

var (
	ErrWALKeyInvalid       = errors.New("recovery WAL requires a 32-byte MAC key")
	ErrWALGenRollback      = errors.New("recovery WAL generation rollback detected")
	ErrWALOrderViolation   = errors.New("illegal WAL dispatch/session phase transition")
	ErrWALCorruptOrMissing = errors.New("recovery WAL corrupted or MAC verification failed")
	ErrWALCapacityExceeded = errors.New("recovery WAL record or file size limit exceeded")
	ErrWALSessionMismatch  = errors.New("recovery WAL session_id mismatch")
	ErrWALReadOnly         = errors.New("recovery WAL is read-only under version_back/high-schema self-guard")
)

var walProcLocks sync.Map // map[string]*sync.Mutex

func procMutexForWAL(cleanPath string) *sync.Mutex {
	v, _ := walProcLocks.LoadOrStore(cleanPath, &sync.Mutex{})
	return v.(*sync.Mutex)
}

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

type walHighWaterMark struct {
	SessionID string `json:"session_id"`
	MaxGen    uint64 `json:"max_gen"`
	MaxSeq    uint64 `json:"max_seq"`
	MAC       string `json:"mac"`
}

// WALReplayResult summarizes verified WAL history and §6.2 classification.
type WALReplayResult struct {
	Records            []RecoveryWALRecord
	SessionID          string
	LastSeq            uint64
	LastGen            uint64
	LastClearEpoch     uint64
	LastFingerprint    string
	LastRecordedAtUnix int64
	State              protocol.RecoveryState
	UnresolvedDispatch bool
	PendingIntent      bool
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

func computeHWMMAC(key []byte, h walHighWaterMark) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrWALKeyInvalid
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(fmt.Sprintf("hwm|sess=%s|gen=%d|seq=%d", h.SessionID, h.MaxGen, h.MaxSeq)))
	return m.Sum(nil), nil
}

func hwmPathForWAL(walPath string) string { return walPath + ".hwm.json" }

func readVerifiedHWM(walPath string, key []byte) (*walHighWaterMark, bool, error) {
	p := hwmPathForWAL(walPath)
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	var h walHighWaterMark
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, true, err
	}
	got, err := hex.DecodeString(h.MAC)
	want, cErr := computeHWMMAC(key, h)
	if err != nil || cErr != nil || !hmac.Equal(got, want) {
		return nil, true, errors.New("WAL high-water mark MAC verification failed")
	}
	return &h, true, nil
}

func writeDurableHWM(walPath string, key []byte, sessionID string, maxGen, maxSeq uint64) error {
	h := walHighWaterMark{SessionID: sessionID, MaxGen: maxGen, MaxSeq: maxSeq}
	mac, err := computeHWMMAC(key, h)
	if err != nil {
		return err
	}
	h.MAC = hex.EncodeToString(mac)
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dst := hwmPathForWAL(walPath)
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := brand.SyncFile(f); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return brand.AtomicRenameDurable(tmp, dst)
}

// RecoveryWAL manages durable, MAC-chained session dispatch records on disk.
type RecoveryWAL struct {
	path     string
	key      []byte
	readOnly atomic.Bool
}

// SetReadOnly enforces the §6.2/§6.4 version_back/high-schema self-guard so
// any subsequent append attempt fails closed with ErrWALReadOnly.
func (w *RecoveryWAL) SetReadOnly(ro bool) {
	if w != nil {
		w.readOnly.Store(ro)
	}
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

func (w *RecoveryWAL) lockSerialized() (func(), error) {
	pm := procMutexForWAL(w.path)
	pm.Lock()
	if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
		pm.Unlock()
		return nil, err
	}
	// F2-02 / Grok B1: NEVER silently fall back when OS file locking fails!
	lf, err := lockWALFile(w.path + ".lock")
	if err != nil {
		pm.Unlock()
		return nil, fmt.Errorf("acquire WAL exclusive lock: %w", err)
	}
	return func() {
		_ = lf.Close()
		pm.Unlock()
	}, nil
}

// AppendDurable serializes per-WAL appends across handles/processes, enforces
// session/task/gen/epoch transition rules and 1MiB/16MiB capacity limits, fsyncs
// file & parent dir, and updates the persisted anti-rollback high-water mark.
func (w *RecoveryWAL) AppendDurable(rec RecoveryWALRecord) (RecoveryWALRecord, error) {
	if w == nil || len(w.key) != 32 {
		return RecoveryWALRecord{}, ErrWALKeyInvalid
	}
	if w.readOnly.Load() {
		return RecoveryWALRecord{}, ErrWALReadOnly
	}
	if strings.TrimSpace(rec.SessionID) == "" {
		return RecoveryWALRecord{}, errors.New("session_id required")
	}
	if len(rec.Summary) > protocol.MaxSummaryBytes {
		return RecoveryWALRecord{}, errors.New("WAL summary exceeds MaxSummaryBytes")
	}
	unlock, err := w.lockSerialized()
	if err != nil {
		return RecoveryWALRecord{}, err
	}
	defer unlock()

	// F2-03: verify HWM session binding BEFORE replay/mutation so another session's
	// HWM can never be overwritten!
	if hwm, hwmExists, hwmErr := readVerifiedHWM(w.path, w.key); hwmErr != nil {
		return RecoveryWALRecord{}, fmt.Errorf("%w: %v", ErrWALCorruptOrMissing, hwmErr)
	} else if hwmExists && hwm != nil && hwm.SessionID != rec.SessionID {
		return RecoveryWALRecord{}, ErrWALSessionMismatch
	}

	replay := ReplayRecoveryWAL(w.path, w.key, 0)
	if replay.AntiRollbackFailed || replay.TailTruncated || replay.State == protocol.RecoveryHalted {
		return RecoveryWALRecord{}, fmt.Errorf("%w: %s", ErrWALCorruptOrMissing, replay.Diagnostic)
	}
	if replay.SessionID != "" && replay.SessionID != rec.SessionID {
		return RecoveryWALRecord{}, ErrWALSessionMismatch
	}
	if rec.ClearEpoch < replay.LastClearEpoch {
		return RecoveryWALRecord{}, fmt.Errorf("%w: clear_epoch rollback %d < %d", ErrWALOrderViolation, rec.ClearEpoch, replay.LastClearEpoch)
	}
	if rec.Gen == 0 {
		if replay.LastGen == 0 {
			rec.Gen = 1
		} else {
			rec.Gen = replay.LastGen
		}
	}
	if err := validateTaskTransition(replay.Records, rec); err != nil {
		return RecoveryWALRecord{}, err
	}

	var prevMAC string
	if len(replay.Records) > 0 {
		last := replay.Records[len(replay.Records)-1]
		prevMAC = last.MAC
		if rec.Gen < last.Gen {
			return RecoveryWALRecord{}, fmt.Errorf("%w: got %d < %d", ErrWALGenRollback, rec.Gen, last.Gen)
		}
	}
	rec.Seq = replay.LastSeq + 1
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
	if len(line) > WALMaxRecordBytes {
		return RecoveryWALRecord{}, ErrWALCapacityExceeded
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
	if origSize+int64(len(line)) > WALMaxFileBytes {
		return RecoveryWALRecord{}, ErrWALCapacityExceeded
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
	if err := writeDurableHWM(w.path, w.key, rec.SessionID, rec.Gen, rec.Seq); err != nil {
		return RecoveryWALRecord{}, err
	}
	return rec, nil
}

type taskTrack struct {
	phase      protocol.DispatchPhase
	gen        uint64
	clearEpoch uint64
}

func isDispatchPhase(p protocol.DispatchPhase) bool {
	return p == protocol.PhaseIntentRecorded || p == protocol.PhaseDispatchStarted || p == protocol.PhaseReceiptSealed
}

func validateTaskTransition(prev []RecoveryWALRecord, next RecoveryWALRecord) error {
	states := make(map[string]taskTrack)
	for _, r := range prev {
		if r.TaskID != "" && isDispatchPhase(r.Phase) {
			states[r.TaskID] = taskTrack{phase: r.Phase, gen: r.Gen, clearEpoch: r.ClearEpoch}
		}
	}
	switch next.Phase {
	case protocol.PhaseIntentRecorded:
		if strings.TrimSpace(next.TaskID) == "" {
			return ErrWALOrderViolation
		}
		if _, exists := states[next.TaskID]; exists {
			return ErrWALOrderViolation
		}
	case protocol.PhaseDispatchStarted:
		tr, ok := states[next.TaskID]
		if strings.TrimSpace(next.TaskID) == "" || !ok || tr.phase != protocol.PhaseIntentRecorded || tr.gen != next.Gen || tr.clearEpoch != next.ClearEpoch {
			return ErrWALOrderViolation
		}
	case protocol.PhaseReceiptSealed:
		tr, ok := states[next.TaskID]
		if strings.TrimSpace(next.TaskID) == "" || !ok || tr.phase != protocol.PhaseDispatchStarted || tr.gen != next.Gen || tr.clearEpoch != next.ClearEpoch {
			return ErrWALOrderViolation
		}
	case PhaseSessionCleared, PhaseSessionForked, PhaseSessionRollback:
		// F2-01: session-level context events must never overwrite a task's dispatch state!
		if strings.TrimSpace(next.TaskID) != "" {
			return ErrWALOrderViolation
		}
	default:
		return ErrWALOrderViolation
	}
	return nil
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

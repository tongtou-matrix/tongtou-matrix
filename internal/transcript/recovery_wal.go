package transcript

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	walVersion = 2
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
	Version             int                    `json:"version"`
	CommandID           string                 `json:"command_id,omitempty"`
	RequestDigest       string                 `json:"request_digest,omitempty"`
	Infrastructure      bool                   `json:"infrastructure,omitempty"`
	ResultDigest        string                 `json:"result_digest,omitempty"`
	Verified            bool                   `json:"verified,omitempty"`
	CrashID             string                 `json:"crash_id,omitempty"`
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
	Commands           map[string]CommandState
	uncommittedSeal    bool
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
	// A different domain also makes pre-v2 readers reject the first new
	// record even when they silently ignore unfamiliar JSON fields.
	rec.MAC = ""
	canon, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	m.Write([]byte("recovery-wal.v2\x00"))
	m.Write(canon)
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
	canonical, err := json.Marshal(h)
	if err != nil || !bytes.Equal(raw, append(canonical, '\n')) {
		return nil, true, ErrWALCorruptOrMissing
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
	f, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := brand.SyncFile(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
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
	pm := procMutexForWAL(w.path)
	pm.Lock()
	defer pm.Unlock()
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

// transact serializes replay, claim and writes across handles/processes.
// The lock must never be held across an external call.
func (w *RecoveryWAL) transact(session string, fn func(*WALReplayResult) error) error {
	if w == nil {
		return ErrWALKeyInvalid
	}
	if strings.TrimSpace(session) == "" || !utf8.ValidString(session) {
		return ErrWALSessionMismatch
	}
	if w.readOnly.Load() {
		return ErrWALReadOnly
	}
	unlock, err := w.lockSerialized()
	if err != nil {
		return err
	}
	defer unlock()
	if len(w.key) != 32 {
		return ErrWALKeyInvalid
	}
	// Check the persisted binding even when the WAL has been deleted.
	if h, ok, err := readVerifiedHWM(w.path, w.key); err != nil {
		return fmt.Errorf("%w: %v", ErrWALCorruptOrMissing, err)
	} else if ok && h.SessionID != session {
		return ErrWALSessionMismatch
	}
	rep := ReplayRecoveryWAL(w.path, w.key, 0)
	if rep.AntiRollbackFailed || rep.TailTruncated || rep.State == protocol.RecoveryHalted {
		return fmt.Errorf("%w: %s", ErrWALCorruptOrMissing, rep.Diagnostic)
	}
	if rep.SessionID != "" && rep.SessionID != session {
		return ErrWALSessionMismatch
	}
	if rep.Commands == nil {
		rep.Commands = make(map[string]CommandState)
	}
	return fn(&rep)
}

// AppendDurable accepts context events and legacy intent/start bookkeeping.
// Only ExecuteCommand can seal a result or advance a claimed command.
func (w *RecoveryWAL) AppendDurable(rec RecoveryWALRecord) (out RecoveryWALRecord, err error) {
	err = w.transact(rec.SessionID, func(rep *WALReplayResult) error {
		if rec.Version != 0 && rec.Version != walVersion || rec.CommandID != "" || rec.RequestDigest != "" || rec.Infrastructure {
			return ErrWALOrderViolation
		}
		if rec.Gen == 0 {
			rec.Gen = max(rep.LastGen, 1)
		}
		switch rec.Phase {
		case protocol.PhaseIntentRecorded, protocol.PhaseDispatchStarted:
			cmd := legacyIntent(rec.SessionID, rec.TaskID, rec.WorktreeFingerprint, rec.Summary, rec.Gen, rec.ClearEpoch)
			rec.CommandID = cmd.CommandID
			var e error
			rec.RequestDigest, e = cmd.RequestDigest()
			if e != nil {
				return e
			}
		case PhaseSessionCleared:
			if rec.ClearEpoch <= rep.LastClearEpoch {
				return ErrWALOrderViolation
			}
		case PhaseSessionForked, PhaseSessionRollback:
		default:
			return ErrWALOrderViolation
		}
		if e := w.appendLocked(rep, rec); e != nil {
			return e
		}
		out = rep.Records[len(rep.Records)-1]
		return nil
	})
	return out, err
}

func (w *RecoveryWAL) appendLocked(rep *WALReplayResult, rec RecoveryWALRecord) error {
	if w.readOnly.Load() {
		return ErrWALReadOnly
	}
	// Never let a later HWM advance promote an interrupted seal to success.
	if rep.uncommittedSeal && (rec.Phase != protocol.PhaseUnknown || rec.CommandID != rep.Records[len(rep.Records)-1].CommandID) {
		if err := w.persistLocked(rep, unknownRecord(rep.Records[len(rep.Records)-1])); err != nil {
			return err
		}
	}
	return w.persistLocked(rep, rec)
}

func (w *RecoveryWAL) persistLocked(rep *WALReplayResult, rec RecoveryWALRecord) error {
	if rec.ClearEpoch < rep.LastClearEpoch {
		return ErrWALOrderViolation
	}
	if rec.Gen < rep.LastGen {
		return ErrWALGenRollback
	}
	rec.Version = walVersion
	rec.Seq = rep.LastSeq + 1
	rec.PrevMAC = ""
	if len(rep.Records) > 0 {
		rec.PrevMAC = rep.Records[len(rep.Records)-1].MAC
	}
	if rec.RecordedAtUnix == 0 {
		rec.RecordedAtUnix = time.Now().UTC().Unix()
	}
	state, err := transition(rep, rec)
	if err != nil {
		return err
	}
	mac, err := computeWALRecordMAC(w.key, rec)
	if err != nil {
		return err
	}
	rec.MAC = hex.EncodeToString(mac)
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := w.writeLine(append(line, '\n')); err != nil {
		return err
	}
	rep.track(rec, state)
	rep.uncommittedSeal = rec.Phase == protocol.PhaseReceiptSealed
	if err := brand.SyncDir(filepath.Dir(w.path)); err != nil {
		return err
	}
	if err := writeDurableHWM(w.path, w.key, rec.SessionID, rec.Gen, rec.Seq); err != nil {
		return err
	}
	rep.uncommittedSeal = false
	return nil
}

// The caller holds the WAL lock through append and any rollback. On Windows
// O_APPEND removes FILE_WRITE_DATA, so Truncate cannot undo a failed flush.
func openWALAppend(path string, created bool, origSize int64) (*os.File, error) {
	if created {
		return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	}
	if runtime.GOOS != "windows" {
		return os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	end, err := f.Seek(0, io.SeekEnd)
	if err == nil && end != origSize {
		err = errors.New("WAL size changed before append")
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func (w *RecoveryWAL) writeLine(line []byte) error {
	if len(line) > WALMaxRecordBytes {
		return ErrWALCapacityExceeded
	}

	st, stErr := os.Lstat(w.path)
	if stErr != nil && !errors.Is(stErr, os.ErrNotExist) {
		return fmt.Errorf("inspect WAL: %w", stErr)
	}
	created := errors.Is(stErr, os.ErrNotExist)
	var origSize int64
	if !created {
		if !st.Mode().IsRegular() {
			return errors.New("WAL path is not a regular file")
		}
		origSize = st.Size()
	}
	if origSize+int64(len(line)) > WALMaxFileBytes {
		return ErrWALCapacityExceeded
	}
	f, err := openWALAppend(w.path, created, origSize)
	if err != nil {
		return err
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
		return rollback(err)
	}
	if err := brand.SyncFile(f); err != nil {
		return rollback(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return nil
}

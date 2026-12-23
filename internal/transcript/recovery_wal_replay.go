package transcript

import (
	"bufio"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// ReplayRecoveryWAL replays path using expectedMinGen without filtering session_id.
func ReplayRecoveryWAL(path string, key []byte, expectedMinGen uint64) WALReplayResult {
	return ReplayRecoveryWALForSession(path, key, "", expectedMinGen)
}

// ReplayRecoveryWALForSession verifies HMAC chain, session binding, task
// transitions, persisted high-water mark, and expectedMinGen precedence over
// tail truncation (F2-01 / F2-03 / T-R-01).
func ReplayRecoveryWALForSession(path string, key []byte, expectedSession string, expectedMinGen uint64) WALReplayResult {
	if len(key) != 32 {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: ErrWALKeyInvalid.Error()}
	}
	hwm, hwmExists, hwmErr := readVerifiedHWM(path, key)
	if hwmErr != nil {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: hwmErr.Error()}
	}
	effectiveMinGen := expectedMinGen
	var effectiveMinSeq uint64
	if hwmExists && hwm != nil {
		if expectedSession != "" && hwm.SessionID != expectedSession {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: ErrWALSessionMismatch.Error()}
		}
		if hwm.MaxGen > effectiveMinGen {
			effectiveMinGen = hwm.MaxGen
		}
		effectiveMinSeq = hwm.MaxSeq
	}

	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if effectiveMinGen > 0 || hwmExists {
			return WALReplayResult{
				State:              protocol.RecoveryHalted,
				AntiRollbackFailed: true,
				Diagnostic:         "WAL missing while expected generation or high-water mark exists (anti-rollback)",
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
		if effectiveMinGen > 0 || hwmExists {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "empty WAL violates anti-rollback floor"}
		}
		return WALReplayResult{State: protocol.RecoveryClean}
	}

	tailTruncated := false
	if raw[len(raw)-1] != '\n' {
		tailTruncated = true
		if idx := strings.LastIndexByte(string(raw), '\n'); idx >= 0 {
			raw = raw[:idx+1]
		} else {
			if effectiveMinGen > 0 || hwmExists {
				return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "WAL truncated below trusted generation floor"}
			}
			return WALReplayResult{State: protocol.RecoveryUnknown, TailTruncated: true, Diagnostic: "WAL tail truncated on first record; dispatch state unconfirmed"}
		}
	}

	var lines []string
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 0, 64*1024), WALMaxRecordBytes)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: err.Error()}
	}

	var out WALReplayResult
	out.TailTruncated = tailTruncated
	var prevMAC string
	taskPhases := make(map[string]protocol.DispatchPhase)

	for i, line := range lines {
		var r RecoveryWALRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			if i == len(lines)-1 && !tailTruncated {
				if out.LastGen < effectiveMinGen || out.LastSeq < effectiveMinSeq {
					return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, LastGen: out.LastGen, Diagnostic: "WAL generation/seq below floor before malformed tail"}
				}
				out.TailTruncated = true
				out.State = protocol.RecoveryUnknown
				out.Diagnostic = "WAL tail JSON corrupted mid-write; dispatch state unconfirmed"
				return out
			}
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "malformed interior WAL record"}
		}
		if r.Seq != uint64(i+1) || r.Gen < out.LastGen || r.ClearEpoch < out.LastClearEpoch || r.PrevMAC != prevMAC {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "WAL sequence, generation, clear_epoch, or prev_mac chain broken"}
		}
		if out.SessionID == "" {
			out.SessionID = r.SessionID
		} else if r.SessionID != out.SessionID {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: ErrWALSessionMismatch.Error()}
		}
		if expectedSession != "" && r.SessionID != expectedSession {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: ErrWALSessionMismatch.Error()}
		}
		if err := validateTaskTransition(out.Records, r); err != nil {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: err.Error()}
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
		if r.TaskID != "" && isDispatchPhase(r.Phase) {
			taskPhases[r.TaskID] = r.Phase
		}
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

	if out.LastGen < effectiveMinGen || out.LastSeq < effectiveMinSeq {
		return WALReplayResult{
			State:              protocol.RecoveryHalted,
			AntiRollbackFailed: true,
			LastGen:            out.LastGen,
			Diagnostic:         fmt.Sprintf("WAL generation/seq rollback: gen=%d<%d seq=%d<%d", out.LastGen, effectiveMinGen, out.LastSeq, effectiveMinSeq),
		}
	}
	for _, ph := range taskPhases {
		if ph == protocol.PhaseDispatchStarted {
			out.UnresolvedDispatch = true
		} else if ph == protocol.PhaseIntentRecorded {
			out.PendingIntent = true
		}
	}
	if tailTruncated {
		out.State = protocol.RecoveryUnknown
		out.Diagnostic = "WAL tail truncated mid-write; cannot confirm whether external dispatch started"
		return out
	}
	if out.UnresolvedDispatch {
		out.State = protocol.RecoveryUnknown
		out.Diagnostic = "unresolved dispatch_started without sealed receipt"
	} else if out.PendingIntent {
		out.State = protocol.RecoveryPending
		out.Diagnostic = "intent_recorded persisted without dispatch_started"
	} else {
		out.State = protocol.RecoveryClean
	}
	return out
}

package transcript

import (
	"bytes"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"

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
		expectedSession = hwm.SessionID
	}
	out := readWAL(path, key, expectedSession, effectiveMinGen > 0 || hwmExists)
	if out.AntiRollbackFailed {
		return out
	}
	if out.LastGen < effectiveMinGen || out.LastSeq < effectiveMinSeq {
		return WALReplayResult{
			State:              protocol.RecoveryHalted,
			AntiRollbackFailed: true,
			LastGen:            out.LastGen,
			Diagnostic:         fmt.Sprintf("WAL generation/seq rollback: gen=%d<%d seq=%d<%d", out.LastGen, effectiveMinGen, out.LastSeq, effectiveMinSeq),
		}
	}
	return out.classify(effectiveMinSeq)
}

func readWAL(path string, key []byte, session string, hasFloor bool) WALReplayResult {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if hasFloor {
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
		if hasFloor {
			return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "empty WAL violates anti-rollback floor"}
		}
		return WALReplayResult{State: protocol.RecoveryClean}
	}

	tailTruncated := false
	if raw[len(raw)-1] != '\n' {
		tailTruncated = true
		if idx := bytes.LastIndexByte(raw, '\n'); idx >= 0 {
			raw = raw[:idx+1]
		} else {
			if hasFloor {
				return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: "WAL truncated below trusted generation floor"}
			}
			return WALReplayResult{State: protocol.RecoveryUnknown, TailTruncated: true, Diagnostic: "WAL tail truncated on first record; dispatch state unconfirmed"}
		}
	}

	return replayLines(raw, key, session, tailTruncated)
}

func replayLines(raw, key []byte, session string, tailTruncated bool) WALReplayResult {
	out := WALReplayResult{TailTruncated: tailTruncated, Commands: make(map[string]CommandState)}
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte{'\n'})
		raw = rest
		if len(line)+1 > WALMaxRecordBytes {
			return haltedWAL(ErrWALCapacityExceeded)
		}
		var r RecoveryWALRecord
		if err := json.Unmarshal(line, &r); err != nil {
			if len(raw) == 0 && !tailTruncated && !json.Valid(line) {
				out.TailTruncated = true
				break
			}
			return haltedWAL(err)
		}
		if err := out.verifyRecord(line, r, key, session); err != nil {
			return haltedWAL(err)
		}
	}
	return out
}

func haltedWAL(err error) WALReplayResult {
	return WALReplayResult{State: protocol.RecoveryHalted, AntiRollbackFailed: true, Diagnostic: err.Error()}
}

func (out *WALReplayResult) verifyRecord(line []byte, r RecoveryWALRecord, key []byte, session string) error {
	// Unknown versions, duplicate fields and lossy decoding all stop writes.
	// In particular, a v1 transport ACK cannot become a verified result.
	canonical, err := json.Marshal(r)
	if err != nil || r.Version != walVersion || !bytes.Equal(canonical, line) {
		return errors.New("unsupported or noncanonical WAL record; preserve original")
	}
	var prevMAC string
	if len(out.Records) > 0 {
		prevMAC = out.Records[len(out.Records)-1].MAC
	}
	if r.Seq != out.LastSeq+1 || r.Gen < out.LastGen || r.ClearEpoch < out.LastClearEpoch || r.PrevMAC != prevMAC {
		return errors.New("WAL sequence, generation, clear_epoch, or prev_mac chain broken")
	}
	if (out.SessionID != "" && r.SessionID != out.SessionID) || (session != "" && r.SessionID != session) {
		return ErrWALSessionMismatch
	}
	got, dErr := hex.DecodeString(r.MAC)
	want, cErr := computeWALRecordMAC(key, r)
	if dErr != nil || cErr != nil || !hmac.Equal(got, want) {
		return ErrWALCorruptOrMissing
	}
	state, err := transition(out, r)
	if err != nil {
		return err
	}
	out.SessionID = r.SessionID
	out.track(r, state)
	return nil
}

func (out WALReplayResult) classify(effectiveMinSeq uint64) WALReplayResult {
	if out.LastSeq > effectiveMinSeq && len(out.Records) > 0 {
		last := out.Records[len(out.Records)-1]
		if last.Phase == protocol.PhaseReceiptSealed {
			out.uncommittedSeal = true
			state := out.Commands[last.CommandID]
			state.Phase, state.ResultDigest = protocol.PhaseUnknown, ""
			out.Commands[last.CommandID] = state
		}
	}
	for _, state := range out.Commands {
		if state.Phase == protocol.PhaseUnknown {
			out.UnresolvedDispatch = true
		} else if state.Phase == protocol.PhaseIntentRecorded && state.origin.ClearEpoch == out.LastClearEpoch {
			// A clear retires undispatched work. Unknown effects above
			// still require reconciliation across the clear boundary.
			out.PendingIntent = true
		}
	}
	if out.TailTruncated {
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

package transcript

import (
	"errors"
	"fmt"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var (
	// ErrTransportOnly reports successful submission without a verifiable
	// outcome. ExecuteCommand persists unknown and returns any storage error.
	ErrTransportOnly   = errors.New("legacy transport completed without a result")
	ErrCommandConflict = errors.New("command_id already bound to another request")
	ErrResultUnknown   = errors.New("command result unconfirmed")
)

// DispatchCommand must use the supplied request and verify provider finality.
type DispatchCommand func(protocol.CommandIntent) (protocol.ResultReceipt, error)

func intentRecord(c protocol.CommandIntent) (RecoveryWALRecord, error) {
	d, err := c.RequestDigest()
	return RecoveryWALRecord{
		SessionID: c.SessionID, TaskID: c.TaskID, CommandID: c.CommandID, RequestDigest: d,
		Gen: c.Gen, ClearEpoch: c.ClearEpoch, Infrastructure: c.Infrastructure,
		WorktreeFingerprint: c.WorktreeFingerprint, Phase: protocol.PhaseIntentRecorded,
	}, err
}

func unknownRecord(r RecoveryWALRecord) RecoveryWALRecord {
	r.Phase, r.ResultDigest, r.Verified, r.RecordedAtUnix = protocol.PhaseUnknown, "", false, 0
	return r
}

// ExecuteCommand claims an ID once per session WAL. Duplicates observe the
// existing state (including pending or unknown) without waiting for I/O at
// the provider. Only the winning caller receives the request for dispatch.
func (w *RecoveryWAL) ExecuteCommand(c protocol.CommandIntent, fn DispatchCommand) (CommandState, error) {
	return w.execute(c, fn, false)
}

// RetryInfrastructure consumes the sole durable retry allowance before
// attempting start. It can only resume an explicitly classified, pending
// infrastructure intent. No result, timeout or restart implies permission.
func (w *RecoveryWAL) RetryInfrastructure(c protocol.CommandIntent, fn DispatchCommand) (CommandState, error) {
	return w.execute(c, fn, true)
}

func (w *RecoveryWAL) execute(c protocol.CommandIntent, fn DispatchCommand, retry bool) (CommandState, error) {
	var state CommandState
	if fn == nil {
		return state, errors.New("dispatch function required")
	}
	r, err := intentRecord(c)
	if err != nil {
		return state, err
	}
	claimed := false
	err = w.transact(c.SessionID, func(rep *WALReplayResult) error {
		// Cache hits bypass persistLocked. Never return a pre-clear result
		// as the active command, even when its original digest matches.
		if c.ClearEpoch < rep.LastClearEpoch {
			return ErrWALOrderViolation
		}
		var exists bool
		state, exists = rep.Commands[c.CommandID]
		if exists && state.RequestDigest != r.RequestDigest {
			return ErrCommandConflict
		}
		if retry {
			if !exists || !c.Infrastructure || !state.canStart() || state.RetryUsed {
				return ErrWALOrderViolation
			}
			r.Phase = protocol.PhaseInfrastructureRetry
		} else if exists {
			return nil
		}
		if err := w.appendLocked(rep, r); err != nil {
			state = w.replayState(r)
			return fmt.Errorf("persist %s: %w", r.Phase, err)
		}
		state = rep.Commands[c.CommandID]
		r.Phase = protocol.PhaseDispatchStarted
		if err := w.appendLocked(rep, r); err != nil {
			state = w.replayState(r)
			return fmt.Errorf("persist dispatch_started: %w", err)
		}
		claimed = true
		state = rep.Commands[c.CommandID]
		return nil
	})
	if err != nil || !claimed {
		return state, err
	}
	// Panic or process death here leaves a durable, non-retryable unknown.
	receipt, callErr := fn(c)
	return w.finish(r, state, receipt, callErr)
}

// Storage failures may occur after the WAL append. Read the actual phase
// under the same lock instead of implying that retry is safe.
func (w *RecoveryWAL) replayState(r RecoveryWALRecord) CommandState {
	return ReplayRecoveryWALForSession(w.path, w.key, r.SessionID, 0).Commands[r.CommandID]
}

func (w *RecoveryWAL) finish(r RecoveryWALRecord, state CommandState, receipt protocol.ResultReceipt, callErr error) (CommandState, error) {
	if callErr == nil {
		callErr = receipt.Validate(r.CommandID, r.RequestDigest)
	}
	err := w.transact(r.SessionID, func(rep *WALReplayResult) error {
		current, ok := rep.Commands[r.CommandID]
		if !ok || current.RequestDigest != r.RequestDigest {
			return ErrCommandConflict
		}
		state = current
		r.Gen, r.ClearEpoch = rep.LastGen, rep.LastClearEpoch
		sameEpoch := r.Gen == current.origin.Gen && r.ClearEpoch == current.origin.ClearEpoch
		if callErr != nil {
			// The durable start already replays as unknown. A stale
			// failure must not refresh the current recovery baseline.
			if !current.awaiting || !sameEpoch {
				return nil
			}
			return w.appendLocked(rep, unknownRecord(r))
		}
		r.ResultDigest, r.Verified = receipt.ResultDigest, true
		r.Phase = protocol.PhaseReceiptSealed
		if !current.awaiting || !sameEpoch {
			r.Phase = protocol.PhaseLateEvidence
		}
		if err := w.appendLocked(rep, r); err != nil {
			// Only compensate a known full line. After a failed write or
			// Close the offset is uncertain. A bare start or an uncommitted
			// receipt already replays as unknown.
			if rep.uncommittedSeal && r.Phase == protocol.PhaseReceiptSealed {
				return errors.Join(err, w.appendLocked(rep, unknownRecord(r)))
			}
			return err
		}
		state = rep.Commands[r.CommandID]
		return nil
	})
	if callErr == ErrTransportOnly && err == nil {
		return state, nil
	}
	if callErr != nil || err != nil {
		return state, errors.Join(ErrResultUnknown, callErr, err)
	}
	return state, nil
}

// RecordRecoveryCrash is called by the supervisor with a stable identifier
// for a failed recovery attempt. Re-reporting an attempt is idempotent.
// The second distinct failure appends only a queue stop, never a new effect.
func (w *RecoveryWAL) RecordRecoveryCrash(c protocol.CommandIntent, crashID string) error {
	r, err := intentRecord(c)
	if err != nil {
		return err
	}
	return w.RecordRecoveryCrashByID(c.SessionID, c.CommandID, r.RequestDigest, crashID)
}

// RecordRecoveryCrashByID lets a supervisor report a failed attempt without
// retaining the private request body. The MAC-verified origin is authoritative.
func (w *RecoveryWAL) RecordRecoveryCrashByID(session, id, digest, crashID string) error {
	return w.auditCommand(session, id, digest, func(s CommandState, r *RecoveryWALRecord) error {
		if crashID == "" {
			return ErrWALOrderViolation
		}
		if s.QueueHalted || s.FirstCrashID == crashID {
			return nil
		}
		r.Phase, r.CrashID = protocol.PhaseRecoveryCrash, crashID
		if s.FirstCrashID != "" {
			r.Phase = protocol.PhaseHalted
		}
		return nil
	})
}

// AppendLateEvidence cannot seal a result, restart a queue or call a provider.
func (w *RecoveryWAL) AppendLateEvidence(c protocol.CommandIntent, receipt protocol.ResultReceipt) error {
	r, err := intentRecord(c)
	if err != nil {
		return err
	}
	if err := receipt.Validate(c.CommandID, r.RequestDigest); err != nil {
		return err
	}
	return w.AppendLateEvidenceByID(c.SessionID, receipt)
}

// AppendLateEvidenceByID reconciles a verified late result against its original
// command in the WAL, even after process restart.
func (w *RecoveryWAL) AppendLateEvidenceByID(session string, receipt protocol.ResultReceipt) error {
	return w.auditCommand(session, receipt.CommandID, receipt.RequestDigest, func(_ CommandState, r *RecoveryWALRecord) error {
		if err := receipt.Validate(r.CommandID, r.RequestDigest); err != nil {
			return err
		}
		r.Phase, r.ResultDigest, r.Verified = protocol.PhaseLateEvidence, receipt.ResultDigest, true
		return nil
	})
}

func (w *RecoveryWAL) auditCommand(session, id, digest string, update func(CommandState, *RecoveryWALRecord) error) error {
	return w.transact(session, func(rep *WALReplayResult) error {
		s, ok := rep.Commands[id]
		if !ok {
			return ErrWALOrderViolation
		}
		if s.RequestDigest != digest {
			return ErrCommandConflict
		}
		r := s.origin
		r.Gen, r.ClearEpoch, r.Phase, r.RecordedAtUnix = rep.LastGen, rep.LastClearEpoch, "", 0
		if err := update(s, &r); err != nil {
			return err
		}
		if r.Phase == "" || (r.Phase == protocol.PhaseLateEvidence && rep.hasEvidence(id, r.ResultDigest)) {
			return nil
		}
		return w.appendLocked(rep, r)
	})
}

func (rep *WALReplayResult) hasEvidence(id, digest string) bool {
	for i := len(rep.Records) - 1; i >= 0; i-- {
		r := rep.Records[i]
		if r.CommandID != id {
			continue
		}
		if r.Phase == protocol.PhaseHalted {
			break
		}
		if r.Phase == protocol.PhaseLateEvidence && r.ResultDigest == digest {
			return true
		}
	}
	return false
}

func legacyIntent(session, task, fp, summary string, gen, epoch uint64) protocol.CommandIntent {
	return protocol.CommandIntent{SessionID: session, TaskID: task, CommandID: task, Gen: gen, ClearEpoch: epoch,
		WorktreeFingerprint: fp, Target: "legacy", Payload: "legacy\x00" + summary}
}

// ExecuteGuardedDispatch retains transport-only compatibility. The task ID
// identifies one effect and summary must describe the entire request. A nil
// return reports transport completion only. Recovery stays unknown. New
// callers must use ExecuteCommand for independent IDs and verified outcomes.
func (w *RecoveryWAL) ExecuteGuardedDispatch(sessionID, taskID, worktreeFP, summary string, gen, clearEpoch uint64, dispatchFn func() error) error {
	if dispatchFn == nil || len(summary) > protocol.MaxSummaryBytes {
		return ErrWALOrderViolation
	}
	c := legacyIntent(sessionID, taskID, worktreeFP, summary, gen, clearEpoch)
	_, err := w.ExecuteCommand(c, func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
		if err := dispatchFn(); err != nil {
			return protocol.ResultReceipt{}, err
		}
		return protocol.ResultReceipt{}, ErrTransportOnly
	})
	return err
}

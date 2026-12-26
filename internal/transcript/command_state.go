package transcript

import (
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// CommandState projects the effect separately from the recovery queue.
// A durable start without a verified result is already unknown on replay.
// Neither stopping the queue nor recording evidence resolves that uncertainty.
type CommandState struct {
	Phase         protocol.DispatchPhase
	RequestDigest string
	ResultDigest  string
	QueueHalted   bool
	RetryUsed     bool
	FirstCrashID  string
	origin        RecoveryWALRecord
	awaiting      bool
}

func validDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validRecord(r RecoveryWALRecord) bool {
	if r.Version != walVersion || r.Gen == 0 || len(r.Summary) > protocol.MaxSummaryBytes {
		return false
	}
	for _, s := range []string{r.SessionID, r.TaskID, r.WorktreeFingerprint, r.BranchID, r.Summary, r.CommandID, r.CrashID} {
		if !utf8.ValidString(s) {
			return false
		}
	}
	if strings.TrimSpace(r.SessionID) == "" {
		return false
	}
	switch r.Phase {
	case protocol.PhaseReceiptSealed, protocol.PhaseLateEvidence:
		return r.Verified && validDigest(r.ResultDigest) && r.CrashID == ""
	case protocol.PhaseRecoveryCrash, protocol.PhaseHalted:
		return !r.Verified && r.ResultDigest == "" && strings.TrimSpace(r.CrashID) != ""
	default:
		return !r.Verified && r.ResultDigest == "" && r.CrashID == ""
	}
}

// transition is shared by the live writer and replay. It has no side effects.
func transition(rep *WALReplayResult, r RecoveryWALRecord) (CommandState, error) {
	var zero CommandState
	if !validRecord(r) {
		return zero, ErrWALOrderViolation
	}
	switch r.Phase {
	case PhaseSessionCleared, PhaseSessionForked, PhaseSessionRollback:
		if r.TaskID != "" || r.CommandID != "" || r.RequestDigest != "" || r.Infrastructure {
			return zero, ErrWALOrderViolation
		}
		return zero, nil
	}
	if strings.TrimSpace(r.TaskID) == "" || strings.TrimSpace(r.CommandID) == "" || !validDigest(r.RequestDigest) {
		return zero, ErrWALOrderViolation
	}
	s, found := rep.Commands[r.CommandID]
	if !found {
		if r.Phase != protocol.PhaseIntentRecorded {
			return zero, ErrWALOrderViolation
		}
		return CommandState{Phase: r.Phase, RequestDigest: r.RequestDigest, origin: r}, nil
	}
	if s.RequestDigest != r.RequestDigest {
		return zero, ErrWALOrderViolation
	}
	o := s.origin
	if r.TaskID != o.TaskID || r.Infrastructure != o.Infrastructure || r.WorktreeFingerprint != o.WorktreeFingerprint ||
		r.BranchID != o.BranchID || r.Summary != o.Summary {
		return zero, ErrWALOrderViolation
	}
	if !s.advance(rep, r) {
		return zero, ErrWALOrderViolation
	}
	return s, nil
}

func (s *CommandState) advance(rep *WALReplayResult, r RecoveryWALRecord) bool {
	sameEpoch := r.Gen == s.origin.Gen && r.ClearEpoch == s.origin.ClearEpoch
	switch r.Phase {
	case protocol.PhaseInfrastructureRetry:
		if !sameEpoch || !r.Infrastructure || s.RetryUsed || !s.canStart() {
			return false
		}
		s.RetryUsed = true
	case protocol.PhaseDispatchStarted:
		if !sameEpoch || !s.canStart() {
			return false
		}
		s.Phase, s.awaiting = protocol.PhaseUnknown, true
	case protocol.PhaseReceiptSealed:
		if !sameEpoch || !s.awaiting || s.QueueHalted {
			return false
		}
		s.Phase, s.ResultDigest, s.awaiting = r.Phase, r.ResultDigest, false
	case protocol.PhaseUnknown:
		// A failed metadata commit may leave an intact receipt line. Only
		// the immediately adjacent compensation can invalidate that seal.
		last := rep.Records[len(rep.Records)-1]
		if !s.awaiting && !(last.Phase == protocol.PhaseReceiptSealed && last.CommandID == r.CommandID) {
			return false
		}
		s.Phase, s.ResultDigest, s.awaiting = r.Phase, "", false
	default:
		return s.audit(r)
	}
	return true
}

func (s CommandState) canStart() bool {
	return s.Phase == protocol.PhaseIntentRecorded && !s.QueueHalted
}

func (s *CommandState) audit(r RecoveryWALRecord) bool {
	if s.Phase == protocol.PhaseReceiptSealed {
		return false
	}
	switch r.Phase {
	case protocol.PhaseRecoveryCrash:
		if s.FirstCrashID != "" {
			return false
		}
		s.FirstCrashID = r.CrashID
	case protocol.PhaseHalted:
		if s.QueueHalted || s.FirstCrashID == "" || s.FirstCrashID == r.CrashID {
			return false
		}
		s.QueueHalted = true
	case protocol.PhaseLateEvidence:
		if s.Phase != protocol.PhaseUnknown {
			return false
		}
	default:
		return false
	}
	s.awaiting = false
	return true
}

func (rep *WALReplayResult) track(r RecoveryWALRecord, state CommandState) {
	rep.Records = append(rep.Records, r)
	rep.LastSeq, rep.LastGen = r.Seq, r.Gen
	if r.CommandID != "" {
		rep.Commands[r.CommandID] = state
	}
	if r.ClearEpoch > rep.LastClearEpoch {
		rep.Cleared = true
		rep.LastClearEpoch = r.ClearEpoch
	}
	switch r.Phase {
	case PhaseSessionCleared:
		rep.Cleared = true
	case PhaseSessionForked:
		rep.Forked = true
	case PhaseSessionRollback:
		rep.RolledBack = true
	case protocol.PhaseRecoveryCrash, protocol.PhaseHalted, protocol.PhaseLateEvidence:
		// Audit events must not refresh a resume deadline or drift baseline.
		return
	}
	if r.WorktreeFingerprint != "" {
		rep.LastFingerprint = r.WorktreeFingerprint
	}
	rep.LastRecordedAtUnix = r.RecordedAtUnix
}

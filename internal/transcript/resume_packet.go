package transcript

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// RecoveryEvalInput bundles all §6.2/§6.4 recovery inputs for one session.
type RecoveryEvalInput struct {
	SessionID            string
	WALPath              string
	WALKey               []byte
	ExpectedMinGen       uint64
	WorktreeDir          string
	DriftBudget          DriftScanBudget
	ResumeWindow         time.Duration
	Now                  func() time.Time
	VersionBackDetected  bool
	HighSchemaReadOnly   bool
	ExternalHaltedReason string
	SummaryHint          string
	EventSeq             uint64
}

// RecoveryEvalResult is the complete, validated output of §6.2/§6.4 recovery.
type RecoveryEvalResult struct {
	Decision            protocol.RecoveryDecision
	WAL                 WALReplayResult
	Drift               DriftScanResult
	ResumePacket        *protocol.ResumePacketV1
	Event               ipc.EventEnvelope
	RollbackTouchesDisk bool // ALWAYS false per §6.2/§6.4
	ReadOnlySelfGuard   bool // true on version_back / high-schema / Halted
	SameDiskNote        string
}

// EvaluateSessionRecovery replays the WAL, executes bounded drift scanning,
// composes all hit states using frozen Baseline B contracts, and produces a
// validated ResumePacketV1 + IPC EventEnvelope (Plan V3.6 §6.1–§6.5).
func EvaluateSessionRecovery(in RecoveryEvalInput) (RecoveryEvalResult, error) {
	if strings.TrimSpace(in.SessionID) == "" {
		return RecoveryEvalResult{}, errors.New("session_id required")
	}
	nowFn := in.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	walRes := ReplayRecoveryWAL(in.WALPath, in.WALKey, in.ExpectedMinGen)
	var hits []protocol.RecoveryState
	if in.ExternalHaltedReason != "" {
		hits = append(hits, protocol.RecoveryHalted)
	}
	if walRes.State != "" && walRes.State != protocol.RecoveryClean {
		hits = append(hits, walRes.State)
	}
	if in.VersionBackDetected || in.HighSchemaReadOnly {
		hits = append(hits, protocol.RecoveryVersionBack)
	}
	if walRes.Forked {
		hits = append(hits, protocol.RecoveryForked)
	}
	if walRes.Cleared {
		hits = append(hits, protocol.RecoveryCleared)
	}
	if walRes.RolledBack {
		hits = append(hits, protocol.RecoveryRollback)
	}
	if in.ResumeWindow > 0 && walRes.LastRecordedAtUnix > 0 {
		age := now.Sub(time.Unix(walRes.LastRecordedAtUnix, 0).UTC())
		if age > in.ResumeWindow {
			hits = append(hits, protocol.RecoveryExpired)
		}
	}

	var driftRes DriftScanResult
	if in.WorktreeDir != "" {
		scan, sErr := ScanWorkspaceBounded(in.WorktreeDir, in.DriftBudget)
		if sErr != nil {
			hits = append(hits, protocol.RecoveryDriftUnverified)
		} else {
			driftRes = scan
			if scan.BudgetExceeded {
				hits = append(hits, protocol.RecoveryDriftUnverified)
			} else if walRes.LastFingerprint != "" && scan.Fingerprint != walRes.LastFingerprint {
				hits = append(hits, protocol.RecoveryDrift)
			}
		}
	}

	if len(hits) == 0 {
		hits = []protocol.RecoveryState{protocol.RecoveryClean}
	}

	dec, err := protocol.ResolveCompositeRecovery(hits)
	if err != nil {
		return RecoveryEvalResult{}, err
	}

	summary := strings.TrimSpace(in.SummaryHint)
	if summary == "" {
		summary = dec.HeadlineZH
	}
	if len(summary) > protocol.MaxSummaryBytes {
		summary = summary[:protocol.MaxSummaryBytes]
	}

	var pkt *protocol.ResumePacketV1
	if dec.PrimaryState != protocol.RecoveryClean {
		fp := driftRes.Fingerprint
		if fp == "" {
			fp = walRes.LastFingerprint
		}
		candidate := protocol.ResumePacketV1{
			SchemaVersion:       protocol.ResumePacketSchemaV1,
			SessionID:           in.SessionID,
			Generation:          walRes.LastGen,
			ClearEpoch:          walRes.LastClearEpoch,
			PrimaryState:        dec.PrimaryState,
			HitStates:           dec.HitStates,
			Prohibitions:        dec.Prohibitions,
			Summary:             summary,
			WorktreeFingerprint: fp,
			CreatedAt:           now,
		}
		if err := candidate.Validate(); err != nil {
			return RecoveryEvalResult{}, fmt.Errorf("build ResumePacket v1: %w", err)
		}
		pkt = &candidate
	}

	seq := in.EventSeq
	if seq == 0 {
		seq = 1
	}
	ev := ipc.EventEnvelope{
		SchemaVersion: ipc.EventSchemaV1,
		Seq:           seq,
		Kind:          ipc.EventRecoveryEvaluated,
		SessionID:     in.SessionID,
		PrimaryState:  dec.PrimaryState,
		Prohibitions:  dec.Prohibitions,
		Summary:       dec.HeadlineZH,
		OccurredAt:    now,
	}
	if err := ev.Validate(); err != nil {
		return RecoveryEvalResult{}, fmt.Errorf("build IPC recovery event: %w", err)
	}

	readOnly := dec.PrimaryState == protocol.RecoveryHalted ||
		slices.Contains(dec.Prohibitions, protocol.ProhibNoAutoWrite) ||
		slices.Contains(dec.Prohibitions, protocol.ProhibNoWrite) ||
		in.HighSchemaReadOnly

	return RecoveryEvalResult{
		Decision:            dec,
		WAL:                 walRes,
		Drift:               driftRes,
		ResumePacket:        pkt,
		Event:               ev,
		RollbackTouchesDisk: false,
		ReadOnlySelfGuard:   readOnly,
		SameDiskNote:        SameDiskRollbackNote,
	}, nil
}

// ReclassifyAfterFullRescan re-evaluates workspace drift after the user
// explicitly selects §6.4 ① ("完整重新扫描") and only reclassifies drift into
// clean or drift without clearing orthogonal prohibitions.
func ReclassifyAfterFullRescan(prev RecoveryEvalResult, fullScan DriftScanResult) (protocol.RecoveryDecision, error) {
	if fullScan.BudgetExceeded || fullScan.Fingerprint == "" {
		return protocol.RecoveryDecision{}, errors.New("full rescan did not produce a complete fingerprint")
	}
	var hits []protocol.RecoveryState
	for _, h := range prev.Decision.HitStates {
		if h == protocol.RecoveryDriftUnverified || h == protocol.RecoveryDrift || h == protocol.RecoveryClean {
			continue
		}
		hits = append(hits, h)
	}
	if prev.WAL.LastFingerprint != "" && fullScan.Fingerprint != prev.WAL.LastFingerprint {
		hits = append(hits, protocol.RecoveryDrift)
	}
	if len(hits) == 0 {
		hits = []protocol.RecoveryState{protocol.RecoveryClean}
	}
	return protocol.ResolveCompositeRecovery(hits)
}

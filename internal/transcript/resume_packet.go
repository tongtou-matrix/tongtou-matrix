package transcript

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type persistedStateMeta struct {
	SchemaVersion int    `json:"schema_version"`
	WriterVersion string `json:"writer_version"`
}

// InspectStateMetaForVersionBack reads a persisted state.meta.json to detect
// real foreign-writer or higher-schema conditions for T-R-07 / T-R-08 (Grok B2).
func InspectStateMetaForVersionBack(metaPath, currentWriter string, maxSchema int) (versionBack bool, highSchema bool, err error) {
	if strings.TrimSpace(metaPath) == "" {
		return false, false, nil
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return false, false, err
	}
	var m persistedStateMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return false, false, err
	}
	if maxSchema > 0 && m.SchemaVersion > maxSchema {
		return true, true, nil
	}
	if currentWriter != "" && m.WriterVersion != "" && m.WriterVersion != currentWriter {
		return true, false, nil
	}
	return false, false, nil
}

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
	StateMetaPath        string
	ExpectedWriterVer    string
	MaxSupportedSchema   int
	VersionBackDetected  bool
	HighSchemaReadOnly   bool
	ExternalHaltedReason string
	SummaryHint          string
	EventSeq             uint64
}

// RecoveryEvalResult is the complete, validated output of §6.2/§6.4 recovery.
type RecoveryEvalResult struct {
	SessionID           string
	SummaryHint         string
	HighSchemaReadOnly  bool
	Decision            protocol.RecoveryDecision
	WAL                 WALReplayResult
	Drift               DriftScanResult
	DriftScanErr        string
	ResumePacket        *protocol.ResumePacketV1
	Event               ipc.EventEnvelope
	RollbackTouchesDisk bool // ALWAYS false per §6.2/§6.4
	ReadOnlySelfGuard   bool // true on version_back / high-schema / Halted
	SameDiskNote        string
}

func buildRecoveryEvalResult(sessionID, summaryHint string, highSchema bool, eventSeq uint64, now time.Time, walRes WALReplayResult, driftRes DriftScanResult, hits []protocol.RecoveryState) (RecoveryEvalResult, error) {
	if len(hits) == 0 {
		hits = []protocol.RecoveryState{protocol.RecoveryClean}
	}
	dec, err := protocol.ResolveCompositeRecovery(hits)
	if err != nil {
		return RecoveryEvalResult{}, err
	}
	summary := strings.TrimSpace(summaryHint)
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
			SessionID:           sessionID,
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

	seq := eventSeq
	if seq == 0 {
		seq = 1
	}
	ev := ipc.EventEnvelope{
		SchemaVersion: ipc.EventSchemaV1,
		Seq:           seq,
		Kind:          ipc.EventRecoveryEvaluated,
		SessionID:     sessionID,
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
		highSchema

	return RecoveryEvalResult{
		SessionID:           sessionID,
		SummaryHint:         summaryHint,
		HighSchemaReadOnly:  highSchema,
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

// EvaluateSessionRecovery replays the WAL (bound to SessionID), executes bounded
// drift scanning inside os.Root, composes all hit states using Baseline B, and
// builds a validated ResumePacketV1 + IPC EventEnvelope.
func EvaluateSessionRecovery(in RecoveryEvalInput) (RecoveryEvalResult, error) {
	if strings.TrimSpace(in.SessionID) == "" {
		return RecoveryEvalResult{}, errors.New("session_id required")
	}
	nowFn := in.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	walRes := ReplayRecoveryWALForSession(in.WALPath, in.WALKey, in.SessionID, in.ExpectedMinGen)
	var hits []protocol.RecoveryState
	if in.ExternalHaltedReason != "" {
		hits = append(hits, protocol.RecoveryHalted)
	}
	if walRes.State != "" && walRes.State != protocol.RecoveryClean {
		hits = append(hits, walRes.State)
	}
	metaVB, metaHigh := in.VersionBackDetected, in.HighSchemaReadOnly
	if in.StateMetaPath != "" {
		vb, hs, mErr := InspectStateMetaForVersionBack(in.StateMetaPath, in.ExpectedWriterVer, in.MaxSupportedSchema)
		if mErr != nil {
			hits = append(hits, protocol.RecoveryHalted)
		} else {
			metaVB = metaVB || vb
			metaHigh = metaHigh || hs
		}
	}
	if metaVB || metaHigh {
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
	var driftErr string
	if in.WorktreeDir != "" {
		scan, sErr := ScanWorkspaceBounded(in.WorktreeDir, in.DriftBudget)
		if sErr != nil {
			driftErr = sErr.Error()
			hits = append(hits, protocol.RecoveryDriftUnverified)
		} else {
			driftRes = scan
			if scan.BudgetExceeded {
				hits = append(hits, protocol.RecoveryDriftUnverified)
			} else if walRes.LastFingerprint == "" && len(walRes.Records) > 0 {
				hits = append(hits, protocol.RecoveryDriftUnverified)
			} else if walRes.LastFingerprint != "" && scan.Fingerprint != walRes.LastFingerprint {
				hits = append(hits, protocol.RecoveryDrift)
			}
		}
	}

	res, err := buildRecoveryEvalResult(in.SessionID, in.SummaryHint, metaHigh, in.EventSeq, now, walRes, driftRes, hits)
	if err != nil {
		return RecoveryEvalResult{}, err
	}
	res.DriftScanErr = driftErr
	return res, nil
}

// ReclassifyAfterFullRescan rebuilds Decision, ResumePacketV1 (nil on clean),
// IPC EventEnvelope, and ReadOnlySelfGuard together after §6.4 ① full rescan
// without clearing orthogonal prohibitions or inferring clean without a baseline (F2-06).
func ReclassifyAfterFullRescan(prev RecoveryEvalResult, fullScan DriftScanResult, now time.Time) (RecoveryEvalResult, error) {
	if fullScan.BudgetExceeded || fullScan.Fingerprint == "" {
		return RecoveryEvalResult{}, errors.New("full rescan did not produce a complete fingerprint")
	}
	if prev.WAL.LastFingerprint == "" {
		return RecoveryEvalResult{}, errors.New("cannot classify workspace drift without a persisted baseline fingerprint")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var hits []protocol.RecoveryState
	for _, h := range prev.Decision.HitStates {
		if h == protocol.RecoveryDriftUnverified || h == protocol.RecoveryDrift || h == protocol.RecoveryClean {
			continue
		}
		hits = append(hits, h)
	}
	if fullScan.Fingerprint != prev.WAL.LastFingerprint {
		hits = append(hits, protocol.RecoveryDrift)
	}
	nextSeq := prev.Event.Seq + 1
	return buildRecoveryEvalResult(prev.SessionID, prev.SummaryHint, prev.HighSchemaReadOnly, nextSeq, now.UTC(), prev.WAL, fullScan, hits)
}

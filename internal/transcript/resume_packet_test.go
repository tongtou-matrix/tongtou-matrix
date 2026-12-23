package transcript

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestEvaluateSessionRecoveryTR01ToTR08Matrix(t *testing.T) {
	dir := t.TempDir()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseScan, err := ScanWorkspaceBounded(ws, DriftScanBudget{})
	if err != nil {
		t.Fatal(err)
	}
	walPath := filepath.Join(dir, "s.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Seed clean baseline with fingerprint.
	if err := w.ExecuteGuardedDispatch("sess-1", "t1", baseScan.Fingerprint, "done", 1, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	// Clean baseline -> primary clean, nil ResumePacket, valid IPC event.
	cleanRes, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "sess-1", WALPath: walPath, WALKey: key, ExpectedMinGen: 1, WorktreeDir: ws,
	})
	if err != nil || cleanRes.Decision.PrimaryState != protocol.RecoveryClean || cleanRes.ResumePacket != nil {
		t.Fatalf("clean recovery failed: %+v err=%v", cleanRes, err)
	}

	// T-R-02: budget exceeded -> drift_unverified + 3 guide options + NO_AUTO_WRITE.
	tr02, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "sess-1", WALPath: walPath, WALKey: key, ExpectedMinGen: 1, WorktreeDir: ws,
		DriftBudget: DriftScanBudget{MaxBytes: 1},
	})
	if err != nil || tr02.Decision.PrimaryState != protocol.RecoveryDriftUnverified || len(tr02.Decision.DriftUnverifiedGuide) != 3 {
		t.Fatalf("T-R-02 failed: %+v err=%v", tr02, err)
	}
	if !slices.Contains(tr02.Decision.Prohibitions, protocol.ProhibNoAutoWrite) || !tr02.ReadOnlySelfGuard {
		t.Fatalf("T-R-02 must enforce NO_AUTO_WRITE and ReadOnlySelfGuard: %+v", tr02)
	}
	// Reclassify after full rescan -> clean (unchanged workspace).
	fullScan, err := ScanWorkspaceFullCancelable(context.Background(), ws, nil)
	if err != nil {
		t.Fatal(err)
	}
	reclass, err := ReclassifyAfterFullRescan(tr02, fullScan)
	if err != nil || reclass.PrimaryState != protocol.RecoveryClean {
		t.Fatalf("expected clean after full rescan, got %+v err=%v", reclass, err)
	}

	// T-R-03 & T-R-04: unknown (dispatch_started without receipt) + drift + version_back!
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, SessionID: "sess-1", TaskID: "t2", Phase: protocol.PhaseIntentRecorded, WorktreeFingerprint: baseScan.Fingerprint,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, SessionID: "sess-1", TaskID: "t2", Phase: protocol.PhaseDispatchStarted, WorktreeFingerprint: baseScan.Fingerprint,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.go"), []byte("package a // modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr0304, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "sess-1", WALPath: walPath, WALKey: key, ExpectedMinGen: 1, WorktreeDir: ws,
		VersionBackDetected: true,
	})
	if err != nil || tr0304.Decision.PrimaryState != protocol.RecoveryUnknown || tr0304.ResumePacket == nil {
		t.Fatalf("T-R-03/04 failed: %+v err=%v", tr0304, err)
	}
	for _, want := range []protocol.ProhibitionToken{protocol.ProhibNoResume, protocol.ProhibNoAutoContinue, protocol.ProhibNoAutoResend, protocol.ProhibNoAutoWrite} {
		if !slices.Contains(tr0304.Decision.Prohibitions, want) {
			t.Fatalf("T-R-03/04 missing union prohibition %s in %v", want, tr0304.Decision.Prohibitions)
		}
	}

	// T-R-05: drift_unverified + forked -> title drift_unverified + union prohibitions.
	walFork := filepath.Join(dir, "fork.wal.jsonl")
	wf, _ := OpenRecoveryWAL(walFork, key)
	defer wf.Close()
	_, _ = wf.AppendDurable(RecoveryWALRecord{Gen: 1, SessionID: "sess-f", Phase: PhaseSessionForked, BranchID: "b2"})
	tr05, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "sess-f", WALPath: walFork, WALKey: key, ExpectedMinGen: 1, WorktreeDir: ws,
		DriftBudget: DriftScanBudget{MaxBytes: 1},
	})
	if err != nil || tr05.Decision.PrimaryState != protocol.RecoveryDriftUnverified || len(tr05.Decision.DriftUnverifiedGuide) != 3 {
		t.Fatalf("T-R-05 failed: %+v err=%v", tr05, err)
	}

	// T-R-06: Halted + version_back -> title Halted + full union.
	tr06, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "sess-1", WALPath: walPath, WALKey: key, ExpectedMinGen: 99, WorktreeDir: ws,
		VersionBackDetected: true,
	})
	if err != nil || tr06.Decision.PrimaryState != protocol.RecoveryHalted || !slices.Contains(tr06.Decision.Prohibitions, protocol.ProhibNoWrite) || !slices.Contains(tr06.Decision.Prohibitions, protocol.ProhibNoAutoWrite) {
		t.Fatalf("T-R-06 failed: %+v err=%v", tr06, err)
	}

	// T-R-07 / T-R-08: high schema version_back -> ReadOnlySelfGuard=true, RollbackTouchesDisk=false.
	walRB := filepath.Join(dir, "rb.wal.jsonl")
	wrb, _ := OpenRecoveryWAL(walRB, key)
	defer wrb.Close()
	_, _ = wrb.AppendDurable(RecoveryWALRecord{Gen: 1, SessionID: "sess-rb", Phase: PhaseSessionRollback})
	tr0708, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "sess-rb", WALPath: walRB, WALKey: key, ExpectedMinGen: 1,
		HighSchemaReadOnly: true, ResumeWindow: time.Second,
		Now: func() time.Time { return time.Now().UTC().Add(time.Hour) },
	})
	if err != nil || tr0708.Decision.PrimaryState != protocol.RecoveryVersionBack || !tr0708.ReadOnlySelfGuard || tr0708.RollbackTouchesDisk {
		t.Fatalf("T-R-07/08 failed: %+v err=%v", tr0708, err)
	}
}

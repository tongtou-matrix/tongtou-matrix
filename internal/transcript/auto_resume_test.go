package transcript

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestPlanAutoResumeEG05PerRouteIsolationAndStateMatrix(t *testing.T) {
	dir := t.TempDir()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "work.go"), []byte("package work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scan, err := ScanWorkspaceBounded(ws, DriftScanBudget{})
	if err != nil {
		t.Fatal(err)
	}
	walPath := filepath.Join(dir, "f4.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := seedVerifiedCommand(w, "f4-s1", "t1", scan.Fingerprint, 1); err != nil {
		t.Fatal(err)
	}
	cleanEval, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "f4-s1", WALPath: walPath, WALKey: key, ExpectedMinGen: 1, WorktreeDir: ws,
	})
	if err != nil || cleanEval.Decision.PrimaryState != protocol.RecoveryClean {
		t.Fatalf("expected clean eval, got %+v err=%v", cleanEval, err)
	}

	// Default policy: all 11 routes start EG-05 disabled -> downgrades cleanly to ResumePacket v1.
	defPol := DefaultRouteResumePolicy()
	verList, disList := defPol.SplitLists()
	if len(verList) != 0 || len(disList) != 11 {
		t.Fatalf("default EG-05 policy must have 0 verified and 11 disabled, got %d/%d", len(verList), len(disList))
	}
	planDef, err := PlanAutoResume(cleanEval, "cli:codex", defPol)
	if err != nil || planDef.Action != ActionResumePacket || !planDef.DowngradedByEG05 || planDef.RouteEvidenceGap != "EG-05" || planDef.AllowNativeResume {
		t.Fatalf("unverified route must downgrade via EG-05, got %+v err=%v", planDef, err)
	}

	// Per-route EG-05 enablement: verifying cli:codex enables ONLY cli:codex while cli:kimi stays disabled.
	customPol := DefaultRouteResumePolicy()
	for i := range customPol.Entries {
		if customPol.Entries[i].RouteID == "cli:codex" {
			customPol.Entries[i].Verified = true
			customPol.Entries[i].EvidenceGap = ""
		}
	}
	planCodex, err := PlanAutoResume(cleanEval, "cli:codex", customPol)
	if err != nil || planCodex.Action != ActionNativeResume || !planCodex.AllowNativeResume || len(planCodex.VerifiedRoutes) != 1 || len(planCodex.DisabledRoutes) != 10 {
		t.Fatalf("verified cli:codex must allow native resume, got %+v err=%v", planCodex, err)
	}
	planKimi, err := PlanAutoResume(cleanEval, "cli:kimi", customPol)
	if err != nil || planKimi.Action != ActionResumePacket || !planKimi.DowngradedByEG05 {
		t.Fatalf("unverified cli:kimi must stay EG-05 disabled, got %+v err=%v", planKimi, err)
	}

	// F4-02: Pending state -> prompt user confirm, MUST forbid auto-continue, auto-resend, and native resume.
	pendingEval := cleanEval
	pendingEval.Decision, _ = protocol.ResolveCompositeRecovery([]protocol.RecoveryState{protocol.RecoveryPending})
	planPending, err := PlanAutoResume(pendingEval, "cli:codex", customPol)
	if err != nil || planPending.Action != ActionPromptPendingConfirm || planPending.AllowAutoContinue || planPending.AllowAutoResend || planPending.AllowNativeResume {
		t.Fatalf("pending plan failed: %+v err=%v", planPending, err)
	}

	// F4-02: Standalone ReadOnlySelfGuard=true MUST force AllowAutoWrite=false even without NO_AUTO_WRITE token.
	roEval := cleanEval
	roEval.ReadOnlySelfGuard = true
	planRO, err := PlanAutoResume(roEval, "cli:codex", customPol)
	if err != nil || !planRO.ReadOnlySelfGuard || planRO.AllowAutoWrite {
		t.Fatalf("standalone ReadOnlySelfGuard must force AllowAutoWrite=false, got %+v err=%v", planRO, err)
	}

	// F4-03: Poisoned ResumePacket.Summary MUST be rejected by PlanAutoResume!
	badPktEval := cleanEval
	badPktEval.Decision, _ = protocol.ResolveCompositeRecovery([]protocol.RecoveryState{protocol.RecoveryUnknown, protocol.RecoveryDriftUnverified})
	badPktEval.ResumePacket = &protocol.ResumePacketV1{Summary: "已检测到变化，未扣费"}
	if _, err := PlanAutoResume(badPktEval, "cli:codex", customPol); !errors.Is(err, ErrForbiddenRecoveryCopy) {
		t.Fatalf("PlanAutoResume must reject banned phrase in ResumePacket.Summary, got %v", err)
	}

	// Composite unknown + version_back -> ResumePacket with union prohibitions including NO_AUTO_WRITE.
	compEval := cleanEval
	compEval.Decision, _ = protocol.ResolveCompositeRecovery([]protocol.RecoveryState{protocol.RecoveryUnknown, protocol.RecoveryVersionBack})
	planComp, err := PlanAutoResume(compEval, "cli:codex", customPol)
	if err != nil || planComp.Action != ActionResumePacket || planComp.AllowNativeResume || planComp.AllowAutoContinue || planComp.AllowAutoResend || planComp.AllowAutoWrite || !planComp.ReadOnlySelfGuard {
		t.Fatalf("composite unknown+version_back failed: %+v err=%v", planComp, err)
	}

	// Halted + version_back -> ActionHaltReadOnly with all 4 frozen §6.4 NO_WRITE exemptions.
	haltEval := cleanEval
	haltEval.Decision, _ = protocol.ResolveCompositeRecovery([]protocol.RecoveryState{protocol.RecoveryHalted, protocol.RecoveryVersionBack})
	planHalt, err := PlanAutoResume(haltEval, "cli:codex", customPol)
	if err != nil || planHalt.Action != ActionHaltReadOnly || len(planHalt.HaltedExemptions) != 4 || !planHalt.ReadOnlySelfGuard {
		t.Fatalf("halted plan failed: %+v err=%v", planHalt, err)
	}
	for _, ex := range planHalt.HaltedExemptions {
		if !ex.ReadOnlyBeforeConfirm {
			t.Fatalf("exemption %s must be read-only before confirm", ex.ID)
		}
	}
}

func TestValidateRecoveryCopyRejectsSection64BannedPhrases(t *testing.T) {
	if err := ValidateRecoveryCopy(protocol.RecoveryUnknown, "尚未确认，绝对未扣费"); !errors.Is(err, ErrForbiddenRecoveryCopy) {
		t.Fatalf("unknown must reject 未扣费, got %v", err)
	}
	if err := ValidateRecoveryCopy(protocol.RecoveryDrift, "文件未改，可继续"); !errors.Is(err, ErrForbiddenRecoveryCopy) {
		t.Fatalf("drift must reject 文件未改, got %v", err)
	}
	if err := ValidateRecoveryCopy(protocol.RecoveryDriftUnverified, "已检测到变化"); !errors.Is(err, ErrForbiddenRecoveryCopy) {
		t.Fatalf("drift_unverified must reject 已检测到变化, got %v", err)
	}
	if err := ValidateRecoveryCopy(protocol.RecoveryClean, "未外呼任何外部模型"); !errors.Is(err, ErrForbiddenRecoveryCopy) {
		t.Fatalf("non-pending must reject 未外呼, got %v", err)
	}
	if err := ValidateRecoveryCopy(protocol.RecoveryPending, "上次任务已记录但尚未发出。未产生外部调用。"); err != nil {
		t.Fatalf("strict pending may state pre-dispatch status, got %v", err)
	}
	// F4-03: Secondary drift_unverified under primary unknown MUST still ban 已检测到变化!
	if err := ValidateRecoveryCopyForStates([]protocol.RecoveryState{protocol.RecoveryUnknown, protocol.RecoveryDriftUnverified}, "已检测到变化"); !errors.Is(err, ErrForbiddenRecoveryCopy) {
		t.Fatalf("composite secondary drift_unverified must reject 已检测到变化, got %v", err)
	}
}

func TestRollbackSessionContextGuardsAndDiskImmutability(t *testing.T) {
	dir := t.TempDir()
	ws := t.TempDir()
	wsFile := filepath.Join(ws, "code.go")
	origBytes := []byte("package code // must stay byte-identical\n")
	if err := os.WriteFile(wsFile, origBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	scan, err := ScanWorkspaceBounded(ws, DriftScanBudget{})
	if err != nil {
		t.Fatal(err)
	}
	walPath := filepath.Join(dir, "rb.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := seedVerifiedCommand(w, "rb-s1", "t1", scan.Fingerprint, 2); err != nil {
		t.Fatal(err)
	}

	// Unconfirmed rollback fails closed with zero WAL appends.
	if _, err := RollbackSessionContext(ContextRollbackInput{
		SessionID: "rb-s1", WALPath: walPath, WALKey: key, ExpectedMinGen: 2, WorktreeDir: ws, UserConfirmed: false,
	}); !errors.Is(err, ErrRollbackConfirmRequired) {
		t.Fatalf("unconfirmed rollback must fail with ErrRollbackConfirmRequired, got %v", err)
	}

	// Halted (expectedGen > WAL gen) blocks rollback with ErrRollbackBlockedReadOnly.
	if _, err := RollbackSessionContext(ContextRollbackInput{
		SessionID: "rb-s1", WALPath: walPath, WALKey: key, ExpectedMinGen: 9, WorktreeDir: ws, UserConfirmed: true,
	}); !errors.Is(err, ErrRollbackBlockedReadOnly) {
		t.Fatalf("Halted rollback must fail with ErrRollbackBlockedReadOnly, got %v", err)
	}

	// version_back (high schema state.meta.json) blocks rollback with ErrRollbackBlockedReadOnly.
	metaPath := filepath.Join(dir, "state.meta.json")
	_ = os.WriteFile(metaPath, []byte(`{"schema_version":99,"writer_version":"v2.0.0"}`), 0o600)
	if _, err := RollbackSessionContext(ContextRollbackInput{
		SessionID: "rb-s1", WALPath: walPath, WALKey: key, ExpectedMinGen: 2, WorktreeDir: ws,
		StateMetaPath: metaPath, ExpectedWriterVer: "v1.1.0", MaxSupportedSchema: 1, UserConfirmed: true,
	}); !errors.Is(err, ErrRollbackBlockedReadOnly) {
		t.Fatalf("version_back rollback must fail with ErrRollbackBlockedReadOnly, got %v", err)
	}

	// Confirmed rollback on healthy WAL succeeds, appends PhaseSessionRollback, and leaves workspace byte-identical.
	rcpt, err := RollbackSessionContext(ContextRollbackInput{
		SessionID: "rb-s1", WALPath: walPath, WALKey: key, ExpectedMinGen: 2, WorktreeDir: ws, UserConfirmed: true,
	})
	if err != nil || rcpt.DiskTouched || rcpt.ExternalCallsUndone || rcpt.PrimaryState != protocol.RecoveryRollback {
		t.Fatalf("confirmed context rollback failed: %+v err=%v", rcpt, err)
	}
	afterBytes, err := os.ReadFile(wsFile)
	if err != nil || string(afterBytes) != string(origBytes) {
		t.Fatalf("workspace file mutated by context rollback!")
	}
	rep := ReplayRecoveryWALForSession(walPath, key, "rb-s1", 2)
	if !rep.RolledBack {
		t.Fatalf("expected RolledBack=true on WAL replay, got %+v", rep)
	}
	evalAfter, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID: "rb-s1", WALPath: walPath, WALKey: key, ExpectedMinGen: 2, WorktreeDir: ws,
	})
	if err != nil || evalAfter.Decision.PrimaryState != protocol.RecoveryRollback || !slices.Contains(evalAfter.Decision.Prohibitions, protocol.ProhibNoAutoResend) {
		t.Fatalf("post-rollback eval must be rollback with NO_AUTO_RESEND, got %+v err=%v", evalAfter, err)
	}

	// B1 / F4-01: Context rollback while an unresolved dispatch_started exists MUST keep
	// PrimaryState == unknown, full composite prohibitions (NO_RESUME + NO_AUTO_CONTINUE + NO_AUTO_RESEND),
	// and matching EventEnvelope on both receipt and replay!
	walUnres := filepath.Join(dir, "rb-unresolved.wal.jsonl")
	wu, err := OpenRecoveryWAL(walUnres, key)
	if err != nil {
		t.Fatal(err)
	}
	defer wu.Close()
	if _, err := wu.AppendDurable(RecoveryWALRecord{Gen: 3, SessionID: "rb-u1", TaskID: "t-open", Phase: protocol.PhaseIntentRecorded, WorktreeFingerprint: scan.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	if _, err := wu.AppendDurable(RecoveryWALRecord{Gen: 3, SessionID: "rb-u1", TaskID: "t-open", Phase: protocol.PhaseDispatchStarted, WorktreeFingerprint: scan.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	rcptUnres, err := RollbackSessionContext(ContextRollbackInput{
		SessionID: "rb-u1", WALPath: walUnres, WALKey: key, ExpectedMinGen: 3, WorktreeDir: ws, UserConfirmed: true,
	})
	if err != nil || !rcptUnres.WALCommitted || rcptUnres.PrimaryState != protocol.RecoveryUnknown || rcptUnres.Event.PrimaryState != protocol.RecoveryUnknown {
		t.Fatalf("unresolved rollback must stay PrimaryState=unknown, got %+v err=%v", rcptUnres, err)
	}
	if !slices.Contains(rcptUnres.HitStates, protocol.RecoveryUnknown) || !slices.Contains(rcptUnres.HitStates, protocol.RecoveryRollback) {
		t.Fatalf("expected composite hit states [unknown, rollback], got %v", rcptUnres.HitStates)
	}
	for _, want := range []protocol.ProhibitionToken{protocol.ProhibNoResume, protocol.ProhibNoAutoContinue, protocol.ProhibNoAutoResend} {
		if !slices.Contains(rcptUnres.Prohibitions, want) || !slices.Contains(rcptUnres.Event.Prohibitions, want) {
			t.Fatalf("missing composite prohibition %s in receipt=%v event=%v", want, rcptUnres.Prohibitions, rcptUnres.Event.Prohibitions)
		}
	}

	// F4-01 concurrent interleaved append (N+1) between rollback commit (N) and post-commit re-eval:
	// MUST return WALCommitted=true + ErrRollbackPostCommitEvent, publish NO misaligned event, and NOT re-append!
	walInter := filepath.Join(dir, "rb-interleaved.wal.jsonl")
	wi, err := OpenRecoveryWAL(walInter, key)
	if err != nil {
		t.Fatal(err)
	}
	defer wi.Close()
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		c := protocol.CommandIntent{SessionID: "rb-i1", TaskID: "t-open", CommandID: "interleaved", Gen: 3, WorktreeFingerprint: scan.Fingerprint, Target: "seat", Payload: "request"}
		_, err := wi.ExecuteCommand(c, func(c protocol.CommandIntent) (protocol.ResultReceipt, error) {
			close(started)
			<-release
			return faultReceipt(c)
		})
		finished <- err
	}()
	select {
	case <-started:
	case err := <-finished:
		t.Fatalf("dispatch failed before callback: %v", err)
	}
	rcptInter, interErr := rollbackSessionContextWithHook(ContextRollbackInput{
		SessionID: "rb-i1", WALPath: walInter, WALKey: key, ExpectedMinGen: 3, WorktreeDir: ws, UserConfirmed: true,
	}, func() {
		// Concurrent writer seals t-open at seq N+1=4 before post-commit re-eval runs!
		close(release)
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
	})
	if !errors.Is(interErr, ErrRollbackPostCommitEvent) || !rcptInter.WALCommitted || rcptInter.Seq != 3 || rcptInter.Event.Kind != "" {
		t.Fatalf("interleaved concurrent append must fail closed with WALCommitted=true and empty event, got rcpt=%+v err=%v", rcptInter, interErr)
	}
	repInter := ReplayRecoveryWALForSession(walInter, key, "rb-i1", 3)
	if repInter.LastSeq != 4 || !repInter.RolledBack {
		t.Fatalf("expected exactly 4 WAL records without duplicate rollback, got lastSeq=%d rolledBack=%t", repInter.LastSeq, repInter.RolledBack)
	}
}

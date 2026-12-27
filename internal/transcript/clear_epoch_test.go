package transcript

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestClearEpochRestartRejectsCachedResultAndResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	w := faultOpen(t, path)
	c := faultIntent()
	if _, err := w.ExecuteCommand(c, faultReceipt); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		SessionID: c.SessionID, Phase: PhaseSessionCleared, ClearEpoch: 1,
	}); err != nil {
		t.Fatal(err)
	}
	w.Close()
	w = faultOpen(t, path)
	input := RecoveryEvalInput{SessionID: c.SessionID, WALPath: path, WALKey: testWALKey()}
	eval, err := EvaluateSessionRecovery(input)
	if err != nil || eval.WAL.LastClearEpoch != 1 || eval.ResumePacket == nil || eval.ResumePacket.ClearEpoch != 1 {
		t.Fatalf("missing durable clear: %+v %v", eval, err)
	}
	if _, err := PlanAutoResume(eval, "cli:codex", RouteResumePolicy{}); err != nil {
		t.Fatal(err)
	}
	eval.ResumePacket.ClearEpoch = 0
	if _, err := PlanAutoResume(eval, "cli:codex", RouteResumePolicy{}); !errors.Is(err, ErrWALOrderViolation) {
		t.Errorf("stale resume: %v", err)
	}
	for _, id := range []string{c.CommandID, "different"} {
		c.CommandID = id
		got, err := w.ExecuteCommand(c, func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
			t.Fatal("old command dispatched")
			return protocol.ResultReceipt{}, nil
		})
		if !errors.Is(err, ErrWALOrderViolation) || got != (CommandState{}) {
			t.Errorf("old result returned: %+v %v", got, err)
		}
	}
	if rep := ReplayRecoveryWAL(path, testWALKey(), 1); rep.LastSeq != eval.WAL.LastSeq {
		t.Fatal("old request changed WAL")
	}
	c.ClearEpoch = 1
	if got, err := w.ExecuteCommand(c, faultReceipt); err != nil || got.Phase != protocol.PhaseReceiptSealed {
		t.Fatalf("current command: %+v %v", got, err)
	}
}

func TestClearEpochRetiresPendingIntent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	w := faultOpen(t, path)
	c := faultIntent()
	for _, rec := range []RecoveryWALRecord{
		{SessionID: c.SessionID, TaskID: c.TaskID, Phase: protocol.PhaseIntentRecorded},
		{SessionID: c.SessionID, Phase: PhaseSessionCleared, ClearEpoch: 1},
	} {
		if _, err := w.AppendDurable(rec); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	rep := ReplayRecoveryWALForSession(path, testWALKey(), c.SessionID, 1)
	if rep.PendingIntent || !rep.Cleared || rep.LastClearEpoch != 1 || rep.LastSeq != 2 {
		t.Fatalf("stale intent after reload: %+v", rep)
	}
	if _, err := RollbackSessionContext(ContextRollbackInput{
		SessionID: c.SessionID, WALPath: path, WALKey: testWALKey(), UserConfirmed: true,
	}); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatalf("rollback relabeled an old epoch: %v", err)
	}
}

func TestClearEpochInFlightCompletionIsEvidenceOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	w := faultOpen(t, path)
	c := faultIntent()
	started, resume := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := w.ExecuteCommand(c, func(in protocol.CommandIntent) (protocol.ResultReceipt, error) {
			close(started)
			<-resume
			return faultReceipt(in)
		})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("dispatch did not start: %v", err)
	}
	_, err := w.AppendDurable(RecoveryWALRecord{SessionID: c.SessionID, Phase: PhaseSessionCleared, ClearEpoch: 1})
	close(resume)
	if dispatchErr := <-done; err != nil || dispatchErr != nil {
		t.Fatalf("clear=%v dispatch=%v", err, dispatchErr)
	}
	w.Close()
	rep := ReplayRecoveryWALForSession(path, testWALKey(), c.SessionID, 1)
	result := rep.Commands[c.CommandID]
	if rep.LastClearEpoch != 1 || rep.LastSeq != 4 || rep.Records[3].Phase != protocol.PhaseLateEvidence ||
		result.Phase != protocol.PhaseUnknown || result.ResultDigest != "" || result.awaiting {
		t.Fatalf("callback crossed clear: %+v", rep)
	}
}

func TestClearEpochLateFailureCannotRefreshRecovery(t *testing.T) {
	w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
	c := faultIntent()
	c.WorktreeFingerprint = "old"
	state, err := w.ExecuteCommand(c, func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
		_, err := w.AppendDurable(RecoveryWALRecord{Phase: PhaseSessionCleared, SessionID: c.SessionID,
			ClearEpoch: 1, WorktreeFingerprint: "fresh", RecordedAtUnix: 123})
		if err != nil {
			t.Fatal(err)
		}
		return protocol.ResultReceipt{}, errors.New("late failure")
	})
	if !errors.Is(err, ErrResultUnknown) || state.Phase != protocol.PhaseUnknown {
		t.Fatalf("lost unresolved effect: %+v %v", state, err)
	}
	for _, epoch := range []uint64{0, 1} {
		if _, err := w.AppendDurable(RecoveryWALRecord{Phase: PhaseSessionCleared, SessionID: c.SessionID,
			ClearEpoch: epoch}); !errors.Is(err, ErrWALOrderViolation) {
			t.Errorf("accepted repeated clear at %d: %v", epoch, err)
		}
	}
	rep := ReplayRecoveryWAL(w.path, testWALKey(), 1)
	if !rep.UnresolvedDispatch || rep.LastSeq != 3 || rep.LastFingerprint != "fresh" || rep.LastRecordedAtUnix != 123 {
		t.Fatalf("stale completion modified recovery: %+v", rep)
	}
}

package transcript

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func testWALKey() []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(0xA0 + i)
	}
	return k
}

func TestWALPersistenceBeforeDispatchZeroExternalCallOnFault(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "session.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Inject SyncFile failure on 1st write (intent_recorded) -> ZERO external dispatch!
	injected := errors.New("injected fsync failure")
	restore := brand.SetDurabilityHooks(brand.DurabilityHooks{
		BeforeFileSync: func(string) error { return injected },
	})
	called := false
	err = w.ExecuteGuardedDispatch("sess-1", "task-1", "", "prompt", 1, 0, func() error {
		called = true
		return nil
	})
	restore()
	if !errors.Is(err, injected) {
		t.Fatalf("expected injected error, got %v", err)
	}
	if called {
		t.Fatal("external dispatch MUST NOT run when intent_recorded persistence fails")
	}

	// Inject SyncFile failure on 2nd write (dispatch_started) -> ZERO external dispatch, prior intent_recorded survives!
	calls := 0
	restore2 := brand.SetDurabilityHooks(brand.DurabilityHooks{
		BeforeFileSync: func(string) error {
			calls++
			if calls == 2 {
				return injected
			}
			return nil
		},
	})
	err = w.ExecuteGuardedDispatch("sess-1", "task-2", "", "prompt", 1, 0, func() error {
		called = true
		return nil
	})
	restore2()
	if !errors.Is(err, injected) {
		t.Fatalf("expected injected error on dispatch_started, got %v", err)
	}
	if called {
		t.Fatal("external dispatch MUST NOT run when dispatch_started persistence fails")
	}
	// Replay must show intact intent_recorded -> pending!
	rep := ReplayRecoveryWAL(walPath, key, 1)
	if rep.State != protocol.RecoveryPending || len(rep.Records) != 1 {
		t.Fatalf("expected pending with 1 surviving intent_recorded record, got state=%s len=%d diag=%s", rep.State, len(rep.Records), rep.Diagnostic)
	}
}

func TestWALOrderInvariantAndTR01TruncatedTailAndAntiRollback(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "session.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// dispatch_started without prior intent_recorded MUST fail (§6.1).
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, SessionID: "s1", TaskID: "t1", Phase: protocol.PhaseDispatchStarted,
	}); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatalf("expected ErrWALOrderViolation, got %v", err)
	}

	// Normal guarded dispatch completes -> clean.
	if err := w.ExecuteGuardedDispatch("s1", "t1", "", "ok", 2, 0, func() error { return nil }); err != nil {
		t.Fatalf("guarded dispatch: %v", err)
	}
	rep := ReplayRecoveryWAL(walPath, key, 2)
	if rep.State != protocol.RecoveryClean || rep.LastGen != 2 {
		t.Fatalf("expected clean gen=2, got %+v", rep)
	}

	// Anti-rollback (§6.3): expectedMinGen=3 > LastGen=2 -> Halted!
	rb := ReplayRecoveryWAL(walPath, key, 3)
	if rb.State != protocol.RecoveryHalted || !rb.AntiRollbackFailed {
		t.Fatalf("expected Halted on gen rollback, got %+v", rb)
	}

	// T-R-01: truncate tail mid-write of dispatch_started -> unknown!
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 2, SessionID: "s1", TaskID: "t2", Phase: protocol.PhaseIntentRecorded,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	partial := append(raw, []byte(`{"seq":5,"gen":2,"session_id":"s1","task_id":"t2","phase":"dispatch_star`)...)
	if err := os.WriteFile(walPath, partial, 0o600); err != nil {
		t.Fatal(err)
	}
	tr01 := ReplayRecoveryWAL(walPath, key, 2)
	if tr01.State != protocol.RecoveryUnknown || !tr01.TailTruncated {
		t.Fatalf("T-R-01 failed: expected unknown with TailTruncated=true, got %+v", tr01)
	}

	// Tamper interior record MAC -> Halted!
	tampered := append([]byte(nil), raw...)
	tampered[10] ^= 0x01
	if err := os.WriteFile(walPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	bad := ReplayRecoveryWAL(walPath, key, 2)
	if bad.State != protocol.RecoveryHalted || !bad.AntiRollbackFailed {
		t.Fatalf("expected Halted on interior tamper, got %+v", bad)
	}
}

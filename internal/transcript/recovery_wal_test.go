package transcript

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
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
	if !errors.Is(err, injected) || called {
		t.Fatalf("expected injected error with 0 external calls, err=%v called=%t", err, called)
	}

	// SyncFile failure on dispatch_started -> 0 external calls, prior intent_recorded survives as pending!
	calls := 0
	restore2 := brand.SetDurabilityHooks(brand.DurabilityHooks{
		BeforeFileSync: func(p string) error {
			if filepath.Base(p) == "session.wal.jsonl" {
				calls++
				if calls == 2 {
					return injected
				}
			}
			return nil
		},
	})
	err = w.ExecuteGuardedDispatch("sess-1", "task-2", "", "prompt", 1, 0, func() error {
		called = true
		return nil
	})
	restore2()
	if !errors.Is(err, injected) || called {
		t.Fatalf("expected injected error on dispatch_started with 0 calls, err=%v called=%t", err, called)
	}
	rep := ReplayRecoveryWALForSession(walPath, key, "sess-1", 1)
	if rep.State != protocol.RecoveryPending || len(rep.Records) != 1 {
		t.Fatalf("expected pending with 1 surviving intent_recorded record, got state=%s len=%d diag=%s", rep.State, len(rep.Records), rep.Diagnostic)
	}
}

func TestWALOrderInvariantTR01AntiRollbackAndSessionBinding(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "session.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, SessionID: "s1", TaskID: "t1", Phase: protocol.PhaseDispatchStarted,
	}); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatalf("expected ErrWALOrderViolation, got %v", err)
	}
	if err := w.ExecuteGuardedDispatch("s1", "t1", "", "ok", 2, 0, func() error { return nil }); err != nil {
		t.Fatalf("guarded dispatch: %v", err)
	}

	// F2-01: wrong session rejected on append AND replay!
	if _, err := w.AppendDurable(RecoveryWALRecord{Gen: 2, SessionID: "other-sess", Phase: PhaseSessionForked}); !errors.Is(err, ErrWALSessionMismatch) {
		t.Fatalf("expected ErrWALSessionMismatch on append, got %v", err)
	}
	if wrongRep := ReplayRecoveryWALForSession(walPath, key, "other-sess", 2); wrongRep.State != protocol.RecoveryHalted {
		t.Fatalf("wrong session replay must Halt, got %+v", wrongRep)
	}

	// F2-01: unresolved dispatch_started followed by context rollback MUST stay unknown (never clean)!
	if _, err := w.AppendDurable(RecoveryWALRecord{Gen: 2, SessionID: "s1", TaskID: "t2", Phase: protocol.PhaseIntentRecorded}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{Gen: 2, SessionID: "s1", TaskID: "t2", Phase: protocol.PhaseDispatchStarted}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{Gen: 2, SessionID: "s1", Phase: PhaseSessionRollback}); err != nil {
		t.Fatal(err)
	}
	rbUnresolved := ReplayRecoveryWALForSession(walPath, key, "s1", 2)
	if rbUnresolved.State != protocol.RecoveryUnknown || !rbUnresolved.UnresolvedDispatch || !rbUnresolved.RolledBack {
		t.Fatalf("unresolved dispatch after rollback must remain unknown, got %+v", rbUnresolved)
	}

	// F2-03: malformed final JSON line when gen(2) < expectedMinGen(3) MUST return Halted (not unknown)!
	raw, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	corruptTail := append(append([]byte(nil), raw...), []byte("{not-json}\n")...)
	if err := os.WriteFile(walPath, corruptTail, 0o600); err != nil {
		t.Fatal(err)
	}
	if precedence := ReplayRecoveryWALForSession(walPath, key, "s1", 3); precedence.State != protocol.RecoveryHalted || !precedence.AntiRollbackFailed {
		t.Fatalf("F2-03 failed: gen<min must take precedence over malformed tail -> Halted, got %+v", precedence)
	}
	// T-R-01: same malformed tail when gen(2) >= expectedMinGen(2) -> unknown!
	if tr01 := ReplayRecoveryWALForSession(walPath, key, "s1", 2); tr01.State != protocol.RecoveryUnknown || !tr01.TailTruncated {
		t.Fatalf("T-R-01 failed: expected unknown, got %+v", tr01)
	}

	// F2-03: deleted WAL when persisted HWM exists MUST Halt even if expectedMinGen == 0!
	if err := os.Remove(walPath); err != nil {
		t.Fatal(err)
	}
	if lost := ReplayRecoveryWALForSession(walPath, key, "s1", 0); lost.State != protocol.RecoveryHalted || !lost.AntiRollbackFailed {
		t.Fatalf("deleted WAL with persisted HWM must Halt, got %+v", lost)
	}
}

func TestWALConcurrentHandlesAndCapacityGuard(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "concurrent.wal.jsonl")
	key := testWALKey()
	w1, _ := OpenRecoveryWAL(walPath, key)
	w2, _ := OpenRecoveryWAL(walPath, key)
	defer w1.Close()
	defer w2.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 4; i++ {
		i := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs <- w1.ExecuteGuardedDispatch("s-conc", fmt.Sprintf("w1-%d", i), "", "ok", 1, 0, func() error { return nil })
		}()
		go func() {
			defer wg.Done()
			errs <- w2.ExecuteGuardedDispatch("s-conc", fmt.Sprintf("w2-%d", i), "", "ok", 1, 0, func() error { return nil })
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent guarded dispatch failed: %v", err)
		}
	}
	rep := ReplayRecoveryWALForSession(walPath, key, "s-conc", 1)
	if rep.State != protocol.RecoveryClean || len(rep.Records) != 24 {
		t.Fatalf("expected 24 clean monotonic records, got state=%s len=%d diag=%s", rep.State, len(rep.Records), rep.Diagnostic)
	}
}

func TestWALR3GuardsTaskBindingLockFailClosedHWMSessionAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "r3.wal.jsonl")
	key := testWALKey()
	w, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// F2-01: session-level phase carrying non-empty TaskID MUST be rejected.
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, SessionID: "s1", TaskID: "t-bad", Phase: PhaseSessionRollback,
	}); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatalf("session phase with TaskID must fail order invariant, got %v", err)
	}
	// F2-01: task Gen or ClearEpoch mismatch across intent -> dispatch MUST be rejected.
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, ClearEpoch: 0, SessionID: "s1", TaskID: "t1", Phase: protocol.PhaseIntentRecorded,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 2, ClearEpoch: 0, SessionID: "s1", TaskID: "t1", Phase: protocol.PhaseDispatchStarted,
	}); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatalf("cross-gen dispatch_started must fail order invariant, got %v", err)
	}
	if _, err := w.AppendDurable(RecoveryWALRecord{
		Gen: 1, ClearEpoch: 1, SessionID: "s1", TaskID: "t1", Phase: protocol.PhaseDispatchStarted,
	}); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatalf("cross-epoch dispatch_started must fail order invariant, got %v", err)
	}

	// F2-03: persisted HWM owned by s1 rejects AppendDurable for s2 even on a fresh WAL handle (e.g. deleted/empty WAL)!
	if err := os.Remove(walPath); err != nil {
		t.Fatal(err)
	}
	wOther, err := OpenRecoveryWAL(walPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer wOther.Close()
	if _, err := wOther.AppendDurable(RecoveryWALRecord{
		Gen: 2, SessionID: "s2", TaskID: "t2", Phase: protocol.PhaseIntentRecorded,
	}); !errors.Is(err, ErrWALSessionMismatch) {
		t.Fatalf("expected ErrWALSessionMismatch against persisted HWM, got %v", err)
	}
	hwm, ok, err := readVerifiedHWM(walPath, key)
	if err != nil || !ok || hwm.SessionID != "s1" || hwm.MaxGen != 1 {
		t.Fatalf("persisted HWM must remain untouched for s1/gen=1, got %+v ok=%t err=%v", hwm, ok, err)
	}

	// B2: SetReadOnly(true) refuses any WAL write with ErrWALReadOnly and 0 external dispatches.
	wRO, _ := OpenRecoveryWAL(filepath.Join(dir, "ro.wal.jsonl"), key)
	defer wRO.Close()
	wRO.SetReadOnly(true)
	called := false
	if err := wRO.ExecuteGuardedDispatch("s-ro", "t1", "", "p", 1, 0, func() error {
		called = true
		return nil
	}); !errors.Is(err, ErrWALReadOnly) || called {
		t.Fatalf("read-only self-guard must refuse writes with ErrWALReadOnly, got err=%v called=%t", err, called)
	}

	// F2-02 / B1: OS lock failure (lock path obstructed by directory) fails closed with 0 writes.
	lockDirWAL := filepath.Join(dir, "blocked.wal.jsonl")
	if err := os.Mkdir(lockDirWAL+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	wBlocked, _ := OpenRecoveryWAL(lockDirWAL, key)
	defer wBlocked.Close()
	if _, err := wBlocked.AppendDurable(RecoveryWALRecord{
		Gen: 1, SessionID: "s-blk", TaskID: "t1", Phase: protocol.PhaseIntentRecorded,
	}); err == nil {
		t.Fatal("obstructed OS lock file must fail closed")
	}
	if _, statErr := os.Stat(lockDirWAL); !os.IsNotExist(statErr) {
		t.Fatalf("failed lock must not create WAL file, statErr=%v", statErr)
	}
}

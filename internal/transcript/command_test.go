package transcript

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func seedVerifiedCommand(w *RecoveryWAL, session, task, fp string, gen uint64) error {
	c := protocol.CommandIntent{SessionID: session, TaskID: task, CommandID: task, Gen: gen, WorktreeFingerprint: fp, Target: "seat", Payload: "request"}
	_, err := w.ExecuteCommand(c, faultReceipt)
	return err
}

func TestCommandConcurrentClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	handles := []*RecoveryWAL{faultOpen(t, path), faultOpen(t, path)}
	c := faultIntent()
	var calls atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			state, err := handles[i%2].ExecuteCommand(c, func(in protocol.CommandIntent) (protocol.ResultReceipt, error) {
				calls.Add(1)
				rep := ReplayRecoveryWAL(path, testWALKey(), 1)
				h, ok, e := readVerifiedHWM(path, testWALKey())
				if e != nil || !ok || h.MaxSeq != 2 || rep.LastSeq != 2 || rep.Records[1].Phase != protocol.PhaseDispatchStarted {
					t.Errorf("dispatch before checkpoint: %+v %v", h, e)
				}
				other := in
				other.Payload += " "
				if _, e := handles[1].ExecuteCommand(other, faultReceipt); !errors.Is(e, ErrCommandConflict) {
					t.Errorf("in-flight conflict: %v", e)
				}
				return faultReceipt(in)
			})
			if err != nil || (state.Phase != protocol.PhaseUnknown && state.Phase != protocol.PhaseReceiptSealed) {
				t.Errorf("state %s err=%v", state.Phase, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	rep := ReplayRecoveryWAL(path, testWALKey(), 1)
	if calls.Load() != 1 || rep.LastSeq != 3 || rep.State != protocol.RecoveryClean {
		t.Fatalf("calls=%d seq=%d %s", calls.Load(), rep.LastSeq, rep.Diagnostic)
	}
	got, err := faultOpen(t, path).ExecuteCommand(c, func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
		t.Fatal("duplicate dispatch")
		return protocol.ResultReceipt{}, nil
	})
	if err != nil || got.Phase != protocol.PhaseReceiptSealed || got.ResultDigest != rep.Records[2].ResultDigest {
		t.Fatalf("duplicate: %+v %v", got, err)
	}
}

func TestCommandRequiresVerifiedFinalResult(t *testing.T) {
	for _, kind := range []string{"nil", "pipe", "start", "ack", "mismatched", "tampered", "error"} {
		t.Run(kind, func(t *testing.T) {
			w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
			c := faultIntent()
			s, err := w.ExecuteCommand(c, func(in protocol.CommandIntent) (protocol.ResultReceipt, error) {
				r, e := faultReceipt(in)
				switch kind {
				case "nil":
					return protocol.ResultReceipt{}, nil
				case "pipe", "start", "ack":
					r.Verified = false
					r.Result = kind
					r.ResultDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(kind)))
				case "mismatched":
					r.CommandID = "other"
				case "tampered":
					r.Result += "!"
				case "error":
					e = errors.New("provider failed")
				}
				return r, e
			})
			if !errors.Is(err, ErrResultUnknown) || s.Phase != protocol.PhaseUnknown {
				t.Fatalf("state=%s %v", s.Phase, err)
			}
			rep := ReplayRecoveryWAL(w.path, testWALKey(), 1)
			if rep.State != protocol.RecoveryUnknown || rep.LastSeq != 3 || rep.Records[2].Phase != protocol.PhaseUnknown {
				t.Fatalf("%+v", rep)
			}
			if _, err := w.RetryInfrastructure(c, faultReceipt); err == nil {
				t.Fatal("retry after start")
			}
		})
	}
}

func TestLegacyTransportCannotSeal(t *testing.T) {
	w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
	if err := w.ExecuteGuardedDispatch("s", "t", "", "summary", 1, 0, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	rep := ReplayRecoveryWAL(w.path, testWALKey(), 1)
	if rep.State != protocol.RecoveryUnknown || rep.LastSeq != 3 || rep.Records[2].Phase != protocol.PhaseUnknown {
		t.Fatalf("%+v", rep)
	}
	for _, r := range []RecoveryWALRecord{
		{SessionID: "s", TaskID: "t", Gen: 1, Phase: protocol.PhaseReceiptSealed},
		rep.Records[0],
	} {
		if _, err := w.AppendDurable(r); !errors.Is(err, ErrWALOrderViolation) {
			t.Fatalf("unguarded record accepted: %v", err)
		}
	}
}

func TestCommandDoubleCrashAndLateEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	w := faultOpen(t, path)
	c := faultIntent()
	c.Infrastructure = true
	_, err := w.ExecuteCommand(c, func(protocol.CommandIntent) (protocol.ResultReceipt, error) { return protocol.ResultReceipt{}, nil })
	if !errors.Is(err, ErrResultUnknown) {
		t.Fatal(err)
	}
	r, _ := faultReceipt(c)
	if err := w.AppendLateEvidence(c, r); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordRecoveryCrash(c, "first"); err != nil {
		t.Fatal(err)
	}
	original := readCommandFile(t, path)
	w = faultOpen(t, path)
	for _, id := range []string{"first", "second", "third"} {
		if err := w.RecordRecoveryCrash(c, id); err != nil {
			t.Fatal(err)
		}
	}
	rep := ReplayRecoveryWAL(path, testWALKey(), 1)
	if !bytes.HasPrefix(readCommandFile(t, path), original) || rep.LastSeq != 6 || rep.Records[5].Phase != protocol.PhaseHalted {
		t.Fatalf("halt history %+v", rep)
	}
	w = faultOpen(t, path)
	if err := w.AppendLateEvidence(c, r); err != nil {
		t.Fatal(err)
	}
	r.Verified = false
	if err := w.AppendLateEvidence(c, r); err == nil {
		t.Fatal("unverified evidence accepted")
	}
	never := func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
		t.Fatal("reissued effect")
		return protocol.ResultReceipt{}, nil
	}
	state, err := w.ExecuteCommand(c, never)
	if err != nil || !state.QueueHalted || state.Phase != protocol.PhaseUnknown || state.ResultDigest != "" {
		t.Fatalf("state %+v %v", state, err)
	}
	if _, err := w.RetryInfrastructure(c, never); err == nil {
		t.Fatal("retry allowed")
	}
	c.CommandID = "independent"
	if _, err := w.ExecuteCommand(c, faultReceipt); err != nil {
		t.Fatal(err)
	}
	rep = ReplayRecoveryWAL(path, testWALKey(), 1)
	if rep.State != protocol.RecoveryUnknown || !rep.UnresolvedDispatch || rep.LastSeq != 10 ||
		rep.Records[6].Phase != protocol.PhaseLateEvidence || !rep.Commands["c"].QueueHalted {
		t.Fatalf("lost original effect: %+v", rep)
	}
}

func TestCommandBoundedRetry(t *testing.T) {
	for _, kind := range []string{"business", "success", "retry-fault", "halted"} {
		t.Run(kind, func(t *testing.T) {
			w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
			c := faultIntent()
			c.Infrastructure = kind != "business"
			injected := errors.New("dispatch sync")
			never := func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
				t.Fatal("unexpected dispatch")
				return protocol.ResultReceipt{}, nil
			}
			restore := brand.SetDurabilityHooks(faultAt(w.path, 2, "wal", injected))
			_, err := w.ExecuteCommand(c, never)
			restore()
			if !errors.Is(err, injected) {
				t.Fatal(err)
			}
			switch kind {
			case "success":
				s, e := w.RetryInfrastructure(c, faultReceipt)
				if e != nil || !s.RetryUsed || s.Phase != protocol.PhaseReceiptSealed {
					t.Fatalf("retry %+v %v", s, e)
				}
			case "retry-fault":
				restore = brand.SetDurabilityHooks(faultAt(w.path, 2, "wal", injected))
				_, err = w.RetryInfrastructure(c, never)
				restore()
				if !errors.Is(err, injected) {
					t.Fatal(err)
				}
			case "halted":
				for _, id := range []string{"a", "b"} {
					if e := w.RecordRecoveryCrash(c, id); e != nil {
						t.Fatal(e)
					}
				}
			}
			if _, err := faultOpen(t, w.path).RetryInfrastructure(c, never); !errors.Is(err, ErrWALOrderViolation) {
				t.Fatalf("retry not blocked: %v", err)
			}
		})
	}
}

func readCommandFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCommandUnsupportedOrChangedRecordStopsWrites(t *testing.T) {
	for _, kind := range []string{"legacy", "future", "extra", "duplicate", "digest", "verdict", "hwm"} {
		t.Run(kind, func(t *testing.T) {
			w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
			c := faultIntent()
			if _, err := w.ExecuteCommand(c, faultReceipt); err != nil {
				t.Fatal(err)
			}
			path := w.path
			if kind == "hwm" {
				path = hwmPathForWAL(path)
			}
			b := readCommandFile(t, path)
			var old, new string
			switch kind {
			case "legacy":
				old = `"version":2,`
			case "future":
				old, new = `"version":2`, `"version":3`
			case "extra", "hwm":
				old, new = "{", `{"extension":1,`
			case "duplicate":
				old, new = "{", `{"version":2,`
			case "digest":
				d, _ := c.RequestDigest()
				old, new = d, fmt.Sprintf("%064d", 1)
			case "verdict":
				old, new = `"verified":true`, `"verified":false`
			}
			bad := bytes.Replace(b, []byte(old), []byte(new), 1)
			if bytes.Equal(b, bad) {
				t.Fatal("bad fixture")
			}
			if err := os.WriteFile(path, bad, 0600); err != nil {
				t.Fatal(err)
			}
			wal, hwm := readCommandFile(t, w.path), readCommandFile(t, hwmPathForWAL(w.path))
			if _, err := w.AppendDurable(RecoveryWALRecord{SessionID: "s", Gen: 1, Phase: PhaseSessionRollback}); err == nil {
				t.Fatal("modified invalid journal")
			}
			if !bytes.Equal(wal, readCommandFile(t, w.path)) || !bytes.Equal(hwm, readCommandFile(t, hwmPathForWAL(w.path))) {
				t.Fatal("original lost")
			}
		})
	}
}

func TestCommandWALVersionBoundary(t *testing.T) {
	w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
	if _, err := w.ExecuteCommand(faultIntent(), faultReceipt); err != nil {
		t.Fatal(err)
	}
	r := ReplayRecoveryWAL(w.path, testWALKey(), 1).Records[0]
	// Reproduce the frozen v1 reader, which ignored unknown JSON fields.
	m := hmac.New(sha256.New, testWALKey())
	fmt.Fprintf(m, "seq=%d|gen=%d|sess=%s|task=%s|phase=%s|ce=%d|br=%s|fp=%s|sum=%s|ts=%d|prev=%s",
		r.Seq, r.Gen, r.SessionID, r.TaskID, r.Phase, r.ClearEpoch, r.BranchID, r.WorktreeFingerprint, r.Summary, r.RecordedAtUnix, r.PrevMAC)
	oldMAC := fmt.Sprintf("%x", m.Sum(nil))
	if r.MAC == oldMAC {
		t.Fatal("v1 would accept a v2 record")
	}
	old := faultOpen(t, filepath.Join(t.TempDir(), "legacy.wal"))
	legacy := struct {
		Seq     uint64                 `json:"seq"`
		Gen     uint64                 `json:"gen"`
		Session string                 `json:"session_id"`
		Task    string                 `json:"task_id"`
		Phase   protocol.DispatchPhase `json:"phase"`
		Epoch   uint64                 `json:"clear_epoch"`
		When    int64                  `json:"recorded_at_unix"`
		Prev    string                 `json:"prev_mac"`
		MAC     string                 `json:"mac"`
	}{1, 1, "s", "t", r.Phase, 0, r.RecordedAtUnix, "", oldMAC}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(old.path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecuteCommand(faultIntent(), faultReceipt); !errors.Is(err, ErrWALCorruptOrMissing) {
		t.Fatalf("legacy WAL: %v", err)
	}
	if !bytes.Equal(raw, readCommandFile(t, old.path)) {
		t.Fatal("legacy WAL changed")
	}
}

func TestCommandInterruptedSealAndMalformedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal")
	faultCrash(t, path, "receipt", 2)
	raw := append(readCommandFile(t, path), []byte("{not-json}\n")...)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	rep := ReplayRecoveryWAL(path, testWALKey(), 1)
	if !rep.TailTruncated || !rep.UnresolvedDispatch || rep.Commands["c"].Phase != protocol.PhaseUnknown {
		t.Fatalf("interrupted receipt surfaced as final: %+v", rep)
	}
}

func TestCommandDelayedCallbackAfterQueueHalt(t *testing.T) {
	w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
	c := faultIntent()
	state, err := w.ExecuteCommand(c, func(in protocol.CommandIntent) (protocol.ResultReceipt, error) {
		for _, id := range []string{"run-1", "run-2"} {
			if e := w.RecordRecoveryCrash(in, id); e != nil {
				return protocol.ResultReceipt{}, e
			}
		}
		return faultReceipt(in)
	})
	if err != nil || !state.QueueHalted || state.Phase != protocol.PhaseUnknown {
		t.Fatalf("%+v %v", state, err)
	}
	rep := ReplayRecoveryWAL(w.path, testWALKey(), 1)
	if rep.LastSeq != 5 || rep.Records[4].Phase != protocol.PhaseLateEvidence || rep.State != protocol.RecoveryUnknown {
		t.Fatalf("callback resolved halted effect: %+v", rep)
	}
}

func TestCommandRejectsInvalidTransitions(t *testing.T) {
	w := faultOpen(t, filepath.Join(t.TempDir(), "wal"))
	c := faultIntent()
	if _, err := w.ExecuteCommand(c, nil); err == nil {
		t.Fatal("accepted missing dispatcher")
	}
	if _, err := w.ExecuteCommand(c, faultReceipt); err != nil {
		t.Fatal(err)
	}
	rep := ReplayRecoveryWAL(w.path, testWALKey(), 1)
	r := rep.Records[2]
	for name, change := range map[string]func(*RecoveryWALRecord){
		"duplicate seal":  func(*RecoveryWALRecord) {},
		"task":            func(r *RecoveryWALRecord) { r.TaskID = "other" },
		"invalid result":  func(r *RecoveryWALRecord) { r.ResultDigest = "ACK" },
		"missing command": func(r *RecoveryWALRecord) { r.CommandID = "" },
		"wrong intent":    func(r *RecoveryWALRecord) { r.RequestDigest = r.ResultDigest },
		"legacy":          func(r *RecoveryWALRecord) { r.Version = 0 },
		"unknown phase":   func(r *RecoveryWALRecord) { r.Phase = "extension"; r.ResultDigest = ""; r.Verified = false },
	} {
		other := r
		change(&other)
		if _, err := transition(&rep, other); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := w.RecordRecoveryCrash(c, "crash"); err == nil {
		t.Fatal("stopped completed command")
	}
	if err := w.RecordRecoveryCrash(c, ""); err == nil {
		t.Fatal("missing crash ID")
	}
	c.Payload += "!"
	if err := w.RecordRecoveryCrash(c, "changed"); !errors.Is(err, ErrCommandConflict) {
		t.Fatal(err)
	}
	c.CommandID = "absent"
	if err := w.RecordRecoveryCrash(c, "missing"); !errors.Is(err, ErrWALOrderViolation) {
		t.Fatal(err)
	}
}

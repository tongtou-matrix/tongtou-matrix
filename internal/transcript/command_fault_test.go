package transcript

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func faultIntent() protocol.CommandIntent {
	return protocol.CommandIntent{SessionID: "s", TaskID: "t", CommandID: "c", Gen: 1, Target: "seat", Payload: "body"}
}

func faultReceipt(c protocol.CommandIntent) (protocol.ResultReceipt, error) {
	digest, err := c.RequestDigest()
	return protocol.ResultReceipt{
		CommandID: c.CommandID, RequestDigest: digest, Verified: true,
		Result: "done", ResultDigest: fmt.Sprintf("%x", sha256.Sum256([]byte("done"))),
	}, err
}

func faultOpen(t *testing.T, path string) *RecoveryWAL {
	t.Helper()
	w, err := OpenRecoveryWAL(path, testWALKey())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w
}

// Count only WAL data flushes. The HWM file and metadata also sync during
// each append. Fail once, leaving subsequent recovery I/O available.
func faultAt(path string, n int, step string, injected error) brand.DurabilityHooks {
	writes := 0
	renaming := false
	check := func(point string) error {
		if writes == n && point == step {
			step = ""
			return injected
		}
		return nil
	}
	return brand.DurabilityHooks{
		BeforeFileSync: func(p string) error {
			if p == path {
				writes++
				renaming = false
				return check("wal")
			}
			return check("hwm")
		},
		BeforeDirSync: func(string) error {
			if renaming {
				return check("rename-directory")
			}
			return check("directory")
		},
		BeforeRename: func(_, dst string) error {
			if dst == hwmPathForWAL(path) {
				renaming = true
				return check("rename")
			}
			return nil
		},
	}
}

func TestCommandDurabilityFaults(t *testing.T) {
	steps := []string{"wal", "directory", "hwm", "rename"}
	if runtime.GOOS != "windows" { // Windows uses a single write-through rename.
		steps = append(steps, "rename-directory")
	}
	for i, phase := range []string{"intent", "dispatch", "receipt"} {
		for _, step := range steps {
			t.Run(phase+"/"+step, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "command.wal")
				w := faultOpen(t, path)
				injected := errors.New("injected " + step)
				restore := brand.SetDurabilityHooks(faultAt(path, i+1, step, injected))
				defer restore()
				calls := 0
				state, err := w.ExecuteCommand(faultIntent(), func(c protocol.CommandIntent) (protocol.ResultReceipt, error) {
					calls++
					return faultReceipt(c)
				})
				if !errors.Is(err, injected) {
					t.Fatalf("expected injected error, got %v", err)
				}
				rep := ReplayRecoveryWALForSession(path, testWALKey(), "s", 0)
				if step == "wal" && (rep.LastSeq != uint64(i) || rep.TailTruncated || rep.AntiRollbackFailed) {
					t.Fatalf("failed flush must preserve exactly %d prior records, got seq=%d %s", i, rep.LastSeq, rep.Diagnostic)
				}
				if state.Phase != rep.Commands["c"].Phase {
					t.Fatalf("returned %s, replayed %s", state.Phase, rep.Commands["c"].Phase)
				}
				if phase != "receipt" {
					if calls != 0 {
						t.Fatalf("dispatched %d times before durability", calls)
					}
					return
				}
				if calls != 1 || rep.State != protocol.RecoveryUnknown || !rep.UnresolvedDispatch {
					t.Fatalf("receipt failure: calls=%d state=%s unresolved=%t %s", calls, rep.State, rep.UnresolvedDispatch, rep.Diagnostic)
				}
			})
		}
	}
}

const faultExit = 54

// Exit without Close or deferred cleanup. At the first boundary fail the
// next sync so the only durable record is the intent. At the second, exit
// directly inside the callback. At the third, exit while publishing the
// receipt HWM after the WAL line was flushed.
func TestCommandCrashHelper(t *testing.T) {
	path := os.Getenv("TONGTOU_TEST_COMMAND_WAL")
	if path == "" {
		return
	}
	w := faultOpen(t, path)
	stage := os.Getenv("TONGTOU_TEST_COMMAND_STAGE")
	failure := errors.New("interrupt second sync")
	switch stage {
	case "intent":
		defer brand.SetDurabilityHooks(faultAt(path, 2, "wal", failure))()
	case "receipt":
		renames := 0
		defer brand.SetDurabilityHooks(brand.DurabilityHooks{BeforeRename: func(_, dst string) error {
			if dst == hwmPathForWAL(path) {
				renames++
				if renames == 3 {
					os.Exit(faultExit)
				}
			}
			return nil
		}})()
	}
	_, err := w.ExecuteCommand(faultIntent(), func(c protocol.CommandIntent) (protocol.ResultReceipt, error) {
		switch stage {
		case "intent":
			t.Fatal("unexpected dispatch")
		case "dispatch":
			os.Exit(faultExit)
		}
		return faultReceipt(c)
	})
	if stage != "intent" || !errors.Is(err, failure) {
		t.Fatalf("unexpected dispatch return: %v", err)
	}
	os.Exit(faultExit)
}

func faultCrash(t *testing.T, path, stage string, hwmSeq uint64) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCommandCrashHelper$")
	cmd.Env = append(os.Environ(), "TONGTOU_TEST_COMMAND_WAL="+path, "TONGTOU_TEST_COMMAND_STAGE="+stage)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != faultExit {
		t.Fatalf("child did not reach crash point: %v %s", err, out)
	}
	hwm, ok, err := readVerifiedHWM(path, testWALKey())
	if err != nil || !ok || hwm.MaxSeq != hwmSeq {
		t.Fatalf("missing durable checkpoint %d: %+v %v", hwmSeq, hwm, err)
	}
}

func TestCommandCrashReopenNoResend(t *testing.T) {
	for _, tc := range []struct {
		stage       string
		state       protocol.RecoveryState
		seq, hwmSeq uint64
	}{
		{"intent", protocol.RecoveryPending, 1, 1},
		{"dispatch", protocol.RecoveryUnknown, 2, 2},
		{"receipt", protocol.RecoveryUnknown, 3, 2},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "command.wal")
			faultCrash(t, path, tc.stage, tc.hwmSeq)
			w := faultOpen(t, path)
			rep := ReplayRecoveryWALForSession(path, testWALKey(), "s", 1)
			if rep.State != tc.state || rep.LastSeq != tc.seq {
				t.Fatalf("unexpected restart: state=%s seq=%d %s", rep.State, rep.LastSeq, rep.Diagnostic)
			}
			_, err := w.ExecuteCommand(faultIntent(), func(protocol.CommandIntent) (protocol.ResultReceipt, error) {
				t.Fatal("replayed external effect after restart")
				return protocol.ResultReceipt{}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			// Advancing the HWM later must not silently promote an interrupted receipt.
			if _, err := w.AppendDurable(RecoveryWALRecord{SessionID: "s", Gen: 1, Phase: PhaseSessionRollback}); err != nil {
				t.Fatal(err)
			}
			if got := ReplayRecoveryWAL(path, testWALKey(), 1); got.State != tc.state {
				t.Fatalf("recovery state changed to %s", got.State)
			}
		})
	}
}

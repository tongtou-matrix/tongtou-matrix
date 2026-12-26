package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func b02PendingRow(t *testing.T, dir string) b02Unresolved {
	t.Helper()
	rows, err := b02Scan(dir)
	if err != nil || len(rows) != 1 {
		t.Fatalf("pending: %+v %v", rows, err)
	}
	return rows[0]
}

// Exit without running defers. The parent process must recover the on-disk
// state alone, including the supervisor's interrupted attempt.
func TestB02InterruptedChild(t *testing.T) {
	dir := os.Getenv("TT_B02_TEST_DIR")
	if dir == "" {
		return
	}
	kind := os.Getenv("TT_B02_ENTRY")
	switch kind {
	case "reconcile":
		err := b02Reconcile(dir, b02PendingRow(t, dir), func(b02Unresolved) error {
			os.Exit(72)
			return nil
		})
		t.Fatalf("unexpected supervisor return: %v", err)
	default:
		if os.Getenv("TT_B02_AT") == "receipt" {
			n := 0
			brand.SetDurabilityHooks(brand.DurabilityHooks{BeforeRename: func(_, dst string) error {
				if strings.HasSuffix(dst, ".wal.hwm.json") {
					n++
					if n == 3 {
						os.Exit(74)
					}
				}
				return nil
			}})
			b02TestEntry(t, dir, kind, func() {})
			t.Fatal("receipt was never written")
		}
		if os.Getenv("TT_B02_AT") == "intent" {
			n := 0
			brand.SetDurabilityHooks(brand.DurabilityHooks{BeforeFileSync: func(path string) error {
				if strings.HasSuffix(path, ".wal") && filepath.Base(filepath.Dir(path)) == b02Folder {
					n++
					if n == 2 {
						return errB02Fault
					}
				}
				return nil
			}})
			b02TestEntry(t, dir, kind, func() { t.Error("early dispatch") })
			os.Exit(71)
		}
		b02TestEntry(t, dir, kind, func() { os.Exit(73) })
		t.Fatal("did not reach external effect")
	}
}

func b02Interrupt(t *testing.T, dir, kind, at string, want int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestB02InterruptedChild$")
	cmd.Env = append(os.Environ(), "TT_B02_TEST_DIR="+dir, "TT_B02_ENTRY="+kind, "TT_B02_AT="+at)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != want {
		t.Fatalf("child %s %s: %v %s", kind, at, err, out)
	}
}

func TestB02EntryRestart(t *testing.T) {
	for _, kind := range []string{"web", "desktop", "handoff", "peer", "trio", "peer-cli", "run", "http"} {
		for _, at := range []string{"intent", "started", "receipt"} {
			t.Run(kind+"/"+at, func(t *testing.T) {
				dir := testStateDir(t)
				exit, phase := 71, protocol.PhaseIntentRecorded
				if at == "started" {
					exit, phase = 73, protocol.PhaseUnknown
				}
				if at == "receipt" {
					exit, phase = 74, protocol.PhaseUnknown
				}
				b02Interrupt(t, dir, kind, at, exit)
				row := b02PendingRow(t, dir)
				if row.Effect != phase {
					t.Fatalf("effect: %+v", row)
				}
				b02TestEntry(t, dir, kind, func() { t.Error("repeated after process death") })
				if b02PendingRow(t, dir) != row {
					t.Fatal("duplicate request changed recovery state")
				}
			})
		}
	}
}

func TestB02RecoveryQueueAndEvidence(t *testing.T) {
	dir := testStateDir(t)
	e := b02Effect{Dir: dir, Session: "supervisor", Entry: "cli", ID: "turn", Target: "local", Payload: "private input"}
	calls := 0
	send := func() (b02Result, error) { calls++; return b02Result{}, nil }
	if err := b02Dispatch(e, send); err != nil {
		t.Fatal(err)
	}
	row := b02PendingRow(t, dir)
	path := b02Path(filepath.Join(dir, b02Folder), e.Session)
	before, err := os.ReadFile(path)
	if err != nil || bytes.Contains(before, []byte(e.Payload.(string))) {
		t.Fatalf("private payload persisted: %v", err)
	}
	for range 2 {
		b02Interrupt(t, dir, "reconcile", "", 72)
		if r := b02PendingRow(t, dir); r != row {
			t.Fatalf("read-only scan changed queue: %+v", r)
		}
	}
	if err := b02Reconcile(dir, row, func(r b02Unresolved) error {
		if r.Queue != protocol.PhaseHalted || r.Effect != protocol.PhaseUnknown {
			t.Fatalf("not stopped: %+v", r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(after, before) {
		t.Fatal("original history changed")
	}
	rep := b02TerminalReplay(t, dir, e.Session)
	if len(rep.Records) != 5 || rep.Records[3].Phase != protocol.PhaseRecoveryCrash || rep.Records[4].Phase != protocol.PhaseHalted {
		t.Fatalf("crash and stop: %+v", rep.Records)
	}
	if err := b02Late(e, "verified answer"); err != nil {
		t.Fatal(err)
	}
	if err := b02LateByID(dir, e.Session, row.Command, "verified answer"); err != nil {
		t.Fatal(err)
	}
	code, out, diag := captureRun(t, "session", "pending", "--state-dir", dir, "--json", "--reconcile")
	if code != 0 || !strings.Contains(out, row.Command) || !strings.Contains(out, `"queue":"halted"`) || !strings.Contains(out, `"effect":"unknown"`) {
		t.Fatalf("missing CLI status: %d %s %s", code, out, diag)
	}
	got := b02PendingRow(t, dir)
	if got.Queue != protocol.PhaseHalted || got.Effect != protocol.PhaseUnknown || got.Evidence != 1 {
		t.Fatalf("late: %+v", got)
	}
	if err := b02Dispatch(e, send); !errors.Is(err, errB02Duplicate) || calls != 1 {
		t.Fatalf("replayed: %d %v", calls, err)
	}
}

func TestB02IncompleteScan(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	for _, sid := range []string{"healthy", "damaged"} {
		e := b02Effect{Dir: dir, Session: sid, Entry: "trio", Target: "lead", Payload: "prompt"}
		if err := b02TerminalDispatch(e, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(dir, b02Folder)
	if err := os.Remove(b02Path(root, "damaged")); err != nil {
		t.Fatal(err)
	}
	rows, err := b02Scan(dir)
	if err == nil || len(rows) != 1 || rows[0].Session != "healthy" {
		t.Fatalf("missing HWM warning or healthy command: %+v %v", rows, err)
	}
	snap, err := a.snapshot()
	if err != nil || snap["recovery_incomplete"] != true || len(snap["unresolved_commands"].([]b02Unresolved)) != 1 {
		t.Fatalf("snapshot: %v %v", snap["recovery_incomplete"], err)
	}
	key := filepath.Join(root, "transcript.key")
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if _, err := b02Scan(dir); err == nil {
		t.Fatal("scan accepted missing key")
	}
	if _, err := os.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing key was regenerated")
	}
}

func TestB02InfrastructureRetry(t *testing.T) {
	for _, mode := range []string{"ordinary", "infrastructure", "spent"} {
		t.Run(mode, func(t *testing.T) {
			e := b02Effect{Dir: testStateDir(t), Session: "retry", Entry: "start", ID: "turn", Target: "local", Payload: "body"}
			dispatch := b02Infrastructure
			if mode == "ordinary" {
				dispatch = b02Dispatch
			}
			calls := 0
			send := func() (b02Result, error) {
				calls++
				return b02Result{Verified: true, Evidence: "verified response"}, nil
			}
			failStart := func() {
				defer b02Fault(t, 2)()
				if err := dispatch(e, send); !errors.Is(err, errB02Fault) || calls != 0 {
					t.Fatalf("start: %v %d", err, calls)
				}
			}
			failStart()
			if mode == "spent" {
				failStart()
			}
			err := dispatch(e, send)
			if mode == "infrastructure" {
				if err != nil || calls != 1 {
					t.Fatalf("retry: %v %d", err, calls)
				}
			} else if !errors.Is(err, errB02Duplicate) || calls != 0 {
				t.Fatalf("unpermitted retry: %v %d", err, calls)
			}
			if err := dispatch(e, send); !errors.Is(err, errB02Duplicate) {
				t.Fatalf("excess retry: %v", err)
			}
			e.Payload = "different"
			if err := dispatch(e, send); !errors.Is(err, transcript.ErrCommandConflict) {
				t.Fatalf("unbound payload: %v", err)
			}
		})
	}
}

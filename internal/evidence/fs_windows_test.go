//go:build windows

package evidence

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func TestWinEvidenceRollbackReturnsUnsupported(t *testing.T) {
	// Verify a valid pack first so an unrelated manifest error cannot pass the test.
	state := filepath.Join(t.TempDir(), "state")
	h, err := brand.OpenStateDir(state, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	pack, _, err := BuildPack(PackInput{
		StateDir: state, PackID: "rollback-test", RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat,
		Summary: "objective: local rollback check", Rollback: map[string]any{"entries": []RollbackEntry{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	result, err := CheckRollback(pack, root)
	if !errors.Is(err, ErrUnsupportedPlatformIsolation) || !result.IntegrityOK || result.SafeToApply || result.ExitCode != 3 {
		t.Fatalf("CheckRollback: got %+v, %v", result, err)
	}
	if fd, err := openRollbackRoot(root); fd != -1 || !errors.Is(err, ErrUnsupportedPlatformIsolation) {
		t.Fatalf("openRollbackRoot: got %d, %v", fd, err)
	}
	if f, status, err := openRollbackAt(-1, "item.txt"); f != nil || status != "" || !errors.Is(err, ErrUnsupportedPlatformIsolation) {
		t.Fatalf("openRollbackAt: got %v, %q, %v", f, status, err)
	}
}

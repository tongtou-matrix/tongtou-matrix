//go:build !windows

package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func TestV0114_EvidenceHardlinkTOCTOURollbackSafeAndDupJSON(t *testing.T) {
	root := trustedTempDir(t)
	pack := packFixture(t, root, "v0114-safe", map[string][]byte{"note.txt": []byte("objective: clean\n")})
	target := trustedTempDir(t)
	file := filepath.Join(target, "target.txt")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("original"))
	rollback := map[string]any{"entries": []RollbackEntry{{Path: "target.txt", SHA256: hex.EncodeToString(sum[:])}}}
	pack2, _, err := BuildPack(PackInput{StateDir: root, PackID: "v0114-rollback", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: rollback, Summary: "objective: rollback\n"})
	if err != nil {
		t.Fatal(err)
	}
	match, err := CheckRollback(pack2, target)
	if err != nil || !match.SafeToApply || !match.PathSafe || !match.ContentMatch || match.ExitCode != 0 {
		t.Fatalf("match: %+v %v", match, err)
	}
	if err := os.WriteFile(file, []byte("drift"), 0600); err != nil {
		t.Fatal(err)
	}
	drift, err := CheckRollback(pack2, target)
	if err != nil || drift.SafeToApply || !drift.PathSafe || drift.ContentMatch || drift.ExitCode != 4 {
		t.Fatalf("drift: %+v %v", drift, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	missing, err := CheckRollback(pack2, target)
	if err != nil || missing.SafeToApply || !missing.PathSafe || missing.ContentMatch || missing.ExitCode != 4 {
		t.Fatalf("missing: %+v %v", missing, err)
	}
	unsafePack, _, err := BuildPack(PackInput{StateDir: root, PackID: "v0114-unsafe", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []RollbackEntry{{Path: "../escape", SHA256: hex.EncodeToString(sum[:])}}}, Summary: "objective: rollback\n"})
	if err != nil {
		t.Fatal(err)
	}
	unsafe, err := CheckRollback(unsafePack, target)
	if err != nil || unsafe.SafeToApply || unsafe.PathSafe || unsafe.ContentMatch || unsafe.ExitCode != 3 {
		t.Fatalf("unsafe: %+v %v", unsafe, err)
	}
	if err := rejectDuplicateKeys([]byte(`{"outer":[{"a":1,"a":2}]}`)); err == nil {
		t.Fatal("nested duplicate accepted")
	}
	attachment := filepath.Join(pack, "note.txt")
	if err := os.Link(attachment, filepath.Join(root, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(pack); err == nil {
		t.Fatal("hardlink accepted")
	}
	if err := os.Remove(filepath.Join(root, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(attachment, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(pack); err == nil {
		t.Fatal("broad file accepted")
	}
	if err := os.Chmod(attachment, 0600); err != nil {
		t.Fatal(err)
	}
	beforePackReadHook = func(name string) {
		if name != "note.txt" {
			return
		}
		beforePackReadHook = nil
		_ = os.Rename(attachment, attachment+".old")
		_ = os.WriteFile(attachment, []byte("replacement"), 0600)
	}
	t.Cleanup(func() { beforePackReadHook = nil })
	dir, err := openPackDirectory(pack)
	if err != nil {
		t.Fatal(err)
	}
	original, err := dir.read("note.txt")
	dir.close()
	if err != nil || string(original) != "objective: clean\n" {
		t.Fatalf("fd changed after replacement: %q %v", original, err)
	}
	inspect, err := InspectPack(pack)
	if err == nil || inspect.IntegrityOK || inspect.ReviewSatisfied || inspect.DrillOK || inspect.ExitCode != 3 || strings.TrimSpace(inspect.VerifyError) == "" {
		t.Fatalf("failed inspect flags: %+v %v", inspect, err)
	}
	gitProbe = func(_ int, name string, _ *unix.Stat_t, _ int) error {
		if name == ".git" {
			return unix.EACCES
		}
		return unix.ENOENT
	}
	t.Cleanup(func() { gitProbe = unix.Fstatat })
	if fd, e := openTrustedDir(root, false); e == nil {
		unix.Close(fd)
		t.Fatal("non-ENOENT .git probe accepted")
	}
}

func TestV0114_CheckRollbackAllowsGitWorktreeAndRejectsInvalidJSON(t *testing.T) {
	root := trustedTempDir(t)
	target := trustedTempDir(t)
	if err := os.Mkdir(filepath.Join(target, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, ".git", "config"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	pack, _, err := BuildPack(PackInput{StateDir: root, PackID: "git-rollback", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []RollbackEntry{}}, Summary: "objective: rollback\n"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckRollback(pack, target)
	if err != nil || !res.SafeToApply || res.ExitCode != 0 {
		t.Fatalf("git target rejected: %+v %v", res, err)
	}
	gitPack, _, err := BuildPack(PackInput{StateDir: root, PackID: "git-entry", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []RollbackEntry{{Path: ".git/config", SHA256: strings.Repeat("0", 64)}}}, Summary: "objective: rollback\n"})
	if err != nil {
		t.Fatal(err)
	}
	gitResult, err := CheckRollback(gitPack, target)
	if err != nil || gitResult.SafeToApply || gitResult.ExitCode != 3 {
		t.Fatalf("git metadata entry accepted: %+v %v", gitResult, err)
	}
	mixedCase, _, err := BuildPack(PackInput{StateDir: root, PackID: "mixed-git-entry", RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat,
		Rollback: map[string]any{"entries": []RollbackEntry{{Path: ".GIT/config", SHA256: strings.Repeat("0", 64)}}}, Summary: "objective: rollback\n"})
	if err != nil {
		t.Fatal(err)
	}
	caseResult, err := CheckRollback(mixedCase, target)
	if err != nil || caseResult.SafeToApply || caseResult.ExitCode != 3 || len(caseResult.Entries) != 1 || caseResult.Entries[0].Status != "UNSAFE_PATH" {
		t.Fatalf("mixed-case git metadata accepted: %+v %v", caseResult, err)
	}
	if inside, err := CheckRollback(pack, filepath.Join(target, ".git")); err == nil && inside.SafeToApply {
		t.Fatalf("rollback target inside .git accepted: %+v", inside)
	}
	for _, tc := range []struct {
		id    string
		value any
	}{{"missing", map[string]any{"action": "none"}}, {"unknown", map[string]any{"entries": []any{}, "action": "none"}},
		{"case-mixed", map[string]any{"entries": []any{}, "Entries": []any{}}}} {
		p, _, err := BuildPack(PackInput{StateDir: root, PackID: tc.id, RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: tc.value, Summary: "objective: rollback\n"})
		if err != nil {
			if tc.id == "case-mixed" && errors.Is(err, redact.ErrRedactionFailed) {
				continue // Rejected at construction, before CheckRollback.
			}
			t.Fatal(err)
		}
		res, err := CheckRollback(p, target)
		if err == nil || res.SafeToApply || res.ExitCode == 0 {
			t.Fatalf("invalid rollback accepted: %s %+v %v", tc.id, res, err)
		}
	}
}

func TestPack_AtomicPublishNoPartialDirOnFailure(t *testing.T) {
	root := trustedTempDir(t)
	_, err := writeImmutablePack(root, "atomic-fail", map[string][]byte{"a.txt": []byte("safe"), "bad/name": []byte("fail")})
	if err == nil {
		t.Fatal("expected write failure")
	}
	if _, err := os.Stat(filepath.Join(root, "evidence", "atomic-fail")); !os.IsNotExist(err) {
		t.Fatalf("partial pack published: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "evidence"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging debris: %v %v", entries, err)
	}
}

func TestV0114_RollbackFIFOAndDanglingPackTargetAreRejected(t *testing.T) {
	root := trustedTempDir(t)
	target := trustedTempDir(t)
	if err := unix.Mkfifo(filepath.Join(target, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := openRollbackRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	defer closeRollbackRoot(fd)
	type answer struct {
		status string
		err    error
	}
	result := make(chan answer, 1)
	go func() {
		file, status, err := openRollbackAt(fd, "fifo")
		if file != nil {
			_ = file.Close()
		}
		result <- answer{status, err}
	}()
	select {
	case got := <-result:
		if got.err != nil || got.status != "UNSAFE_PATH" {
			t.Fatalf("FIFO not rejected: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("FIFO blocked rollback inspection")
	}
	_ = packFixture(t, root, "seed-pack", nil)
	link := filepath.Join(root, "evidence", "dangling-pack")
	if err := os.Symlink(filepath.Join(root, "absent"), link); err != nil {
		t.Fatal(err)
	}
	_, _, err = BuildPack(PackInput{StateDir: root, PackID: "dangling-pack", RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat,
		Rollback: map[string]any{"entries": []any{}}, Summary: "objective: dangling\n"})
	if !errors.Is(err, ErrPackExists) {
		t.Fatalf("dangling pack target overwritten: %v", err)
	}
}

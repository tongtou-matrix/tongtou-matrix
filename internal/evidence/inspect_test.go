package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestV0112_EvidenceListInspectAndRollbackCheckReadOnly(t *testing.T) {
	root := trustedTempDir(t)
	missing := filepath.Join(root, "missing")
	list, err := ListPacks(missing)
	if err != nil || list != nil {
		t.Fatalf("missing root: %+v %v", list, err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("list created root: %v", err)
	}
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "item.txt"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte("old"))
	entry := RollbackEntry{Path: "item.txt", SHA256: hex.EncodeToString(h[:])}
	pack, _, err := BuildPack(PackInput{StateDir: root, PackID: "pack-a", RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat,
		Summary: "objective: test\n", Rollback: map[string]any{"entries": []RollbackEntry{entry}},
		Attachments: map[string][]byte{"note.txt": []byte("clean"), "image.bin": {0, 1, 2}}})
	if err != nil {
		t.Fatal(err)
	}
	list, err = ListPacks(filepath.Join(root, "evidence"))
	if err != nil || len(list) != 1 || list[0].PackID != "pack-a" || !list[0].IntegrityOK {
		t.Fatalf("list: %+v %v", list, err)
	}
	inspection, err := InspectPack(pack)
	if err != nil || !inspection.IntegrityOK || inspection.ExitCode != 4 ||
		inspection.ProofBoundary != CanonicalProofBoundaryV1 || len(inspection.Attachments) != 2 {
		t.Fatalf("inspection: %+v %v", inspection, err)
	}
	statuses := map[string]string{}
	for _, a := range inspection.Attachments {
		statuses[a.Name] = a.ContentScanStatus
	}
	if statuses["note.txt"] != ScannedClean || statuses["image.bin"] != HashOnlyNotScanned {
		t.Fatal(statuses)
	}
	check, err := CheckRollback(pack, target)
	if err != nil || check.ExitCode != 0 || !check.SafeToApply || check.Entries[0].Status != "MATCH" {
		t.Fatalf("match: %+v %v", check, err)
	}
	if err := os.WriteFile(filepath.Join(target, "item.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	check, err = CheckRollback(pack, target)
	if err != nil || check.ExitCode != 4 || check.Entries[0].Status != "DRIFT" {
		t.Fatalf("drift: %+v %v", check, err)
	}
	if err := os.Remove(filepath.Join(target, "item.txt")); err != nil {
		t.Fatal(err)
	}
	check, err = CheckRollback(pack, target)
	if err != nil || check.ExitCode != 4 || check.Entries[0].Status != "MISSING" {
		t.Fatalf("missing: %+v %v", check, err)
	}
	if err := os.Symlink(root, filepath.Join(target, "escape")); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
	} else {
		unsafePack, _, err := BuildPack(PackInput{StateDir: root, PackID: "unsafe", RouteMode: "fast",
			ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat,
			Summary: "objective: unsafe\n", Rollback: map[string]any{"entries": []RollbackEntry{{Path: "escape/item.txt", SHA256: entry.SHA256}}}})
		if err != nil {
			t.Fatal(err)
		}
		check, err = CheckRollback(unsafePack, target)
		if err != nil || check.ExitCode != 3 || check.SafeToApply || check.Entries[0].Status != "UNSAFE_PATH" {
			t.Fatalf("escape: %+v %v", check, err)
		}
	}
	if err := os.WriteFile(filepath.Join(pack, "summary.md"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	inspection, err = InspectPack(pack)
	if err == nil || inspection.IntegrityOK || inspection.ExitCode != 3 {
		t.Fatalf("tamper: %+v %v", inspection, err)
	}
	if _, err := os.Stat(filepath.Join(root, "state.db")); !os.IsNotExist(err) {
		t.Fatalf("inspection created SQLite: %v", err)
	}
	if strings.Contains(inspection.Summary, "tampered") {
		t.Fatal("unverified summary exposed")
	}
}

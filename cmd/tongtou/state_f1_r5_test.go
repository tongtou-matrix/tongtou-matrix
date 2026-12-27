package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

// TestF1R5ProductionUnlockedStartupRoutesToLeafWithoutTouchingLegacy verifies
// Codex R4 R3-1 and Grok R4 version_back read-only guard:
//   - Production `tongtou observe` without --passphrase-fd Halts on migrated M4.
//   - Production `tongtou observe --passphrase-fd N` unlocks Vault, routes
//     openAuditState("") to <leaf>/state, exits 0, and leaves legacy ~/.tongtou untouched.
//   - Production `newConfiguredWebApp` after unlockProcessVaultForStartup routes
//     openState("") to <leaf>/state without touching legacy ~/.tongtou.
//   - version_back (foreign writer in state.meta.json) blocks write-open cleanly.
func TestF1R5ProductionUnlockedStartupRoutesToLeafWithoutTouchingLegacy(t *testing.T) {
	home := realTempDir(t)
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	// Seed legacy ~/.tongtou via M0 startup and migrate to default protected leaf.
	legacy, err := openState("")
	if err != nil {
		t.Fatalf("seed legacy M0: %v", err)
	}
	leaf, err := brand.DefaultStateLeaf(home)
	if err != nil {
		t.Fatal(err)
	}
	vrk, err := InitVaultWithState(leaf, "prod-restart-pass", testVaultIter, func() time.Time { return time.Unix(1700030000, 0) })
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(vrk)
	if _, err := RunMigrationTxn(leaf, legacy.dir, vrk, "", nil); err != nil {
		t.Fatalf("migrate legacy -> leaf: %v", err)
	}

	// Capture legacy tree SHA-256 BEFORE any restart.
	legacyBefore, _, _, err := snapshotTreeStats(legacy.dir, false)
	if err != nil {
		t.Fatalf("snapshot legacy before: %v", err)
	}

	// 1. Locked production `tongtou observe` MUST fail closed (exit 1).
	if code := run([]string{"observe"}); code == 0 {
		t.Fatal("locked production `tongtou observe` must fail closed on migrated M4")
	}

	// 2. Unlocked production `tongtou observe --passphrase-fd N` MUST succeed (exit 0)
	//    and open <leaf>/state without touching legacy ~/.tongtou!
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw.WriteString("prod-restart-pass\n")
	_ = pw.Close()
	code := run([]string{"observe", "--passphrase-fd", fmt.Sprintf("%d", pr.Fd())})
	_ = pr.Close()
	if code != 0 {
		t.Fatalf("unlocked production `tongtou observe --passphrase-fd` expected exit 0, got %d", code)
	}
	// Verify <leaf>/state/audit.jsonl was opened on the migrated leaf.
	if _, err := os.Stat(filepath.Join(leafStateDirPath(leaf), "audit.jsonl")); err != nil {
		t.Fatalf("expected audit.jsonl on migrated leaf state dir, got err=%v", err)
	}

	// 3. Production web startup path (unlockProcessVaultForStartup -> newConfiguredWebApp)
	//    routes openState("") directly to <leaf>/state!
	worktree := realTempDir(t)
	pr2, pw2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw2.WriteString("prod-restart-pass\n")
	_ = pw2.Close()
	cleanup, err := unlockProcessVaultForStartup(int(pr2.Fd()))
	_ = pr2.Close()
	if err != nil {
		t.Fatalf("unlockProcessVaultForStartup: %v", err)
	}
	app, err := newConfiguredWebApp("en", "", worktree, false)
	cleanup()
	if err != nil {
		t.Fatalf("newConfiguredWebApp after vault unlock: %v", err)
	}
	if app.state.dir != leafStateDirPath(leaf) {
		t.Fatalf("production web startup routed to %q, want %q", app.state.dir, leafStateDirPath(leaf))
	}

	// Verify legacy ~/.tongtou remained 100% untouched across both production restarts!
	legacyAfter, _, _, err := snapshotTreeStats(legacy.dir, false)
	if err != nil {
		t.Fatalf("snapshot legacy after: %v", err)
	}
	if legacyAfter != legacyBefore {
		t.Fatalf("legacy ~/.tongtou was mutated during unlocked M4 restart! before=%s after=%s", legacyBefore, legacyAfter)
	}

	// 4. version_back (foreign writer in state.meta.json) blocks write-open cleanly (Grok R4 note).
	metaPath := filepath.Join(leafStateDirPath(leaf), stateMetaFilename)
	rawMeta, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta StateLeafMeta
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		t.Fatal(err)
	}
	meta.WriterVersion = "v1.0.9-foreign"
	modMeta, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(metaPath, append(modMeta, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openStateWithVRK("", vrk); !errors.Is(err, ErrMigrationHalted) {
		t.Fatalf("version_back must block write-open, got err=%v", err)
	}
}

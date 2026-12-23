package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func pinTestUpdateTrust(t *testing.T, keyID, pubHex, rootID, rootHex, nextID, nextHex, trans string) {
	t.Helper()
	oKeyID, oPub, oRootID, oRootPub := ReleaseKeyID, ReleasePublicKeyHex, ReleaseRootKeyID, ReleaseRootPublicKeyHex
	oNextID, oNextPub, oTrans, oSeq := ReleaseNextKeyID, ReleaseNextPublicKeyHex, ReleaseTransitionWindow, EmbeddedBuildMonotonicSeqStr
	ReleaseKeyID, ReleasePublicKeyHex = keyID, pubHex
	ReleaseRootKeyID, ReleaseRootPublicKeyHex = rootID, rootHex
	ReleaseNextKeyID, ReleaseNextPublicKeyHex = nextID, nextHex
	ReleaseTransitionWindow = trans
	t.Cleanup(func() {
		ReleaseKeyID, ReleasePublicKeyHex = oKeyID, oPub
		ReleaseRootKeyID, ReleaseRootPublicKeyHex = oRootID, oRootPub
		ReleaseNextKeyID, ReleaseNextPublicKeyHex = oNextID, oNextPub
		ReleaseTransitionWindow, EmbeddedBuildMonotonicSeqStr = oTrans, oSeq
	})
}

func TestUpdateF5EG13aBuildPinnedTrustNoArgvOverrideAndRollback(t *testing.T) {
	pinTestUpdateTrust(t, "", "", "", "", "", "", "")

	// EG-13a: without build-pinned anchors, update fails closed before network!
	code, out, diag := captureRun(t, "update", "--check", "--json")
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_DISABLED_EG13A") {
		t.Fatalf("expected ERR_UPDATE_DISABLED_EG13A, got code=%d out=%q diag=%q", code, out, diag)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil || payload["update_enabled"] != false || payload["evidence_gap"] != "EG-13a" {
		t.Fatalf("unexpected EG-13a JSON payload: %q err=%v", out, err)
	}

	// F5-03: CLI rejects --pubkey-hex argv substitution BOTH when unprovisioned AND when provisioned!
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	rootPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if code, _, _ := captureRun(t, "update", "--check", "--pubkey-hex", hex.EncodeToString(pub)); code == 0 {
		t.Fatal("CLI must reject --pubkey-hex flag when unprovisioned")
	}
	pinTestUpdateTrust(t, "rel-2026", hex.EncodeToString(pub), "root-1", hex.EncodeToString(rootPub), "", "", "")
	if code, _, _ := captureRun(t, "update", "--check", "--pubkey-hex", hex.EncodeToString(pub)); code == 0 {
		t.Fatal("CLI must reject --pubkey-hex flag even when build anchors are provisioned")
	}

	// F5-06: conflicting --check + --rollback MUST fail closed without writing disk!
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "tongtou")
	_ = os.WriteFile(bin, []byte("v1.1.0"), 0o755)
	if code, _, diag := captureRun(t, "update", "--check", "--rollback", "--target-bin", bin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_CONFLICTING_FLAGS") {
		t.Fatalf("conflicting flags must fail closed, got code=%d diag=%q", code, diag)
	}

	// F5-07: --rollback on deb channel or /opt/tongtou-matrix/ MUST fail closed!
	if code, _, diag := captureRun(t, "update", "--rollback", "--install-channel", "deb", "--target-bin", bin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_DEB_SYSTEM_MANAGED") {
		t.Fatalf("rollback on deb channel must fail closed, got code=%d diag=%q", code, diag)
	}
	if resolveInstallChannel("cli", "/opt/tongtou-matrix/tongtou") != "deb" {
		t.Fatal("system-managed /opt/tongtou-matrix path must override explicit cli flag")
	}
	if resolveInstallChannel("cli", "/opt/tongtou-matrix/../tongtou-matrix/tongtou") != "deb" {
		t.Fatal("relative traversal to /opt/tongtou-matrix must resolve to deb")
	}
	if runtime.GOOS != "windows" {
		alias := filepath.Join(tmp, "opt-alias")
		_ = os.Symlink("/opt/tongtou-matrix/tongtou", alias)
		if resolveInstallChannel("cli", alias) != "deb" {
			t.Fatal("symlink alias to /opt/tongtou-matrix must resolve to deb")
		}
	}

	// Local rollback without pinned .prev.sha256 MUST fail closed; with valid sidecar restores cleanly!
	_ = os.WriteFile(bin+".prev", []byte("v1.0.0-prev"), 0o755)
	if code, _, diag := captureRun(t, "update", "--rollback", "--target-bin", bin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_ROLLBACK_UNAVAILABLE") {
		t.Fatalf("unpinned .prev without .sha256 must fail closed, got code=%d diag=%q", code, diag)
	}
	_ = os.WriteFile(bin+".prev.sha256", []byte(sha256HexBytes([]byte("v1.0.0-prev"))+"\n"), 0o600)
	if code, out, diag := captureRun(t, "update", "--rollback", "--target-bin", bin, "--json"); code != 0 {
		t.Fatalf("pinned local rollback failed: code=%d out=%q diag=%q", code, out, diag)
	}
	if got, _ := os.ReadFile(bin); string(got) != "v1.0.0-prev" {
		t.Fatalf("expected restored v1.0.0-prev bytes, got %q", got)
	}
}

func TestUpdateF5R3FlockRecoveryHWSaveRollbackReadOnlyDebAndAllGates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell and chmod 0500 tests")
	}
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	curPub, curPriv, _ := ed25519.GenerateKey(rand.Reader)
	nextPub, nextPriv, _ := ed25519.GenerateKey(rand.Reader)
	pinTestUpdateTrust(t, "rel-2026", hex.EncodeToString(curPub), "root-1", hex.EncodeToString(rootPub), "", "", "")

	fakeBin := []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'tongtou 1.1.0'; exit 0; fi\nexit 0\n")
	goodSHA := sha256HexBytes(fakeBin)

	var activeBody []byte
	var mux http.ServeMux
	meshHandlerTransport(t, &mux)
	const baseURL = "http://127.0.0.1:0"
	mux.HandleFunc("/m.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(activeBody) })
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(fakeBin) })

	now := time.Now().UTC()
	cliArt := seal.UpdateArtifact{
		Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou-bin",
		PackageType: "cli", URL: baseURL + "/bin", SizeBytes: int64(len(fakeBin)), SHA256: goodSHA,
	}
	debArt := seal.UpdateArtifact{
		Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou-matrix_1.1.0.deb",
		PackageType: "deb", URL: baseURL + "/bin", SizeBytes: int64(len(fakeBin)), SHA256: goodSHA,
	}

	dir := t.TempDir()
	targetBin := filepath.Join(dir, "tongtou")
	origBin := []byte("#!/bin/sh\necho 'tongtou 1.0.0'\n")
	_ = os.WriteFile(targetBin, origBin, 0o755)
	baseArgs := []string{"update", "--manifest-url", baseURL + "/m.json", "--target-bin", targetBin}

	// B3/F5-02: legacy v1 manifest MUST be rejected.
	activeBody = []byte(`{"schema":"tongtou-release-v1","version":"1.1.0","artifacts":{}}`)
	if code, _, diag := captureRun(t, baseArgs...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_SCHEMA") {
		t.Fatalf("legacy v1 manifest must be rejected, got code=%d diag=%q", code, diag)
	}

	// B2/F5-01: Stale leftover .update.lock file from a crashed process does NOT wedge tongtou update!
	_ = os.WriteFile(targetBin+".update.lock", []byte("stale-from-crash"), 0o600)
	m10 := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.0", MonotonicSeq: 10,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-2026", Artifacts: []seal.UpdateArtifact{debArt, cliArt},
	}
	_ = seal.SignUpdateManifestV2(&m10, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(m10)
	if code, out, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--json")...); code != 0 || !strings.Contains(out, `"monotonic_seq":10`) {
		t.Fatalf("stale lock must auto-recover via flock, got code=%d out=%q diag=%q", code, out, diag)
	}
	// Active flock held concurrently blocks both upgrade and rollback with ERR_UPDATE_LOCKED!
	unlockHeld, err := acquireUpdateTargetLock(targetBin)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, diag := captureRun(t, "update", "--rollback", "--target-bin", targetBin); code == 0 || !strings.Contains(diag, "ERR_UPDATE_LOCKED") {
		unlockHeld()
		t.Fatalf("concurrent rollback under active lock must fail ERR_UPDATE_LOCKED, got code=%d diag=%q", code, diag)
	}
	unlockHeld()

	// Replay seq=10 without --hw-file MUST fail ERR_UPDATE_DOWNGRADE!
	if code, _, diag := captureRun(t, baseArgs...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_DOWNGRADE") {
		t.Fatalf("default HW replay must fail ERR_UPDATE_DOWNGRADE, got code=%d diag=%q", code, diag)
	}

	// B1/F5-01: Injected post-swap SaveUpdateHighWater failure (after .pending + swap succeeded!)
	// MUST automatically roll back target2 to origBin AND clear .pending!
	dir2 := t.TempDir()
	target2 := filepath.Join(dir2, "tongtou")
	_ = os.WriteFile(target2, origBin, 0o755)
	origSave := saveUpdateHighWaterFn
	saveUpdateHighWaterFn = func(string, seal.UpdateHighWaterState) error {
		return errors.New("injected post-swap hw save error")
	}
	code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", target2)
	saveUpdateHighWaterFn = origSave
	if code == 0 || !strings.Contains(diag, "ERR_UPDATE_HW_SAVE") {
		t.Fatalf("post-swap HW save fault must fail ERR_UPDATE_HW_SAVE, got code=%d diag=%q", code, diag)
	}
	if afterFail, _ := os.ReadFile(target2); string(afterFail) != string(origBin) {
		t.Fatalf("B1 failed: post-swap HW save fault did not restore origBin! got %q", afterFail)
	}
	hw2Default := filepath.Join(dir2, ".tongtou-update-hw.json")
	if _, serr := os.Stat(pendingJournalPath(hw2Default)); !os.IsNotExist(serr) {
		t.Fatal("successful rollback after post-swap HW save fault must clean .pending")
	}

	// F5-01: Unreadable prior binary MUST fail ERR_UPDATE_PRIOR_READ BEFORE writing .pending!
	dirUnreadable := t.TempDir()
	targetUnreadable := filepath.Join(dirUnreadable, "tongtou")
	_ = os.WriteFile(targetUnreadable, origBin, 0o000)
	t.Cleanup(func() { _ = os.Chmod(targetUnreadable, 0o755) })
	if code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", targetUnreadable); code == 0 || !strings.Contains(diag, "ERR_UPDATE_PRIOR_READ") {
		t.Fatalf("unreadable prior binary must fail ERR_UPDATE_PRIOR_READ, got code=%d diag=%q", code, diag)
	}
	if _, serr := os.Stat(pendingJournalPath(filepath.Join(dirUnreadable, ".tongtou-update-hw.json"))); !os.IsNotExist(serr) {
		t.Fatal("unreadable prior binary must stop before writing .pending")
	}

	// F5-01: Legacy .pending missing PriorAbsent=true when target is missing MUST retain .pending and fail!
	dirLegacy := t.TempDir()
	targetMissing := filepath.Join(dirLegacy, "tongtou")
	canonMissing, _ := canonicalUpdateTarget(targetMissing)
	hwLegacy := filepath.Join(dirLegacy, ".tongtou-update-hw.json")
	_ = writePendingUpdateCommit(hwLegacy, pendingUpdateCommit{
		TargetPath: canonMissing, ExpectedBinSHA256: goodSHA, MonotonicSeq: 10,
	})
	if code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", targetMissing); code == 0 || !strings.Contains(diag, "ERR_UPDATE_PENDING_UNREADABLE") {
		t.Fatalf("legacy .pending without PriorAbsent on missing target must fail closed, got code=%d diag=%q", code, diag)
	}
	if _, serr := os.Stat(pendingJournalPath(hwLegacy)); serr != nil {
		t.Fatal("legacy .pending without PriorAbsent must be retained on disk")
	}

	// F5-01: Shared hw-file + identical relative filename "tongtou" across two CWDs MUST mismatch!
	cwdA, cwdB := t.TempDir(), t.TempDir()
	sharedHW := filepath.Join(t.TempDir(), "shared-hw.json")
	canonA, _ := canonicalUpdateTarget(filepath.Join(cwdA, "tongtou"))
	_ = writePendingUpdateCommit(sharedHW, pendingUpdateCommit{
		TargetPath: canonA, ExpectedBinSHA256: goodSHA, MonotonicSeq: 10,
	})
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	_ = os.Chdir(cwdB)
	if code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", "tongtou", "--hw-file", sharedHW); code == 0 || !strings.Contains(diag, "ERR_UPDATE_PENDING_TARGET_MISMATCH") {
		t.Fatalf("same relative name in different CWD must fail ERR_UPDATE_PENDING_TARGET_MISMATCH, got code=%d diag=%q", code, diag)
	}
	_ = os.Chdir(origWD)

	// F5-01 crash reconciliation: wrong TargetPath AND unreadable target MUST retain .pending and stop!
	dirCrash := t.TempDir()
	targetCrash := filepath.Join(dirCrash, "tongtou")
	canonCrash, _ := canonicalUpdateTarget(targetCrash)
	_ = os.WriteFile(targetCrash, fakeBin, 0o755)
	hwCrash := filepath.Join(dirCrash, ".tongtou-update-hw.json")
	_ = seal.SaveUpdateHighWater(hwCrash, seal.UpdateHighWaterState{PersistedMonotonicSeq: 1, EmbeddedBuildMonotonicSeq: 1})
	// 1) Wrong TargetPath -> fails ERR_UPDATE_PENDING_TARGET_MISMATCH and retains .pending!
	_ = writePendingUpdateCommit(hwCrash, pendingUpdateCommit{
		TargetPath: filepath.Join(dirCrash, "other-bin"), ExpectedBinSHA256: goodSHA, MonotonicSeq: 10,
	})
	if code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", targetCrash); code == 0 || !strings.Contains(diag, "ERR_UPDATE_PENDING_TARGET_MISMATCH") {
		t.Fatalf("wrong pending target must fail closed, got code=%d diag=%q", code, diag)
	}
	if _, serr := os.Stat(pendingJournalPath(hwCrash)); serr != nil {
		t.Fatal("wrong target mismatch must retain .pending journal")
	}
	// 2) Unreadable target -> fails ERR_UPDATE_PENDING_UNREADABLE and retains .pending!
	_ = writePendingUpdateCommit(hwCrash, pendingUpdateCommit{
		TargetPath: canonCrash, PriorBinSHA256: sha256HexBytes(origBin), ExpectedBinSHA256: goodSHA, MonotonicSeq: 10,
	})
	_ = os.Chmod(targetCrash, 0o000)
	if code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", targetCrash); code == 0 || !strings.Contains(diag, "ERR_UPDATE_PENDING_UNREADABLE") {
		_ = os.Chmod(targetCrash, 0o755)
		t.Fatalf("unreadable pending target must fail closed, got code=%d diag=%q", code, diag)
	}
	_ = os.Chmod(targetCrash, 0o755)
	if _, serr := os.Stat(pendingJournalPath(hwCrash)); serr != nil {
		t.Fatal("unreadable target must retain .pending journal")
	}
	// 3) Readable target matching ExpectedBinSHA256 -> reconciles hwCrash to 10, removes .pending, and blocks seq=10 replay!
	if code, _, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", targetCrash); code == 0 || !strings.Contains(diag, "ERR_UPDATE_DOWNGRADE") {
		t.Fatalf("crash reconciliation must advance floor to 10 and block replay, got code=%d diag=%q", code, diag)
	}
	reconciledHW, rerr := seal.LoadUpdateHighWater(hwCrash, 1)
	if rerr != nil || reconciledHW.PersistedMonotonicSeq != 10 {
		t.Fatalf("crash reconciliation did not persist seq=10, got %+v err=%v", reconciledHW, rerr)
	}
	if _, serr := os.Stat(pendingJournalPath(hwCrash)); !os.IsNotExist(serr) {
		t.Fatal("reconciled .pending journal should be cleaned after HW save succeeds")
	}

	// F5-07: Read-only 0500 install directory on deb channel MUST complete announcement AND disclose unwritable HW state!
	roOptDir := filepath.Join(t.TempDir(), "ro-opt")
	_ = os.Mkdir(roOptDir, 0o700)
	roTarget := filepath.Join(roOptDir, "tongtou")
	_ = os.WriteFile(roTarget, origBin, 0o755)
	_ = os.Chmod(roOptDir, 0o500)
	t.Cleanup(func() { _ = os.Chmod(roOptDir, 0o700) })
	m11 := m10
	m11.MonotonicSeq = 11
	m11.Signatures = nil
	m11.Artifacts = []seal.UpdateArtifact{cliArt, debArt}
	_ = seal.SignUpdateManifestV2(&m11, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(m11)
	if code, out, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", roTarget, "--install-channel", "deb", "--hw-file", filepath.Join(t.TempDir(), "user-hw.json"), "--json"); code != 0 || !strings.Contains(out, `"deb_system_managed":true`) {
		t.Fatalf("F5-07 failed: read-only deb dir announcement failed: code=%d out=%q diag=%q", code, out, diag)
	}
	// Unreadable hw-file on deb channel must disclose hw_state_unavailable:true!
	badDebHW := filepath.Join(dir2, "unreadable-dir-as-hw")
	_ = os.Mkdir(badDebHW, 0o700)
	if code, out, diag := captureRun(t, "update", "--manifest-url", baseURL+"/m.json", "--target-bin", roTarget, "--install-channel", "deb", "--hw-file", badDebHW, "--json"); code != 0 || !strings.Contains(out, `"hw_state_unavailable":true`) {
		t.Fatalf("F5-07 failed: deb announcement must disclose hw_state_unavailable, got code=%d out=%q diag=%q", code, out, diag)
	}

	// F5-05: Transition window via build-pinned next key rejects single-sig and accepts dual-sig!
	ReleaseNextKeyID, ReleaseNextPublicKeyHex, ReleaseTransitionWindow = "rel-2027", hex.EncodeToString(nextPub), "true"
	if code, _, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--check")...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("transition window must reject single-sig, got code=%d diag=%q", code, diag)
	}
	_ = seal.SignUpdateManifestV2(&m11, "rel-2027", nextPriv)
	activeBody, _ = json.Marshal(m11)
	if code, _, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--check")...); code != 0 {
		t.Fatalf("transition window dual-sig must pass, got code=%d diag=%q", code, diag)
	}
	ReleaseNextKeyID, ReleaseNextPublicKeyHex, ReleaseTransitionWindow = "", "", ""

	// F5-04: Cross-invocation revocation persistence!
	mRev := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.0", MonotonicSeq: 12,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-2026", Artifacts: []seal.UpdateArtifact{cliArt},
	}
	rev := seal.UpdateRevocation{RevokedKeyIDs: []string{"rel-2026"}, RevocationSeq: 1}
	_ = seal.SignUpdateRevocation(&rev, rootPriv)
	mRev.Revocation = &rev
	_ = seal.SignUpdateManifestV2(&mRev, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(mRev)
	if code, _, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--check")...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("revoked key manifest must fail, got code=%d diag=%q", code, diag)
	}
	mNoRev := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.0", MonotonicSeq: 13,
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		KeyID: "rel-2026", Artifacts: []seal.UpdateArtifact{cliArt},
	}
	_ = seal.SignUpdateManifestV2(&mNoRev, "rel-2026", curPriv)
	activeBody, _ = json.Marshal(mNoRev)
	if code, _, diag := captureRun(t, append(append([]string(nil), baseArgs...), "--check")...); code == 0 || !strings.Contains(diag, "ERR_UPDATE_KEY_REJECTED") {
		t.Fatalf("F5-04 failed: persisted revocation must survive across invocations, got code=%d diag=%q", code, diag)
	}
}

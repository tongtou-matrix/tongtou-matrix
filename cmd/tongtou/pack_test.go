package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

func packTestRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func packWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func packRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func packFixture(t *testing.T) packResult {
	t.Helper()
	root := packTestRoot(t)
	out := filepath.Join(root, "Alice's files $HOME")
	packWrite(t, filepath.Join(root, "report.txt"), []byte("objective: release candidate\n"))
	code, stdout, diag := captureRun(t, "pack", "--worktree", root, "--artifact", "report.txt",
		"--task", "release-1", "--out", out, "--json")
	var r packResult
	if code != 0 || diag != "" || json.Unmarshal([]byte(stdout), &r) != nil {
		t.Fatalf("pack: %d %q %q", code, stdout, diag)
	}
	if r.Dir != filepath.Join(out, "evidence", "release-1") || r.Anchor != filepath.Join(out, "trust-anchor.json") ||
		r.AnchorSHA256 != digestHex(packRead(t, r.Anchor)) || r.KeyTier != localPackTier || r.OfficialPass {
		t.Fatalf("invalid pack result: %+v", r)
	}
	sep := string(filepath.Separator)
	quoted := "'" + root + sep + "Alice'\\''s files $HOME" + sep
	want := "tongtou verify --dir " + quoted + "evidence" + sep + "release-1' --anchor " + quoted + "trust-anchor.json' --anchor-sha256 " + r.AnchorSHA256
	if r.VerifyCommand != want {
		t.Fatalf("copyable command: %q, want %q", r.VerifyCommand, want)
	}
	return r
}

func checkPackVerify(t *testing.T, r packResult, code int, status string) {
	t.Helper()
	got, stdout, diag := captureRun(t, "verify", "--json", "--dir", r.Dir, "--anchor", r.Anchor, "--anchor-sha256", r.AnchorSHA256)
	var result struct {
		Status   string
		Detail   string
		Official *bool `json:"official_pass"`
	}
	if got != code || json.Unmarshal([]byte(stdout), &result) != nil || result.Status != status ||
		result.Official == nil || *result.Official || code == 0 && !strings.Contains(result.Detail, localPackTier) {
		t.Fatalf("verify: %d %q %q, want %d %s without approval", got, stdout, diag, code, status)
	}
}

func TestPackSignedLocalOnlyAndArtifactTamper(t *testing.T) {
	prevPath, prevPin := evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256
	r := packFixture(t)
	var a evidence.TrustAnchor
	if err := json.Unmarshal(packRead(t, r.Anchor), &a); err != nil || a.KeyTier != localPackTier || a.TaskID != "release-1" {
		t.Fatal("wrong task or tier")
	}
	var m evidence.EvidenceManifestV2
	if err := json.Unmarshal(packRead(t, filepath.Join(r.Dir, "manifest.json")), &m); err != nil {
		t.Fatal(err)
	}
	if m.OfficialPass || m.CanStampIndependent || m.ReviewSatisfied || len(m.ReviewTickets) != 0 ||
		m.Signature == "" || m.PolicySnapshot.Signature == "" || m.Author.OriginSeat != "" || m.ExportedAuditChainValid {
		t.Fatal("missing signature or invented provenance")
	}
	path := filepath.Join(r.Dir, "report.txt")
	raw := packRead(t, path)
	if string(raw) != "objective: release candidate\n" || len(m.Artifacts) != 1 || m.Artifacts[0].SHA256 != digestHex(raw) {
		t.Fatal("real input missing from signed evidence")
	}
	checkPackVerify(t, r, 0, "LOCAL_PASS")
	raw[0] ^= 1
	packWrite(t, path, raw)
	checkPackVerify(t, r, 1, "REJECT")
	if evidence.PinnedTrustAnchorPath != prevPath || evidence.PinnedTrustAnchorSHA256 != prevPin {
		t.Fatal("CLI leaked the local pin")
	}
}

func TestPackRequiresExactDevAnchor(t *testing.T) {
	r := packFixture(t)
	if code, _, _ := captureRun(t, "verify", "--dir", r.Dir); code != 1 {
		t.Fatal("accepted without pin")
	}
	bad := r
	bad.AnchorSHA256 = strings.Repeat("0", 64)
	checkPackVerify(t, bad, 1, "REJECT")
	other := packFixture(t)
	if other.AnchorSHA256 == r.AnchorSHA256 {
		t.Fatal("expected fresh key")
	}
	other.Dir = r.Dir
	checkPackVerify(t, other, 1, "REJECT")
	raw := packRead(t, r.Anchor)
	for _, changed := range [][]byte{
		append(bytes.Clone(raw), '\n'),
		bytes.Replace(raw, []byte(localPackTier), []byte("OWNER_KEYCHAIN_ISOLATED_MACOS"), 1),
	} {
		packWrite(t, r.Anchor, changed)
		checkPackVerify(t, r, 1, "REJECT")
		bad.AnchorSHA256 = digestHex(changed)
		checkPackVerify(t, bad, 1, "REJECT")
	}
}

func TestPackRejectsRehashedManifestWithoutAuthenticSignature(t *testing.T) {
	r := packFixture(t)
	path := filepath.Join(r.Dir, "manifest.json")
	var m evidence.EvidenceManifestV2
	if err := json.Unmarshal(packRead(t, path), &m); err != nil {
		t.Fatal(err)
	}
	for _, sig := range []string{"", strings.Repeat("0", 128)} {
		m.Signature = sig
		m.ManifestContentSHA256 = ""
		canonical, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		m.ManifestContentSHA256 = digestHex(append(canonical, '\n'))
		changed, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		packWrite(t, path, append(changed, '\n'))
		checkPackVerify(t, r, 1, "REJECT")
	}
}

func TestPackPlainOutputAndNoOverwrite(t *testing.T) {
	root := packTestRoot(t)
	source, out := filepath.Join(root, "a.txt"), packTestRoot(t)
	packWrite(t, source, []byte("sample\n"))
	args := []string{"pack", "--artifact", source, "--out", out}
	code, stdout, diag := captureRun(t, args...)
	anchor := filepath.Join(out, "trust-anchor.json")
	pin := digestHex(packRead(t, anchor))
	dir := filepath.Join(out, "evidence", "local-pack")
	want := "tongtou verify --dir '" + dir + "' --anchor '" + anchor + "' --anchor-sha256 " + pin
	if code != 0 || !strings.Contains(stdout, localPackTier) || !strings.HasSuffix(stdout, want+"\n") {
		t.Fatalf("plain output: %d %q %q", code, stdout, diag)
	}
	if code, stdout, _ := captureRun(t, "verify", "--dir", dir, "--anchor", anchor, "--anchor-sha256", pin); code != 0 || !strings.HasPrefix(stdout, "LOCAL_PASS:") {
		t.Fatalf("plain verify: %d %q", code, stdout)
	}
	if code, _, _ := captureRun(t, args...); code != 1 || digestHex(packRead(t, anchor)) != pin {
		t.Fatal("overwrote existing pack")
	}
}

func TestPackLegacyIntegrityDoesNotGrantLocalPass(t *testing.T) {
	r := packFixture(t)
	dir, _, err := evidence.BuildPack(evidence.PackInput{
		StateDir: packTestRoot(t), PackID: "release-1", RouteMode: "fast",
		ReviewSourceKind: evidence.SourceNone, ReviewOutcome: evidence.OutcomeSingleSeat,
		Rollback: map[string]string{"action": "none"}, Summary: "objective: local preview\n",
		Attachments: map[string][]byte{"report.txt": []byte("sample\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Dir = dir
	checkPackVerify(t, r, 1, "REJECT")
}

func TestPackHelpAndAbsoluteArtifact(t *testing.T) {
	code, help, _ := captureRun(t, "--help")
	for _, flag := range []string{"pack --artifact", "web --open", "seats [--check-version]", "LOCAL_PASS"} {
		if code != 0 || !strings.Contains(help, flag) {
			t.Fatalf("missing %q in help", flag)
		}
	}
	if code, out, _ := captureRun(t, "pack", "--help"); code != 0 || !strings.Contains(out, localPackTier) {
		t.Fatalf("pack help: %d %q", code, out)
	}
	root := t.TempDir()
	input := filepath.Join(root, "sample.json")
	packWrite(t, input, []byte("{ \"answer\": 42 }\n"))
	code, out, diag := captureRun(t, "pack", "--artifact", input, "--worktree", root, "--out", packTestRoot(t), "--json")
	var r packResult
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil {
		t.Fatalf("pack with absolute path: %d %q %q", code, out, diag)
	}
	checkPackVerify(t, r, 0, "LOCAL_PASS")
}

func TestPackRejectsUnsafeInputs(t *testing.T) {
	root := packTestRoot(t)
	file, out := filepath.Join(root, "a.txt"), filepath.Join(root, "out")
	link, repo := filepath.Join(root, "link"), filepath.Join(root, "repo")
	packWrite(t, file, []byte("sample"))
	if err := os.Symlink(file, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable without Developer Mode: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(repo, out); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "data.bin")
	packWrite(t, secret, []byte("password=secret-test-value"))
	badJSON := filepath.Join(root, "bad.json")
	packWrite(t, badJSON, []byte("{"))
	target := filepath.Join(root, "unused")
	for _, args := range [][]string{
		{}, {"--out", target}, {"--artifact", file},
		{"--artifact", file, "--out", target, "--task", "../escape"},
		{"--artifact", file, "--out", target, "--worktree", repo},
		{"--artifact", file, "--out", target, "extra"},
		{"--artifact", root, "--out", target},
		{"--artifact", link, "--out", target},
		{"--artifact", file, "--out", out},
		{"--artifact", file, "--out", filepath.Join(repo, "out")},
		{"--artifact", file, "--out", file},
		{"--artifact", secret, "--out", target},
		{"--artifact", badJSON, "--out", target},
	} {
		code, stdout, diag := captureRun(t, append([]string{"pack"}, args...)...)
		if code != 1 || stdout != "" || strings.Contains(diag, "secret-test-value") {
			t.Fatalf("pack %q: %d %q %q", args, code, stdout, diag)
		}
	}
	for _, path := range []string{target, filepath.Join(repo, "out"), filepath.Join(repo, "trust-anchor.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected output %s", path)
		}
	}
}

package evidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func packFixture(t *testing.T, root, id string, attachments map[string][]byte) string {
	t.Helper()
	path, _, err := BuildPack(PackInput{StateDir: root, PackID: id, RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat,
		Rollback: map[string]string{"action": "none"}, Summary: "objective: local preview\n", Attachments: attachments})
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func trustedTempDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestV0111_EvidencePackBuildAndOfflineVerifyPass(t *testing.T) {
	root := trustedTempDir(t)
	path := packFixture(t, root, "pass-1", map[string][]byte{
		"note.txt":   []byte("objective: token: " + "sampleSecretValue\n"),
		"audit.log":  []byte("objective: token: " + "sampleSecretValue\n"),
		"data.json":  []byte("{\"token\":\"" + "sampleSecretValue\"}\n"),
		"opaque.bin": {1, 2, 3},
	})
	result, err := VerifyPack(path)
	if err != nil || !result.IntegrityOK || result.ReviewSatisfied || result.DrillOK || ExitCode(result, err, false) != 4 {
		t.Fatalf("verify result=%+v err=%v", result, err)
	}
	if result.Manifest.ProofBoundary != CanonicalProofBoundaryV1 || result.Manifest.AuditChainStatusSource != AuditChainStatusSource {
		t.Fatal("proof boundary or audit source drift")
	}
	for _, name := range []string{"note.txt", "audit.log", "data.json"} {
		got, err := os.ReadFile(filepath.Join(path, name))
		if err != nil || strings.Contains(string(got), "sampleSecretValue") {
			t.Fatalf("raw secret survived in %s: %v", name, err)
		}
	}
	statuses := map[string]string{}
	for _, artifact := range result.Manifest.Artifacts {
		statuses[artifact.Name] = artifact.ContentScanStatus
	}
	if statuses["note.txt"] != ScannedClean || statuses["audit.log"] != ScannedClean ||
		statuses["data.json"] != ScannedClean || statuses["opaque.bin"] != HashOnlyNotScanned {
		t.Fatalf("scan status mismatch: %+v", statuses)
	}
}

func TestV0111_FastAndDrillNeverExitZero(t *testing.T) {
	root := trustedTempDir(t)
	fast := packFixture(t, root, "fast-never-zero", nil)
	v, err := VerifyPack(fast)
	if err != nil || v.ReviewSatisfied || ExitCode(v, err, true) != 4 {
		t.Fatalf("fast exit: %+v %v", v, err)
	}
	drill, _, err := BuildPack(PackInput{StateDir: root, PackID: "drill-never-zero", RouteMode: "review", ReviewSourceKind: SourceBaselineDrill, ReviewOutcome: OutcomeBaselineDrillPass, Rollback: map[string]any{"entries": []any{}}, Summary: "objective: drill\n"})
	if err != nil {
		t.Fatal(err)
	}
	v, err = VerifyPack(drill)
	if err != nil || v.ReviewSatisfied || !v.DrillOK || ExitCode(v, err, true) != 4 {
		t.Fatalf("drill exit: %+v %v", v, err)
	}
}

func TestW1R01_LegacyV1CannotClaimIndependentPass(t *testing.T) {
	root := trustedTempDir(t)
	author := provenance.Record{ArtifactID: "artifact", OriginSeat: "agy", AuthorProviders: []string{"google"},
		AuthorAccounts: []string{"author-account"}, NestedStatus: provenance.NestedNone,
		ProviderTrust: provenance.ProviderTrustOfficial, RemoteAccountOwnership: "verified_owner"}
	reviewer := provenance.Reviewer{Seat: "grok", Provider: "xai", Account: "review-account", ProviderTrust: provenance.ProviderTrustOfficial}
	path, _, err := BuildPack(PackInput{StateDir: root, PackID: "forged-v1", RouteMode: "review",
		ReviewSourceKind: SourceInjectedReviewer, ReviewOutcome: OutcomeIndependentPass,
		Author: author, Reviewer: reviewer, Rollback: map[string]any{"entries": []any{}}, Summary: "objective: review\n"})
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pinTestOfficialKey(t, root, pub)
	v, err := VerifyPack(path)
	if err != nil || !v.IntegrityOK || v.ReviewSatisfied || v.OfficialPass || ExitCode(v, err, false) != 4 {
		t.Fatalf("legacy v1 promoted to official: %+v %v", v, err)
	}
}

func TestV0111_EvidenceVerifyRejectsTamperSymlinkAndSecret(t *testing.T) {
	root := trustedTempDir(t)
	path := packFixture(t, root, "tamper-1", nil)
	summary := filepath.Join(path, "summary.md")
	if err := os.WriteFile(summary, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(path); err == nil {
		t.Fatal("tamper accepted")
	}
	path2 := packFixture(t, root, "extra-1", nil)
	if err := os.WriteFile(filepath.Join(path2, "extra.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(path2); err == nil {
		t.Fatal("unlisted file accepted")
	}
	path3 := packFixture(t, root, "link-1", nil)
	if err := os.Symlink(summary, filepath.Join(path3, "escape.txt")); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
	} else if _, err := VerifyPack(path3); err == nil {
		t.Fatal("symlink accepted")
	}
	path4 := packFixture(t, root, "hardlink-1", nil)
	outside := filepath.Join(root, "outside-link")
	if err := os.Link(filepath.Join(path4, "summary.md"), outside); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(path4); err == nil {
		t.Fatal("hardlink accepted")
	}
	gitRoot := filepath.Join(root, "git-state")
	if err := os.Mkdir(gitRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(gitRoot, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := BuildPack(PackInput{StateDir: gitRoot, PackID: "forbidden", RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]string{}, Summary: "objective: safe"}); !errors.Is(err, ErrGitWorktreeForbidden) {
		t.Fatalf("Git worktree accepted: %v", err)
	}
	for _, id := range []string{".", "..", "a..b", "../escape", "a/b"} {
		if ValidPackID(id) == nil {
			t.Fatalf("traversal accepted: %q", id)
		}
	}
	for _, name := range []string{"../x", "manifest.json", "summary.md", "/outside"} {
		if ValidArtifactFilename(name) == nil {
			t.Fatalf("artifact accepted: %q", name)
		}
	}
	if _, _, err := BuildPack(PackInput{StateDir: root, PackID: "tamper-1", RouteMode: "fast", ReviewSourceKind: SourceNone,
		ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]string{}, Summary: "objective: no overwrite"}); !errors.Is(err, ErrPackExists) {
		t.Fatalf("overwrite not denied: %v", err)
	}
	_, _, err := BuildPack(PackInput{StateDir: root, PackID: "p3-1", RouteMode: "fast", ReviewSourceKind: SourceNone,
		ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]string{}, Summary: "objective: safe",
		Attachments: map[string][]byte{"bad.txt": []byte("P3 private payload")}})
	if err == nil {
		t.Fatal("P3 accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "evidence", "p3-1")); !os.IsNotExist(err) {
		t.Fatal("partial P3 directory")
	}
	secretPack := packFixture(t, root, "secret-after-hash", nil)
	secretBytes := []byte("{\"action\":\"none\",\"note\":\"sk-" + "test0123456789abcdef012345\"}\n")
	if err := os.WriteFile(filepath.Join(secretPack, "rollback.json"), secretBytes, 0600); err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, secretPack, func(m *EvidenceManifest) { m.RollbackSHA256 = hashBytes(secretBytes) })
	if _, err := VerifyPack(secretPack); err == nil {
		t.Fatal("rehashed secret accepted")
	}
	boundaryPack := packFixture(t, root, "boundary-tamper", nil)
	rewriteManifest(t, boundaryPack, func(m *EvidenceManifest) { m.ProofBoundary = "weaker" })
	if _, err := VerifyPack(boundaryPack); err == nil {
		t.Fatal("rehashed weaker proof boundary accepted")
	}
}

func rewriteManifest(t *testing.T, dir string, mutate func(*EvidenceManifest)) {
	t.Helper()
	path := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m EvidenceManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	mutate(&m)
	m.ManifestContentSHA256 = ""
	base, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	m.ManifestContentSHA256 = hashBytes(append(base, '\n'))
	final, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(final, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestV0111_EvidenceVerifyRejectsSelfReviewAndUnresolvedDissent(t *testing.T) {
	root := trustedTempDir(t)
	path, _, err := BuildPack(PackInput{StateDir: root, PackID: "drill-1", RouteMode: "review",
		ReviewSourceKind: SourceBaselineDrill, ReviewOutcome: OutcomeBaselineDrillPass,
		Rollback: map[string]string{"action": "none"}, Summary: "objective: baseline drill"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := VerifyPack(path)
	if err != nil || !result.IntegrityOK || result.ReviewSatisfied || !result.DrillOK {
		t.Fatalf("drill axes %+v %v", result, err)
	}
	if ExitCode(result, nil, false) != 4 || ExitCode(result, nil, true) != 4 {
		t.Fatal("drill exit code mismatch")
	}
	m := result.Manifest
	m.ReviewOutcome = OutcomeIndependentPass
	if !errors.Is(ValidateManifestSemantics(m), ErrBaselineDrillCannotClaimIndependent) {
		t.Fatal("baseline independence spoof accepted")
	}
	m = result.Manifest
	m.ReviewOutcome = OutcomeBlock
	if ValidateManifestSemantics(m) == nil {
		t.Fatal("empty blocker accepted")
	}
	m = result.Manifest
	m.RouteMode = "fast"
	m.ReviewSourceKind = SourceNone
	m.ReviewOutcome = OutcomeSingleSeat
	m.DissentRecords = []DissentRecord{{Reason: "unresolved"}}
	if ValidateManifestSemantics(m) == nil {
		t.Fatal("fast dissent accepted")
	}
	if ExitCode(VerifyResult{}, ErrInvalidManifest, false) != 3 {
		t.Fatal("invalid manifest exit mismatch")
	}
}

func TestV0111_EvidenceRejectsReviewFraudAndPreservesDissentExit(t *testing.T) {
	root := trustedTempDir(t)
	makeReview := func(id string) string {
		t.Helper()
		path, _, err := BuildPack(PackInput{StateDir: root, PackID: id, RouteMode: "review",
			ReviewSourceKind: SourceBaselineDrill, ReviewOutcome: OutcomeBaselineDrillPass,
			Rollback: map[string]string{"action": "none"}, Summary: "objective: review"})
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	author := provenance.Record{ArtifactID: "a1", OriginSeat: "agy", AuthorProviders: []string{"google"},
		AuthorAccounts: []string{"acct-agy"}, NestedStatus: provenance.NestedNone}
	for _, tc := range []struct {
		id       string
		reviewer provenance.Reviewer
		dissent  bool
	}{
		{"same-seat", provenance.Reviewer{Seat: "agy", Provider: "xai", Account: "acct-grok"}, false},
		{"same-provider", provenance.Reviewer{Seat: "grok", Provider: "google", Account: "acct-grok"}, false},
		{"open-dissent", provenance.Reviewer{Seat: "grok", Provider: "xai", Account: "acct-grok"}, true},
	} {
		path := makeReview(tc.id)
		rewriteManifest(t, path, func(m *EvidenceManifest) {
			m.ReviewSourceKind, m.ReviewOutcome = SourceInjectedReviewer, OutcomeIndependentPass
			m.Author, m.Reviewer = author, tc.reviewer
			if tc.dissent {
				m.DissentRecords = []DissentRecord{{Reason: "unresolved"}}
			}
		})
		result, err := VerifyPack(path)
		if !errors.Is(err, ErrInvalidManifest) || ExitCode(result, err, false) != 3 {
			t.Fatalf("%s accepted: result=%+v err=%v", tc.id, result, err)
		}
	}
	dissent := makeReview("valid-dissent")
	rewriteManifest(t, dissent, func(m *EvidenceManifest) {
		m.ReviewSourceKind, m.ReviewOutcome = SourceInjectedReviewer, OutcomeDissentUnresolved
		m.Author, m.Reviewer = author, provenance.Reviewer{Seat: "grok", Provider: "xai", Account: "acct-grok"}
		m.DissentRecords = []DissentRecord{{Reason: "needs revision"}}
	})
	result, err := VerifyPack(dissent)
	if err != nil || !result.IntegrityOK || result.ReviewSatisfied || ExitCode(result, err, false) != 4 {
		t.Fatalf("valid dissent classification: result=%+v err=%v", result, err)
	}
}

func TestV0111_EvidenceRejectsMalformedManifestAndInjectedSeal(t *testing.T) {
	root := trustedTempDir(t)
	for _, tc := range []struct {
		id     string
		mutate func([]byte) []byte
	}{
		{"duplicate-key", func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("\"schema_ver\":\"v1\","), []byte("\"schema_ver\":\"v1\",\"schema_ver\":\"v1\","), 1)
		}},
		{"unknown-field", func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("\"schema_ver\":\"v1\","), []byte("\"unknown_r2\":true,\"schema_ver\":\"v1\","), 1)
		}},
		{"self-hash", func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("\"manifest_content_sha256\":\""), []byte("\"manifest_content_sha256\":\"0000"), 1)
		}},
	} {
		path := packFixture(t, root, tc.id, nil)
		manifest := filepath.Join(path, "manifest.json")
		raw, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		changed := tc.mutate(raw)
		if bytes.Equal(changed, raw) {
			t.Fatalf("%s fixture unchanged", tc.id)
		}
		if err := os.WriteFile(manifest, changed, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyPack(path); !errors.Is(err, ErrInvalidManifest) && tc.id != "unknown-field" {
			t.Fatalf("%s accepted: %v", tc.id, err)
		} else if tc.id == "unknown-field" && err == nil {
			t.Fatal("unknown field accepted")
		}
	}
	duplicate := packFixture(t, root, "duplicate-artifact", map[string][]byte{"note.txt": []byte("safe")})
	rewriteManifest(t, duplicate, func(m *EvidenceManifest) { m.Artifacts = append(m.Artifacts, m.Artifacts[0]) })
	if _, err := VerifyPack(duplicate); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("duplicate artifact accepted: %v", err)
	}
	injected := packFixture(t, root, "injected-footer", nil)
	summary := []byte("objective: safe\npath: forged\nsha256_16: forged\n\npath: summary.md\n\nsha256_16: 0000000000000000\n")
	if err := os.WriteFile(filepath.Join(injected, "summary.md"), summary, 0600); err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, injected, func(m *EvidenceManifest) { m.SummarySHA256 = hashBytes(summary) })
	if _, err := VerifyPack(injected); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("injected seal accepted: %v", err)
	}
	_, _, err := BuildPack(PackInput{StateDir: root, PackID: "invalid-json-attachment", RouteMode: "fast",
		ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]string{},
		Summary: "objective: safe", Attachments: map[string][]byte{"broken.json": []byte("{invalid")}})
	if !errors.Is(err, redact.ErrRedactionFailed) {
		t.Fatalf("invalid JSON accepted: %v", err)
	}
}

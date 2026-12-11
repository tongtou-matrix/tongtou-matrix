package evidence

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestEvidence_CaseInsensitiveJSONAndCoreP3Check(t *testing.T) {
	for _, raw := range []string{`{"entries":[],"Entries":[]}`, `{"outer":{"a":1,"A":2}}`, `{"e\u006etries":[],"entries":[]}`} {
		if err := rejectDuplicateKeys([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
			t.Errorf("folded duplicate accepted: %s: %v", raw, err)
		}
	}
	root := trustedTempDir(t)
	pack := packFixture(t, root, "sensitive-verify", nil)
	rollback := []byte(`{"entries":[],"marker":"core_p3"}` + "\n")
	if err := os.WriteFile(filepath.Join(pack, "rollback.json"), rollback, 0600); err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, pack, func(m *EvidenceManifest) { m.RollbackSHA256 = hashBytes(rollback) })
	if _, err := VerifyPack(pack); err == nil {
		t.Fatal("core_p3 in signed rollback accepted")
	}
	escaped := packFixture(t, root, "escaped-sensitive-verify", nil)
	escapedRollback := []byte(`{"entries":[],"marker":"core_\u00703"}` + "\n")
	if err := os.WriteFile(filepath.Join(escaped, "rollback.json"), escapedRollback, 0600); err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, escaped, func(m *EvidenceManifest) { m.RollbackSHA256 = hashBytes(escapedRollback) })
	if _, err := VerifyPack(escaped); err == nil {
		t.Fatal("escaped core_p3 in signed rollback accepted")
	}
	if _, _, err := BuildPack(PackInput{StateDir: root, PackID: "markdown-brackets", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []any{}}, Summary: "[SEC-01] safe evidence\n"}); err != nil {
		t.Fatalf("valid Markdown rejected: %v", err)
	}
	if _, _, err := BuildPack(PackInput{StateDir: root, PackID: "case-dup", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []any{}}, Summary: "safe", Attachments: map[string][]byte{"data.JSON": []byte(`{"a":1,"A":2}`)}}); !errors.Is(err, redact.ErrRedactionFailed) {
		t.Fatalf("case duplicate attachment accepted: %v", err)
	}
	valid := packFixture(t, root, "tampered-upper-json", map[string][]byte{"data.JSON": []byte(`{"a":1}`)})
	changed := []byte(`{"a":1,"A":2}`)
	if err := os.WriteFile(filepath.Join(valid, "data.JSON"), changed, 0600); err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, valid, func(m *EvidenceManifest) {
		m.Artifacts[0].SHA256, m.Artifacts[0].SizeBytes = hashBytes(changed), len(changed)
	})
	if _, err := VerifyPack(valid); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("signed .JSON duplicate accepted: %v", err)
	}
}

func TestW2R2_EscapedP3RejectedBeforeAndAfterSealing(t *testing.T) {
	root := trustedTempDir(t)
	for i, raw := range []string{`{"level":"\u00503"}`, `{"tag":"core_\u00703"}`} {
		_, _, err := BuildPack(PackInput{StateDir: root, PackID: fmt.Sprintf("escaped-build-%d", i), RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []any{}}, Summary: "safe", Attachments: map[string][]byte{"item.json": []byte(raw)}})
		if !errors.Is(err, redact.ErrRedactionFailed) {
			t.Errorf("build accepted escaped P3 %s: %v", raw, err)
		}
		pack := packFixture(t, root, fmt.Sprintf("escaped-verify-%d", i), map[string][]byte{"item.json": []byte(`{"safe":true}`)})
		if err := os.WriteFile(filepath.Join(pack, "item.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		rewriteManifest(t, pack, func(m *EvidenceManifest) {
			m.Artifacts[0].SHA256, m.Artifacts[0].SizeBytes = hashBytes([]byte(raw)), len(raw)
		})
		if _, err := VerifyPack(pack); err == nil {
			t.Errorf("signed escaped P3 accepted: %s", raw)
		}
	}
}

func TestW2R2_SignedRollbackEscapedP3Rejected(t *testing.T) {
	root := trustedTempDir(t)
	pack := packFixture(t, root, "escaped-level-rollback", nil)
	raw := []byte(`{"entries":[],"level":"\u00503"}` + "\n")
	if err := os.WriteFile(filepath.Join(pack, "rollback.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, pack, func(m *EvidenceManifest) { m.RollbackSHA256 = hashBytes(raw) })
	if _, err := VerifyPack(pack); err == nil {
		t.Fatal("signed escaped P3 rollback accepted")
	}
}

func TestW2R2_TopLevelJSONStringAndNDJSONP3Rejected(t *testing.T) {
	root := trustedTempDir(t)
	for i, raw := range []string{`"\u00503"`, "{\"safe\":1}\n\"\\u00503\"\n"} {
		_, _, err := BuildPack(PackInput{StateDir: root, PackID: fmt.Sprintf("top-level-build-%d", i), RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []any{}}, Summary: "safe", Attachments: map[string][]byte{"item.json": []byte(raw)}})
		if !errors.Is(err, redact.ErrRedactionFailed) {
			t.Errorf("build accepted escaped P3 %q: %v", raw, err)
		}
		pack := packFixture(t, root, fmt.Sprintf("top-level-verify-%d", i), map[string][]byte{"item.json": []byte(`"safe"`)})
		if err := os.WriteFile(filepath.Join(pack, "item.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		rewriteManifest(t, pack, func(m *EvidenceManifest) {
			m.Artifacts[0].SHA256, m.Artifacts[0].SizeBytes = hashBytes([]byte(raw)), len(raw)
		})
		if _, err := VerifyPack(pack); err == nil {
			t.Errorf("signed escaped P3 accepted: %q", raw)
		}
	}
}

func TestRV201_V1ManifestEscapedP3SelfHashRejected(t *testing.T) {
	root := trustedTempDir(t)
	if _, _, err := BuildPack(PackInput{StateDir: root, PackID: "manifest-build-sensitive", RouteMode: "fast", ReviewSourceKind: SourceNone, ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"action": "none"}, Summary: "safe", Author: provenance.Record{OriginSeat: "P3"}}); !errors.Is(err, redact.ErrRedactionFailed) {
		t.Fatalf("BuildPack accepted P3 author: %v", err)
	}
	pack := packFixture(t, root, "manifest-verify-sensitive", nil)
	rewriteManifest(t, pack, func(m *EvidenceManifest) { m.Author.OriginSeat = "P3" })
	path := filepath.Join(pack, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	escaped := bytes.Replace(raw, []byte(`"OriginSeat":"P3"`), []byte(`"OriginSeat":"\u00503"`), 1)
	if bytes.Equal(escaped, raw) {
		t.Fatal("manifest fixture did not encode Unicode escape")
	}
	if err := os.WriteFile(path, escaped, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPack(pack); err == nil {
		t.Fatal("self-hashed escaped P3 author accepted")
	}
}

func TestW2V3_MixedP3AndCleanJSONSummaryRoundTrip(t *testing.T) {
	root := trustedTempDir(t)
	input := func(id, summary string) PackInput {
		return PackInput{StateDir: root, PackID: id, RouteMode: "fast", ReviewSourceKind: SourceNone,
			ReviewOutcome: OutcomeSingleSeat, Rollback: map[string]any{"entries": []any{}}, Summary: summary}
	}
	for i, raw := range []string{
		"note:\n{\"level\":\"\\u00503\"}",
		"note:\n{\"tag\":\"core_\\u00703\"}",
		"[SEC-01] ok\n{\"safe\":1,\"Safe\":2}",
		"[SEC-01] ok {\"level\":\"\\u00503\"}",
		"[SEC-01] ok {\"note\":\"\\u0073k-ant-abc123456789\"}",
	} {
		if _, _, err := BuildPack(input(fmt.Sprintf("mixed-build-%d", i), raw)); err == nil {
			t.Errorf("BuildPack accepted mixed sensitive summary: %q", raw)
		}
		pack := packFixture(t, root, fmt.Sprintf("mixed-verify-%d", i), nil)
		sealed, _, err := seal.SealBytes([]byte(raw), "summary.md")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pack, "summary.md"), sealed, 0600); err != nil {
			t.Fatal(err)
		}
		rewriteManifest(t, pack, func(m *EvidenceManifest) { m.SummarySHA256 = hashBytes(sealed) })
		if _, err := VerifyPack(pack); err == nil {
			t.Errorf("VerifyPack accepted mixed sensitive summary: %q", raw)
		}
	}
	pack, _, err := BuildPack(input("clean-json-summary", `{"ok":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if result, err := VerifyPack(pack); err != nil || !result.IntegrityOK {
		t.Fatalf("clean JSON summary round trip failed: result=%+v err=%v", result, err)
	}
}

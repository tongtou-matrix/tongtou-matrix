package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestHashDomainsRejectCrossUseAndWriterSelfVote(t *testing.T) {
	sealed, res, err := SealBytes([]byte("body\n"), "/tmp/seal.md")
	if err != nil {
		t.Fatal(err)
	}
	footer := "\nsha256_16: " + res.SHA256_16 + "\n"
	if !strings.HasSuffix(string(sealed), footer) {
		t.Fatalf("footer shape %q", sealed[len(sealed)-40:])
	}
	prefix := sealed[:len(sealed)-len(footer)]
	wholeHex := hex.EncodeToString(func() []byte { sum := sha256.Sum256(sealed); return sum[:] }())
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainWholeFileVote, res.SHA256_16, prefix, sealed, wholeHex); err == nil {
		t.Fatal("cross-domain digest was accepted")
	}
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainCaliberAPrefix, wholeHex[:16], prefix, sealed, wholeHex); err == nil {
		t.Fatal("whole-file prefix was accepted as caliber A")
	}
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, prefix, sealed, wholeHex); err == nil {
		t.Fatal("empty expected path was accepted")
	}
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, sealed, sealed, wholeHex); err == nil {
		t.Fatal("prefix equal to whole was accepted")
	}
	if err := VerifyDomainDigest(DomainWholeFileVote, DomainWholeFileVote, res.SHA256_16, prefix, sealed, wholeHex); err == nil {
		t.Fatal("short prefix was accepted as a vote digest")
	}
	if err := VerifyDomainDigest(DomainWholeFileVote, DomainWholeFileVote, wholeHex, nil, sealed, ""); err != nil {
		t.Fatal(err)
	}
	if err := RejectWriterVote("Grok", "grok"); err == nil || !strings.Contains(err.Error(), "writer") {
		t.Fatalf("writer vote: %v", err)
	}
	if err := RejectWriterVote("grok", "codex"); err != nil {
		t.Fatal(err)
	}
	if err := RejectWriterVote("stranger", "codex"); err == nil {
		t.Fatal("unknown identity accepted")
	}
	if err := VerifyDomainDigestWithPath(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, prefix, sealed, wholeHex, "/tmp/seal.md"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDomainDigestWithPath(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, prefix, sealed, wholeHex, "/tmp/other.md"); err == nil {
		t.Fatal("unexpected path was accepted")
	}
	if err := VerifyDomainDigestWithPath(DomainCaliberAPrefix, DomainCaliberAPrefix, wholeHex[:16], prefix, sealed, wholeHex, "/tmp/seal.md"); err == nil {
		t.Fatal("whole-file prefix was accepted through the path entry")
	}
	loose := []byte("body\npath: /tmp/seal.md\n\nsha256_16: " + res.SHA256_16 + "\n")
	if _, _, err := ParseCaliberArtifact(loose); err != nil {
		t.Fatal(err)
	}
	looseHex := hex.EncodeToString(func() []byte { sum := sha256.Sum256(loose); return sum[:] }())
	if err := VerifyDomainDigestWithPath(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, nil, loose, looseHex, "/tmp/seal.md"); err == nil {
		t.Fatal("missing canonical blank line was accepted")
	}
}

func TestCaliberRejectsDuplicateAnchorsAndOversize(t *testing.T) {
	sealed, res, err := SealBytes([]byte("body\n"), "/tmp/seal.md")
	if err != nil {
		t.Fatal(err)
	}
	wholeHex := hex.EncodeToString(func() []byte { sum := sha256.Sum256(sealed); return sum[:] }())
	dup := append([]byte("sha256_16: 0123456789abcdef\n"), sealed...)
	dupHex := hex.EncodeToString(func() []byte { sum := sha256.Sum256(dup); return sum[:] }())
	if err := VerifyDomainDigestWithPath(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, nil, dup, dupHex, "/tmp/seal.md"); err == nil {
		t.Fatal("duplicate anchor accepted")
	}
	big := bytes.Repeat([]byte("A"), MaxArtifactBytes+1)
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainCaliberAPrefix, res.SHA256_16, nil, big, wholeHex); err == nil {
		t.Fatal("oversize artifact accepted")
	}
	for _, raw := range []string{"openai", "cli:openai", "xai", "sub:xai", "google", "antigravity", "api:anthropic", "local:deepseek-reasoner", "blade"} {
		if _, err := CanonicalIdentity(raw); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if got, err := CanonicalIdentity("cli:openai"); err != nil || got != "codex" {
		t.Fatalf("openai alias: %q %v", got, err)
	}
	if got, err := CanonicalIdentity("api:gemini"); err != nil || got != "agy" {
		t.Fatalf("gemini fold: %q %v", got, err)
	}
	if err := RejectWriterVote("google", "api:gemini"); err == nil {
		t.Fatal("same-vendor gemini accepted")
	}
	if _, _, err := ParseCaliberArtifact(nil); err == nil {
		t.Fatal("empty caliber artifact")
	}
}

func TestD09SealRejectsStaleBinding(t *testing.T) {
	head := strings.Repeat("a", 40)
	diff := strings.Repeat("b", 64)
	receipt := strings.Repeat("c", 64)
	ok := D09Seal{Head: head, DiffSHA256: diff, ReceiptSHA256: receipt, ObservedHead: head, ObservedDiff: diff, ObservedReceipt: receipt}
	if err := VerifyD09Seal(ok); err != nil {
		t.Fatal(err)
	}
	stale := ok
	stale.ObservedHead = strings.Repeat("d", 40)
	if err := VerifyD09Seal(stale); err == nil || !strings.Contains(err.Error(), "STALE") {
		t.Fatalf("stale: %v", err)
	}
	missing := ok
	missing.ObservedHead, missing.ObservedDiff, missing.ObservedReceipt = "", "", ""
	if err := VerifyD09Seal(missing); err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") {
		t.Fatalf("missing observation: %v", err)
	}
	if err := VerifyD09Seal(D09Seal{Head: "abc", DiffSHA256: diff, ReceiptSHA256: receipt}); err == nil {
		t.Fatal("short head accepted")
	}
}

func TestApprovedRouteFamiliesRejectWriterAliases(t *testing.T) {
	for _, pair := range [][2]string{
		{"cli:agy-claude", "anthropic"}, {"cli:claude", "cli:agy-claude"},
		{"sonnet", "opus"}, {"gpt", "api:openai"}, {"sub:glm-coding", "glm"},
	} {
		got, err := CanonicalIdentity(pair[0])
		want, otherErr := CanonicalIdentity(pair[1])
		if err != nil || otherErr != nil || got != want || RejectWriterVote(pair[0], pair[1]) == nil {
			t.Fatalf("same vendor %q / %q resolved as %q / %q: %v %v", pair[0], pair[1], got, want, err, otherErr)
		}
	}
}

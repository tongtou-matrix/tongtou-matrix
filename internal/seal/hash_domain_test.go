package seal

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestHashDomainsRejectCrossUseAndWriterSelfVote(t *testing.T) {
	prefix := []byte("body\n\npath: /tmp/seal.md\n")
	whole := append(append([]byte(nil), prefix...), []byte("sha256_16: deadbeefdeadbeef\n")...)
	sumP := sha256.Sum256(prefix)
	sumW := sha256.Sum256(whole)
	prefix16 := hex.EncodeToString(sumP[:])[:16]
	wholeHex := hex.EncodeToString(sumW[:])
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainWholeFileVote, prefix16, prefix, whole, wholeHex); err == nil {
		t.Fatal("cross-domain digest was accepted")
	}
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainCaliberAPrefix, wholeHex[:16], prefix, whole, wholeHex); err == nil {
		t.Fatal("whole-file prefix was accepted as caliber A")
	}
	if err := VerifyDomainDigest(DomainCaliberAPrefix, DomainCaliberAPrefix, prefix16, prefix, whole, wholeHex); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDomainDigest(DomainWholeFileVote, DomainWholeFileVote, prefix16, prefix, whole, wholeHex); err == nil {
		t.Fatal("short prefix was accepted as a vote digest")
	}
	if err := VerifyDomainDigest(DomainWholeFileVote, DomainWholeFileVote, wholeHex, prefix, whole, ""); err != nil {
		t.Fatal(err)
	}
	if err := RejectWriterVote("grok", "grok"); err == nil || !strings.Contains(err.Error(), "writer") {
		t.Fatalf("writer vote: %v", err)
	}
	if err := RejectWriterVote("grok", "codex"); err != nil {
		t.Fatal(err)
	}
}

func TestD09SealRejectsStaleBinding(t *testing.T) {
	ok := D09Seal{Head: "abc", DiffSHA256: strings.Repeat("a", 64), ReceiptSHA256: strings.Repeat("b", 64), ObservedHead: "abc", ObservedDiff: strings.Repeat("a", 64), ObservedReceipt: strings.Repeat("b", 64)}
	if err := VerifyD09Seal(ok); err != nil {
		t.Fatal(err)
	}
	stale := ok
	stale.ObservedHead = "def"
	if err := VerifyD09Seal(stale); err == nil || !strings.Contains(err.Error(), "STALE") {
		t.Fatalf("stale: %v", err)
	}
	if err := VerifyD09Seal(D09Seal{}); err == nil {
		t.Fatal("empty d09 accepted")
	}
}

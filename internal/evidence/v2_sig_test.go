package evidence

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

func pinTestOfficialKey(t *testing.T, root string, pub ed25519.PublicKey) {
	t.Helper()
	keySum := sha256.Sum256(pub)
	a := TrustAnchor{SchemaVer: "v1", TaskID: "test-v2", OwnerPubKeyHex: hex.EncodeToString(pub), OwnerPubKeySHA256: hex.EncodeToString(keySum[:]), CapabilityPubKeyHex: hex.EncodeToString(pub), CapabilityPubKeySHA256: hex.EncodeToString(keySum[:]), KeyTier: "DEV_TEST_ONLY_NON_PRODUCTION"}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test-anchor.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	oldPath, oldSHA := PinnedTrustAnchorPath, PinnedTrustAnchorSHA256
	PinnedTrustAnchorPath, PinnedTrustAnchorSHA256 = path, hex.EncodeToString(sum[:])
	t.Cleanup(func() { PinnedTrustAnchorPath, PinnedTrustAnchorSHA256 = oldPath, oldSHA })
}

func signFixtureInput(t *testing.T, root string, in *PackInputV2) ed25519.PrivateKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pinTestOfficialKey(t, root, pub)
	for i := range in.ReviewTickets {
		in.ReviewTickets[i].VotePayloadSHA256 = provenance.ComputeVotePayloadSHA256(in.ReviewTickets[i])
		if err := SignVoteV2(&in.ReviewTickets[i], priv); err != nil {
			t.Fatal(err)
		}
	}
	if err := SignPolicyV2(&in.PolicySnapshot, priv); err != nil {
		t.Fatal(err)
	}
	in.PinnedOfficialPubKey, in.ManifestSigningKey = pub, priv
	return priv
}

func TestV2_ForgedHashWithoutEd25519SigRejected(t *testing.T) {
	root := trustedTempDir(t)
	unsigned, _ := v2PackFixtureInput(root, "unsigned-v2")
	path, built, err := BuildPackV2(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	if built.OfficialPass {
		t.Fatal("unsigned pack claimed official pass")
	}
	v, err := VerifyPack(path)
	if err != nil || v.OfficialPass || ExitCode(v, err, false) != 4 {
		t.Fatalf("unsigned pack: %+v %v", v, err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pinTestOfficialKey(t, root, pub)
	signed, _ := v2PackFixtureInput(root, "signed-v2")
	for i := range signed.ReviewTickets {
		signed.ReviewTickets[i].VotePayloadSHA256 = provenance.ComputeVotePayloadSHA256(signed.ReviewTickets[i])
		if err := SignVoteV2(&signed.ReviewTickets[i], priv); err != nil {
			t.Fatal(err)
		}
	}
	if err := SignPolicyV2(&signed.PolicySnapshot, priv); err != nil {
		t.Fatal(err)
	}
	signed.PinnedOfficialPubKey, signed.ManifestSigningKey = pub, priv
	path, built, err = BuildPackV2(signed)
	if err != nil {
		t.Fatal(err)
	}
	if !built.OfficialPass || !built.CanStampIndependent {
		t.Fatalf("signed pack did not pass: %+v", built)
	}
	defaultVerified, err := VerifyPack(path)
	if err != nil || !defaultVerified.OfficialPass {
		t.Fatalf("configured fixed anchor failed: %+v %v", defaultVerified, err)
	}
	PinnedTrustAnchorPath = ""
	if _, err := VerifyPack(path); !errors.Is(err, ErrUntrustedV2Signature) {
		t.Fatalf("missing external pin accepted: %v", err)
	}
	PinnedTrustAnchorPath = filepath.Join(root, "test-anchor.json")
	v, err = VerifyPackWithTrustAnchor(path, pub)
	if err != nil || !v.OfficialPass || ExitCode(v, err, false) != 0 {
		t.Fatalf("pinned pack: %+v %v", v, err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPackWithTrustAnchor(path, otherPub); !errors.Is(err, ErrUntrustedV2Signature) {
		t.Fatalf("untrusted signer accepted: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(path, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw[10] ^= 1
	if err := os.WriteFile(filepath.Join(path, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPackWithTrustAnchor(path, pub); err == nil {
		t.Fatal("single byte tamper accepted")
	}
}

func TestV2_SelfSuppliedKeyCannotClaimOfficialPass(t *testing.T) {
	root := trustedTempDir(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	in, _ := v2PackFixtureInput(root, "self-signed")
	for i := range in.ReviewTickets {
		in.ReviewTickets[i].VotePayloadSHA256 = provenance.ComputeVotePayloadSHA256(in.ReviewTickets[i])
		if err := SignVoteV2(&in.ReviewTickets[i], priv); err != nil {
			t.Fatal(err)
		}
	}
	if err := SignPolicyV2(&in.PolicySnapshot, priv); err != nil {
		t.Fatal(err)
	}
	in.PinnedOfficialPubKey, in.ManifestSigningKey = pub, priv
	path, m, err := BuildPackV2(in)
	if err != nil {
		t.Fatal(err)
	}
	if m.OfficialPass || m.CanStampIndependent {
		t.Fatal("self-supplied pin promoted official verdict")
	}
	v, err := VerifyPack(path)
	if err != nil || v.OfficialPass || ExitCode(v, err, false) != 4 {
		t.Fatalf("self-signed pack: %+v %v", v, err)
	}
}

func TestV2_ManifestDigestBindsSignatureAndRejectsUntrustedNonOfficialSignature(t *testing.T) {
	root := trustedTempDir(t)
	in, _ := v2PackFixtureInput(root, "signed-digest")
	signFixtureInput(t, root, &in)
	path, m, err := BuildPackV2(in)
	if err != nil {
		t.Fatal(err)
	}
	copy := m
	copy.ManifestContentSHA256 = ""
	raw, err := json.Marshal(copy)
	if err != nil {
		t.Fatal(err)
	}
	if m.Signature == "" || hashBytes(append(raw, '\n')) != m.ManifestContentSHA256 {
		t.Fatal("manifest digest did not cover signature")
	}
	rewriteManifestV2(t, path, func(m *EvidenceManifestV2) { m.Signature = strings.ToUpper(m.Signature) })
	if _, err := VerifyPack(path); !errors.Is(err, ErrUntrustedV2Signature) {
		t.Fatalf("uppercase signature accepted: %v", err)
	}
	unsigned, _ := v2PackFixtureInput(root, "nonofficial-sig")
	unsignedPath, _, err := BuildPackV2(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	rewriteManifestV2(t, unsignedPath, func(m *EvidenceManifestV2) { m.Signature = strings.Repeat("a", ed25519.SignatureSize*2) })
	if _, err := VerifyPack(unsignedPath); !errors.Is(err, ErrUntrustedV2Signature) {
		t.Fatalf("nonofficial forged signature accepted: %v", err)
	}
}

func TestV2_WhitespaceAuthorBindingRejected(t *testing.T) {
	root := trustedTempDir(t)
	in, _ := v2PackFixtureInput(root, "white-author")
	b := in.PolicySnapshot.FrozenSeatBindings["agy"]
	b.ProviderID = "   "
	in.PolicySnapshot.FrozenSeatBindings["agy"] = b
	in.Author.AuthorProviders = []string{"   "}
	in.Fingerprint.EffectiveConfigDigest = ComputeEffectiveConfigDigest(*in.ConfigProjection)
	if _, _, err := BuildPackV2(in); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("whitespace provider accepted: %v", err)
	}
}

package evidence

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

var ErrUntrustedV2Signature = errors.New("v2 official verdict requires pinned Ed25519 signatures")

func manifestSigningBytes(m EvidenceManifestV2) ([]byte, error) {
	m.ManifestContentSHA256 = ""
	m.Signature = ""
	return json.Marshal(m)
}

func manifestContentBytes(m EvidenceManifestV2) ([]byte, error) {
	m.ManifestContentSHA256 = ""
	return json.Marshal(m)
}

func canonicalSignatureHex(s string) bool {
	if len(s) != ed25519.SignatureSize*2 {
		return false
	}
	decoded, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(decoded) == s
}

func voteSigningBytes(v provenance.ReviewVoteV2) ([]byte, error) {
	v.Signature = ""
	return json.Marshal(v)
}

func policySigningBytes(p provenance.PolicySnapshotV2) ([]byte, error) {
	p.Signature = ""
	return json.Marshal(p)
}

func SignVoteV2(v *provenance.ReviewVoteV2, key ed25519.PrivateKey) error {
	b, err := voteSigningBytes(*v)
	if err != nil {
		return err
	}
	sig, err := SignDomainPayload(DomainReviewVoteV2, b, key)
	if err == nil {
		v.Signature = hex.EncodeToString(sig)
	}
	return err
}

func SignPolicyV2(p *provenance.PolicySnapshotV2, key ed25519.PrivateKey) error {
	b, err := policySigningBytes(*p)
	if err != nil {
		return err
	}
	sig, err := SignDomainPayload(DomainPolicySnapshotV2, b, key)
	if err == nil {
		p.Signature = hex.EncodeToString(sig)
	}
	return err
}

func SignManifestV2(m *EvidenceManifestV2, key ed25519.PrivateKey) error {
	b, err := manifestSigningBytes(*m)
	if err != nil {
		return err
	}
	sig, err := SignDomainPayload(DomainEvidenceManifestV2, b, key)
	if err == nil {
		m.Signature = hex.EncodeToString(sig)
	}
	return err
}

func verifyV2Signatures(m EvidenceManifestV2, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrUntrustedV2Signature
	}
	checks := []struct {
		domain    string
		payload   []byte
		signature string
	}{}
	mb, err := manifestSigningBytes(m)
	if err != nil {
		return err
	}
	checks = append(checks, struct {
		domain    string
		payload   []byte
		signature string
	}{DomainEvidenceManifestV2, mb, m.Signature})
	pb, err := policySigningBytes(m.PolicySnapshot)
	if err != nil {
		return err
	}
	checks = append(checks, struct {
		domain    string
		payload   []byte
		signature string
	}{DomainPolicySnapshotV2, pb, m.PolicySnapshot.Signature})
	for _, v := range m.ReviewTickets {
		vb, err := voteSigningBytes(v)
		if err != nil {
			return err
		}
		checks = append(checks, struct {
			domain    string
			payload   []byte
			signature string
		}{DomainReviewVoteV2, vb, v.Signature})
	}
	for _, c := range checks {
		if !canonicalSignatureHex(c.signature) {
			return ErrUntrustedV2Signature
		}
		sig, err := hex.DecodeString(c.signature)
		if err != nil || VerifyDomainPayload(c.domain, c.payload, sig, pub) != nil {
			return ErrUntrustedV2Signature
		}
	}
	return nil
}

func verifyPolicyAndVotes(m EvidenceManifestV2, pub ed25519.PublicKey) error {
	m.Signature = ""
	// The manifest is signed only after the verdict has been fixed. Validate the
	// independently issued policy and votes before deciding that verdict.
	pb, err := policySigningBytes(m.PolicySnapshot)
	if err != nil {
		return err
	}
	if !canonicalSignatureHex(m.PolicySnapshot.Signature) {
		return ErrUntrustedV2Signature
	}
	ps, err := hex.DecodeString(m.PolicySnapshot.Signature)
	if err != nil || VerifyDomainPayload(DomainPolicySnapshotV2, pb, ps, pub) != nil {
		return ErrUntrustedV2Signature
	}
	for _, v := range m.ReviewTickets {
		vb, err := voteSigningBytes(v)
		if err != nil {
			return err
		}
		if !canonicalSignatureHex(v.Signature) {
			return ErrUntrustedV2Signature
		}
		vs, err := hex.DecodeString(v.Signature)
		if err != nil || VerifyDomainPayload(DomainReviewVoteV2, vb, vs, pub) != nil {
			return ErrUntrustedV2Signature
		}
	}
	return nil
}

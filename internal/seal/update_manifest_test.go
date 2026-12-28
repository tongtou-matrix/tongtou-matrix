package seal

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func genTestKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func sampleManifestV2(now time.Time, seq uint64, keyID string) UpdateManifestV2 {
	return UpdateManifestV2{
		SchemaVer:    UpdateManifestSchemaV2,
		Version:      "1.1.0",
		MonotonicSeq: seq,
		IssuedAt:     now.Add(-time.Hour).UTC().Format(time.RFC3339),
		ExpiresAt:    now.Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339),
		KeyID:        keyID,
		Artifacts: []UpdateArtifact{
			{
				Platform: "darwin", Arch: "arm64", Filename: "tongtou-darwin-arm64.tar.gz",
				PackageType: "cli", SizeBytes: 1024, URL: "https://example.org/tongtou.tar.gz",
				SHA256: strings.Repeat("a", 64),
			},
		},
	}
}

func TestVerifyUpdateManifestV2TUPD02To05AndEG13a(t *testing.T) {
	now := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
	rootPub, rootPriv := genTestKey(t)
	curPub, curPriv := genTestKey(t)
	nextPub, nextPriv := genTestKey(t)
	oldPub, oldPriv := genTestKey(t)

	// EG-13a: unprovisioned trust key set fails closed with ErrUpdateDisabledEG13a.
	m0 := sampleManifestV2(now, 2, "key-cur")
	if _, err := VerifyUpdateManifestV2(m0, TrustKeySet{}, UpdateHighWaterState{EmbeddedBuildMonotonicSeq: 1}, now); !errors.Is(err, ErrUpdateDisabledEG13a) {
		t.Fatalf("expected ErrUpdateDisabledEG13a when unprovisioned, got %v", err)
	}

	trust := TrustKeySet{
		RootKeyID: "root-1", RootPubKey: rootPub,
		CurrentKeyID: "key-cur", CurrentPubKey: curPub,
		OldKeyID: "key-old", OldPubKey: oldPub,
	}
	hw := UpdateHighWaterState{EmbeddedBuildMonotonicSeq: 5, PersistedMonotonicSeq: 3, MaxRevocationSeq: 2}

	// Valid manifest seq 6 > max(5,3).
	mGood := sampleManifestV2(now, 6, "key-cur")
	if err := SignUpdateManifestV2(&mGood, "key-cur", curPriv); err != nil {
		t.Fatal(err)
	}
	res, err := VerifyUpdateManifestV2(mGood, trust, hw, now)
	if err != nil || len(res.ValidKeyIDs) != 1 || res.ValidKeyIDs[0] != "key-cur" {
		t.Fatalf("valid manifest rejected: %+v err=%v", res, err)
	}

	// T-UPD-02: monotonic_seq <= max(persisted, embedded) rejected even if state file deleted!
	mDown := sampleManifestV2(now, 5, "key-cur")
	_ = SignUpdateManifestV2(&mDown, "key-cur", curPriv)
	if _, err := VerifyUpdateManifestV2(mDown, trust, UpdateHighWaterState{EmbeddedBuildMonotonicSeq: 5}, now); !errors.Is(err, ErrUpdateDowngrade) {
		t.Fatalf("T-UPD-02 failed: expected ErrUpdateDowngrade, got %v", err)
	}

	// T-UPD-03: expired manifest (> 5 min past expires_at) rejected.
	mExp := sampleManifestV2(now, 6, "key-cur")
	mExp.ExpiresAt = now.Add(-10 * time.Minute).UTC().Format(time.RFC3339)
	_ = SignUpdateManifestV2(&mExp, "key-cur", curPriv)
	if _, err := VerifyUpdateManifestV2(mExp, trust, hw, now); !errors.Is(err, ErrUpdateExpired) {
		t.Fatalf("T-UPD-03 failed: expected ErrUpdateExpired, got %v", err)
	}

	// T-UPD-04a & F5-04: revoked key_id rejected AND returns verified revocation state for persistence!
	mRev := sampleManifestV2(now, 6, "key-cur")
	rev := UpdateRevocation{RevokedKeyIDs: []string{"key-cur"}, RevocationSeq: 3}
	_ = SignUpdateRevocation(&rev, rootPriv)
	mRev.Revocation = &rev
	_ = SignUpdateManifestV2(&mRev, "key-cur", curPriv)
	revRes, err := VerifyUpdateManifestV2(mRev, trust, hw, now)
	if !errors.Is(err, ErrUpdateKeyRejected) || revRes.NewMaxRevocationSeq != 3 || len(revRes.MergedRevokedKeyIDs) != 1 || revRes.MergedRevokedKeyIDs[0] != "key-cur" {
		t.Fatalf("T-UPD-04/F5-04 failed: must reject revoked key AND return verified revocation state, got res=%+v err=%v", revRes, err)
	}

	// F5-05: TransitionWindow=true without distinct valid NextKey must fail closed!
	badTrans := trust
	badTrans.TransitionWindow = true
	if _, err := VerifyUpdateManifestV2(mGood, badTrans, hw, now); !errors.Is(err, ErrUpdateKeyRejected) {
		t.Fatalf("F5-05 failed: TransitionWindow without NextKey must fail closed, got %v", err)
	}

	// SemVer 2.0.0 numeric prerelease leading zero must be rejected.
	mBadVer := sampleManifestV2(now, 6, "key-cur")
	mBadVer.Version = "1.1.0-01"
	_ = SignUpdateManifestV2(&mBadVer, "key-cur", curPriv)
	if _, err := VerifyUpdateManifestV2(mBadVer, trust, hw, now); !errors.Is(err, ErrUpdateVersion) {
		t.Fatalf("SemVer numeric prerelease leading zero must be rejected, got %v", err)
	}

	// T-UPD-04b: revocation_seq rollback (< local MaxRevocationSeq=2) rejected.
	mRevBack := sampleManifestV2(now, 6, "key-cur")
	revBack := UpdateRevocation{RevokedKeyIDs: []string{}, RevocationSeq: 1}
	_ = SignUpdateRevocation(&revBack, rootPriv)
	mRevBack.Revocation = &revBack
	_ = SignUpdateManifestV2(&mRevBack, "key-cur", curPriv)
	if _, err := VerifyUpdateManifestV2(mRevBack, trust, hw, now); !errors.Is(err, ErrUpdateRevocation) {
		t.Fatalf("T-UPD-04b failed: revocation rollback must be rejected, got %v", err)
	}

	// T-UPD-05a: outside transition window, old-key-only signature MUST be rejected.
	mOld := sampleManifestV2(now, 6, "key-old")
	_ = SignUpdateManifestV2(&mOld, "key-old", oldPriv)
	if _, err := VerifyUpdateManifestV2(mOld, trust, hw, now); !errors.Is(err, ErrUpdateKeyRejected) {
		t.Fatalf("T-UPD-05a failed: old key outside transition must be rejected, got %v", err)
	}

	// T-UPD-05b: inside transition window, single-key signature rejected; current+next dual-sig accepted.
	transTrust := trust
	transTrust.NextKeyID = "key-next"
	transTrust.NextPubKey = nextPub
	transTrust.TransitionWindow = true

	mSingle := sampleManifestV2(now, 6, "key-cur")
	_ = SignUpdateManifestV2(&mSingle, "key-cur", curPriv)
	if _, err := VerifyUpdateManifestV2(mSingle, transTrust, hw, now); !errors.Is(err, ErrUpdateKeyRejected) {
		t.Fatalf("T-UPD-05b failed: single-sig in transition window must be rejected, got %v", err)
	}
	_ = SignUpdateManifestV2(&mSingle, "key-next", nextPriv)
	resDual, err := VerifyUpdateManifestV2(mSingle, transTrust, hw, now)
	if err != nil || len(resDual.ValidKeyIDs) != 2 {
		t.Fatalf("T-UPD-05b failed: dual-sig in transition window must succeed, got %+v err=%v", resDual, err)
	}

	// High-water persistence round-trip & deletion resilience.
	hwPath := filepath.Join(t.TempDir(), "update-hw.json")
	if err := SaveUpdateHighWater(hwPath, UpdateHighWaterState{PersistedMonotonicSeq: 9, EmbeddedBuildMonotonicSeq: 5, MaxRevocationSeq: 3}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadUpdateHighWater(hwPath, 5)
	if err != nil || loaded.EffectiveMonotonicFloor() != 9 || loaded.MaxRevocationSeq != 3 {
		t.Fatalf("high-water roundtrip mismatch: %+v err=%v", loaded, err)
	}
	_ = os.Remove(hwPath)
	afterDel, err := LoadUpdateHighWater(hwPath, 5)
	if err != nil || afterDel.EffectiveMonotonicFloor() != 5 {
		t.Fatalf("deleting state file must never drop floor below embedded build seq 5, got %+v err=%v", afterDel, err)
	}
}

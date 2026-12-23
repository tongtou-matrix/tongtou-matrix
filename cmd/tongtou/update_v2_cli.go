package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func runUpdateV2Manifest(ctx context.Context, rawManifest []byte, origin, trustPubHex, keyID, rootPubHex, hwPath, targetExe string, checkOnly, preferCN, asJSON bool) error {
	var m seal.UpdateManifestV2
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return err
	}
	pubRaw, err := hex.DecodeString(strings.TrimSpace(trustPubHex))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return seal.ErrUpdateDisabledEG13a
	}
	kid := strings.TrimSpace(keyID)
	if kid == "" {
		kid = strings.TrimSpace(m.KeyID)
	}
	trust := seal.TrustKeySet{
		CurrentKeyID:  kid,
		CurrentPubKey: ed25519.PublicKey(pubRaw),
	}
	if rp := strings.TrimSpace(rootPubHex); rp != "" {
		rraw, rerr := hex.DecodeString(rp)
		if rerr != nil || len(rraw) != ed25519.PublicKeySize {
			return seal.ErrUpdateRevocation
		}
		trust.RootKeyID = "root"
		trust.RootPubKey = ed25519.PublicKey(rraw)
	}
	hw := seal.UpdateHighWaterState{EmbeddedBuildMonotonicSeq: EmbeddedBuildMonotonicSeq}
	if hwPath != "" {
		loaded, lerr := seal.LoadUpdateHighWater(hwPath, EmbeddedBuildMonotonicSeq)
		if lerr != nil {
			return lerr
		}
		hw = loaded
	}
	verified, err := seal.VerifyUpdateManifestV2(m, trust, hw, time.Now().UTC())
	if err != nil {
		return err
	}
	// Persist monotonic revocation floor immediately once root-signed revocation is verified.
	if hwPath != "" && (verified.NewMaxRevocationSeq > hw.MaxRevocationSeq || len(verified.MergedRevokedKeyIDs) > len(hw.RevokedKeyIDs)) {
		hw.MaxRevocationSeq = verified.NewMaxRevocationSeq
		hw.RevokedKeyIDs = verified.MergedRevokedKeyIDs
		if serr := seal.SaveUpdateHighWater(hwPath, hw); serr != nil {
			return serr
		}
	}

	var chosen *seal.UpdateArtifact
	for i := range m.Artifacts {
		a := &m.Artifacts[i]
		if a.Platform == runtime.GOOS && a.Arch == runtime.GOARCH {
			chosen = a
			break
		}
	}
	if chosen == nil {
		return fmt.Errorf("no v2 release artifact published for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if provenance.IsDebArtifact(chosen.PackageType, chosen.Filename) {
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"schema_ver": m.SchemaVer, "latest_version": m.Version, "monotonic_seq": m.MonotonicSeq,
				"deb_system_managed": true, "auto_install": false, "hint": "upgrade via apt/dpkg",
			})
		}
		fmt.Fprintf(os.Stdout, "New version %s available; .deb packages must be upgraded via apt/dpkg.\n", m.Version)
		return nil
	}
	if checkOnly {
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"schema_ver": m.SchemaVer, "current_version": Version, "latest_version": m.Version,
				"monotonic_seq": m.MonotonicSeq, "origin": origin, "signature_verified": true,
			})
		}
		fmt.Fprintf(os.Stdout, "Update available (v2): %s -> %s (seq=%d, origin=%s, Ed25519 PASS).\n", Version, m.Version, m.MonotonicSeq, origin)
		return nil
	}

	art := releaseArtifact{URL: chosen.URL, CNURL: chosen.CNURL, SHA256: chosen.SHA256, Size: chosen.SizeBytes}
	payload, usedURL, err := downloadVerifiedPayload(ctx, art, preferCN)
	if err != nil {
		return err
	}
	dest := strings.TrimSpace(targetExe)
	if dest == "" {
		dest = selfBinaryPath()
	}
	pkg, err := provenance.StageVerifiedPackage(
		filepath.Dir(dest), chosen.Filename, chosen.PackageType, m.Version,
		m.MonotonicSeq, payload, chosen.SHA256, chosen.SizeBytes,
	)
	if err != nil {
		return err
	}
	defer os.RemoveAll(pkg.PrivateDir)

	if _, err := provenance.AtomicSwapWithPrevAndVerify(
		dest, pkg,
		func(raw []byte) ([]byte, error) { return extractBinaryFromArchiveOrRaw(raw, "tongtou") },
		func(stagedBin string) error { return smokeVerifyUpdateBinary(stagedBin, m.Version) },
	); err != nil {
		return err
	}
	// Advance local monotonic_seq high-water ONLY after installation + smoke verification pass (§4.7).
	if hwPath != "" {
		hw.PersistedMonotonicSeq = m.MonotonicSeq
		hw.MaxRevocationSeq = verified.NewMaxRevocationSeq
		hw.RevokedKeyIDs = verified.MergedRevokedKeyIDs
		if serr := seal.SaveUpdateHighWater(hwPath, hw); serr != nil {
			return serr
		}
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true, "schema_ver": m.SchemaVer, "installed_version": m.Version,
			"monotonic_seq": m.MonotonicSeq, "origin": origin, "download_url": usedURL, "signature_verified": true,
		})
	}
	fmt.Fprintf(os.Stdout, "Successfully upgraded tongtou %s -> %s (v2 seq=%d, Ed25519+SHA256 verified).\n", Version, m.Version, m.MonotonicSeq)
	return nil
}

func smokeVerifyUpdateBinary(stagedBin, expectedVersion string) error {
	sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer scancel()
	out, err := exec.CommandContext(sctx, stagedBin, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("ERR_UPDATE_SMOKE_FAILED: new binary failed --version self-check (%s)", strings.TrimSpace(string(out)))
	}
	if v := strings.TrimSpace(expectedVersion); v != "" && !strings.Contains(string(out), v) {
		return fmt.Errorf("ERR_UPDATE_SMOKE_VERSION_MISMATCH: got %q, expected %q", strings.TrimSpace(string(out)), v)
	}
	return nil
}

func fetchRawManifest(ctx context.Context, originLabel, urlStr string) ([]byte, error) {
	if err := isAllowedUpdateURL(urlStr); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := newUpdateHTTPClient(8 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s HTTP %d", originLabel, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil || len(raw) == 0 {
		return nil, errors.New("empty update manifest response")
	}
	return raw, nil
}

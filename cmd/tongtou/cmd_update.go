package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// ReleasePublicKeyHex is stamped via -ldflags "-X main.ReleasePublicKeyHex=..." on official signed builds.
var ReleasePublicKeyHex = ""

// EmbeddedBuildMonotonicSeq is the built-in anti-downgrade floor (Plan V3.6 §4.7).
var EmbeddedBuildMonotonicSeq uint64 = 1

const (
	defaultGlobalManifestURL = "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download/release-manifest.json"
	defaultCNManifestURL     = "https://dl.tongtoumatrix.com/releases/latest/release-manifest.json"
)

const updateUsage = `usage: tongtou update [--check] [--rollback] [--source auto|global|cn] [--manifest-url URL] [--pubkey-hex HEX] [--json]
       tongtou update --sign-manifest --in FILE --privkey-hex HEX --out FILE
Synchronize and self-upgrade Tongtou Matrix across Global & Mainland China mirrors with Ed25519 verification:
  - --source auto (default): Concurrently races GitHub Releases and domestic China mirror CDN (fastest wins)
  - --check:                 Check for a newer signed X.Y.Z release without modifying the local binary
  - --rollback:              Restore the previous local .prev executable without network downloads
  - Fail-closed security:    Disabled when root public key is unprovisioned (EG-13a); refuses any signature or SHA-256 mismatch.`

type fetchedManifest struct {
	manifest releaseManifest
	raw      []byte
	origin   string
}

func isAllowedUpdateURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return errors.New("invalid update URL")
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && loopbackHost(u.Hostname()) {
		return nil
	}
	return errors.New("update URL must use HTTPS")
}

func newUpdateHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("too many update redirects")
			}
			return isAllowedUpdateURL(req.URL.String())
		},
	}
}

func fetchSingleManifest(ctx context.Context, originLabel, urlStr string) (fetchedManifest, error) {
	if err := isAllowedUpdateURL(urlStr); err != nil {
		return fetchedManifest{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return fetchedManifest{}, err
	}
	req.Header.Set("Accept", "application/json")
	client := newUpdateHTTPClient(8 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return fetchedManifest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fetchedManifest{}, fmt.Errorf("%s HTTP %d", originLabel, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return fetchedManifest{}, err
	}
	var peek struct {
		SchemaVer string `json:"schema_ver"`
		Version   string `json:"version"`
	}
	if json.Unmarshal(raw, &peek) == nil && peek.SchemaVer == seal.UpdateManifestSchemaV2 {
		return fetchedManifest{manifest: releaseManifest{Version: peek.Version}, raw: raw, origin: originLabel}, nil
	}
	var m releaseManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fetchedManifest{}, err
	}
	return fetchedManifest{manifest: m, raw: raw, origin: originLabel}, nil
}

// raceFetchManifest concurrently probes Global and China mirrors so domestic users never stall on GitHub timeouts.
func raceFetchManifest(ctx context.Context, source, customURL string) (fetchedManifest, error) {
	if customURL != "" {
		return fetchSingleManifest(ctx, "custom", customURL)
	}
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "global":
		return fetchSingleManifest(ctx, "global", defaultGlobalManifestURL)
	case "cn":
		return fetchSingleManifest(ctx, "cn", defaultCNManifestURL)
	case "", "auto":
		rctx, cancel := context.WithCancel(ctx)
		defer cancel()
		type res struct {
			fm  fetchedManifest
			err error
		}
		ch := make(chan res, 2)
		go func() {
			fm, err := fetchSingleManifest(rctx, "cn_mirror", defaultCNManifestURL)
			ch <- res{fm, err}
		}()
		go func() {
			fm, err := fetchSingleManifest(rctx, "github_global", defaultGlobalManifestURL)
			ch <- res{fm, err}
		}()
		var best *fetchedManifest
		var firstErr error
		// Wait briefly for the second mirror as well so a faster stale mirror cannot mask a newer release
		for i := 0; i < 2; i++ {
			var r res
			if best == nil {
				r = <-ch
			} else {
				select {
				case r = <-ch:
				case <-time.After(1200 * time.Millisecond):
					cancel()
					return *best, nil
				}
			}
			if r.err == nil {
				if best == nil {
					cp := r.fm
					best = &cp
				} else if compareSemVer3(r.fm.manifest.Version, best.manifest.Version) > 0 {
					cp := r.fm
					best = &cp
				}
			} else if firstErr == nil {
				firstErr = r.err
			}
		}
		cancel()
		if best != nil {
			return *best, nil
		}
		return fetchedManifest{}, fmt.Errorf("all update mirrors unreachable (tip: can also run 'npm i -g tongtou-matrix --registry=https://registry.npmmirror.com'): %v", firstErr)
	default:
		return fetchedManifest{}, errors.New("--source must be auto, global, or cn")
	}
}

func downloadVerifiedPayload(ctx context.Context, art releaseArtifact, preferCN bool) ([]byte, string, error) {
	urls := []string{art.URL}
	if preferCN && art.CNURL != "" {
		urls = []string{art.CNURL, art.URL}
	} else if art.CNURL != "" {
		urls = []string{art.URL, art.CNURL}
	}
	client := newUpdateHTTPClient(90 * time.Second)
	var lastErr error
	for _, u := range urls {
		if strings.TrimSpace(u) == "" {
			continue
		}
		if err := isAllowedUpdateURL(u); err != nil {
			lastErr = err
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxUpdateArchiveBytes+1))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, u)
			continue
		}
		if rerr != nil || int64(len(raw)) > maxUpdateArchiveBytes {
			lastErr = errors.New("artifact download exceeded 64 MiB limit")
			continue
		}
		if derr := verifyArtifactDigest(raw, art.SHA256, art.Size); derr != nil {
			lastErr = derr
			continue
		}
		return raw, u, nil
	}
	return nil, "", fmt.Errorf("download failed: %v", lastErr)
}

func runUpdate(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, updateUsage)
		return nil
	}
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	checkOnly := fs.Bool("check", false, "check for updates without installing")
	rollbackOnly := fs.Bool("rollback", false, "restore local .prev executable without network access")
	source := fs.String("source", "auto", "auto, global, or cn")
	manifestURL := fs.String("manifest-url", "", "override release manifest URL")
	pubHex := fs.String("pubkey-hex", "", "override Ed25519 release public key hex")
	keyID := fs.String("key-id", "", "expected signing key_id for v2 manifest")
	rootPubHex := fs.String("root-pubkey-hex", "", "root Ed25519 public key hex for v2 revocation checks")
	hwFile := fs.String("hw-file", "", "optional persistent high-water JSON file for v2 anti-downgrade")
	targetExe := fs.String("target-bin", "", "optional target binary path override for testing")
	signMode := fs.Bool("sign-manifest", false, "sign a release manifest JSON with Ed25519 private key")
	inFile := fs.String("in", "", "unsigned manifest JSON path")
	outFile := fs.String("out", "", "signed manifest JSON output path")
	privHex := fs.String("privkey-hex", "", "Ed25519 64-byte private key hex for --sign-manifest")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(updateUsage)
	}

	if *rollbackOnly {
		dest := strings.TrimSpace(*targetExe)
		if dest == "" {
			dest = selfBinaryPath()
		}
		if err := provenance.RollbackToLocalPrev(dest, ""); err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"ok": true, "rolled_back": true, "target": dest, "network_used": false,
			})
		}
		fmt.Fprintf(os.Stdout, "Rolled back %s to local .prev backup (no network download).\n", dest)
		return nil
	}

	if *signMode {
		raw, err := os.ReadFile(*inFile)
		if err != nil {
			return errors.New("cannot read --in manifest")
		}
		var m releaseManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			return errors.New("invalid --in manifest JSON")
		}
		pkBytes, err := hex.DecodeString(strings.TrimSpace(*privHex))
		if err != nil || len(pkBytes) != ed25519.PrivateKeySize {
			return errors.New("--privkey-hex must be a 64-byte Ed25519 private key in hex")
		}
		if err := signReleaseManifest(&m, ed25519.PrivateKey(pkBytes)); err != nil {
			return err
		}
		signed, _ := json.MarshalIndent(m, "", "  ")
		return os.WriteFile(*outFile, append(signed, '\n'), 0o600)
	}

	trustPub := strings.TrimSpace(*pubHex)
	if trustPub == "" {
		trustPub = strings.TrimSpace(ReleasePublicKeyHex)
	}
	if trustPub == "" {
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"update_enabled": false,
				"evidence_gap":   "EG-13a",
				"reason":         seal.ErrUpdateDisabledEG13a.Error(),
			})
		}
		return seal.ErrUpdateDisabledEG13a
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	fm, err := raceFetchManifest(ctx, *source, strings.TrimSpace(*manifestURL))
	if err != nil {
		return err
	}
	var peek struct {
		SchemaVer string `json:"schema_ver"`
	}
	if json.Unmarshal(fm.raw, &peek) == nil && peek.SchemaVer == seal.UpdateManifestSchemaV2 {
		preferCN := strings.Contains(fm.origin, "cn") || strings.EqualFold(*source, "cn")
		return runUpdateV2Manifest(ctx, fm.raw, fm.origin, trustPub, *keyID, *rootPubHex, strings.TrimSpace(*hwFile), strings.TrimSpace(*targetExe), *checkOnly, preferCN, *asJSON)
	}
	if err := verifyReleaseManifest(fm.manifest, trustPub); err != nil {
		return err
	}

	platKey := runtime.GOOS + "/" + runtime.GOARCH
	art, ok := fm.manifest.Artifacts[platKey]
	if !ok {
		return fmt.Errorf("no release artifact published for platform %s", platKey)
	}
	upToDate := compareSemVer3(Version, fm.manifest.Version) >= 0
	if *checkOnly || upToDate {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"current_version": Version, "latest_version": fm.manifest.Version,
				"up_to_date": upToDate, "origin": fm.origin, "signature_verified": true,
			})
		}
		if upToDate {
			fmt.Fprintf(os.Stdout, "tongtou %s is already up to date (verified via %s, Ed25519 PASS).\n", Version, fm.origin)
		} else {
			fmt.Fprintf(os.Stdout, "Update available: %s -> %s (origin=%s, Ed25519 PASS). Run 'tongtou update' to install.\n",
				Version, fm.manifest.Version, fm.origin)
		}
		return nil
	}

	preferCN := strings.Contains(fm.origin, "cn") || strings.EqualFold(*source, "cn")
	payload, usedURL, err := downloadVerifiedPayload(ctx, art, preferCN)
	if err != nil {
		return err
	}
	dest := strings.TrimSpace(*targetExe)
	if dest == "" {
		dest = selfBinaryPath()
	}
	pkg, err := provenance.StageVerifiedPackage(
		filepath.Dir(dest), "tongtou-update-pkg", "cli", fm.manifest.Version,
		EmbeddedBuildMonotonicSeq+1, payload, art.SHA256, int64(len(payload)),
	)
	if err != nil {
		return err
	}
	defer os.RemoveAll(pkg.PrivateDir)

	if _, err := provenance.AtomicSwapWithPrevAndVerify(
		dest, pkg,
		func(raw []byte) ([]byte, error) { return extractBinaryFromArchiveOrRaw(raw, "tongtou") },
		func(stagedBin string) error { return smokeVerifyUpdateBinary(stagedBin, fm.manifest.Version) },
	); err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true, "previous_version": Version, "installed_version": fm.manifest.Version,
			"origin": fm.origin, "download_url": usedURL, "signature_verified": true,
		})
	}
	fmt.Fprintf(os.Stdout, "Successfully upgraded tongtou %s -> %s (Ed25519 + SHA-256 verified from %s).\n",
		Version, fm.manifest.Version, fm.origin)
	return nil
}

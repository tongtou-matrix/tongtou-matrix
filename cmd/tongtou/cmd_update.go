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
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// Build-time pinned update trust anchors stamped via -ldflags on official signed releases (EG-13a).
var (
	ReleaseKeyID            = ""
	ReleasePublicKeyHex     = ""
	ReleaseRootKeyID        = ""
	ReleaseRootPublicKeyHex = ""
	ReleaseNextKeyID        = ""
	ReleaseNextPublicKeyHex = ""
	ReleaseTransitionWindow = ""
)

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
	pubHex := fs.String("pubkey-hex", "", "override Ed25519 release public key hex (test/explicit)")
	keyID := fs.String("key-id", "", "pinned signing key_id for v2 manifest")
	rootKeyID := fs.String("root-key-id", "", "pinned root key_id for v2 revocation")
	rootPubHex := fs.String("root-pubkey-hex", "", "pinned root Ed25519 public key hex for v2 revocation")
	nextKeyID := fs.String("next-key-id", "", "next signing key_id during rotation transition window")
	nextPubHex := fs.String("next-pubkey-hex", "", "next Ed25519 public key hex during rotation transition window")
	transitionWindow := fs.Bool("transition-window", false, "require current+next dual-signature rotation window")
	installChannel := fs.String("install-channel", "", "explicit install channel override (cli|deb)")
	hwFile := fs.String("hw-file", "", "persistent high-water JSON file (defaults alongside target binary)")
	targetExe := fs.String("target-bin", "", "optional target binary path override for testing")
	signMode := fs.Bool("sign-manifest", false, "sign a release manifest JSON with Ed25519 private key")
	inFile := fs.String("in", "", "unsigned manifest JSON path")
	outFile := fs.String("out", "", "signed manifest JSON output path")
	privHex := fs.String("privkey-hex", "", "Ed25519 64-byte private key hex for --sign-manifest")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(updateUsage)
	}

	if *rollbackOnly && (*checkOnly || *signMode) {
		return errors.New("ERR_UPDATE_CONFLICTING_FLAGS: --rollback 不能与 --check 或 --sign-manifest 同时使用")
	}

	if *rollbackOnly {
		dest := strings.TrimSpace(*targetExe)
		if dest == "" {
			dest = selfBinaryPath()
		}
		if err := provenance.RollbackToLocalPrev(dest, ""); err != nil {
			return fmt.Errorf("本地回滚失败，已保留当前程序：%w", err)
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"ok": true, "rolled_back": true, "target": dest, "network_used": false,
			})
		}
		fmt.Fprintf(os.Stdout, "已从本地已验 .prev 备份恢复 %s（零网络下载）。\n", dest)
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

	cfg := updateV2Config{
		KeyID:            firstUpdateVal(*keyID, ReleaseKeyID),
		PubHex:           firstUpdateVal(*pubHex, ReleasePublicKeyHex),
		RootKeyID:        firstUpdateVal(*rootKeyID, ReleaseRootKeyID),
		RootPubHex:       firstUpdateVal(*rootPubHex, ReleaseRootPublicKeyHex),
		NextKeyID:        firstUpdateVal(*nextKeyID, ReleaseNextKeyID),
		NextPubHex:       firstUpdateVal(*nextPubHex, ReleaseNextPublicKeyHex),
		TransitionWindow: *transitionWindow || strings.EqualFold(strings.TrimSpace(ReleaseTransitionWindow), "true"),
		HWPath:           strings.TrimSpace(*hwFile),
		TargetExe:        strings.TrimSpace(*targetExe),
		InstallChannel:   strings.TrimSpace(*installChannel),
		CheckOnly:        *checkOnly,
		AsJSON:           *asJSON,
	}
	// EG-13a: Validate pinned release + root trust anchors BEFORE any network fetch!
	trust, terr := buildUpdateTrustSet(cfg)
	if terr != nil {
		if *asJSON && errors.Is(terr, seal.ErrUpdateDisabledEG13a) {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"update_enabled": false,
				"evidence_gap":   "EG-13a",
				"reason":         seal.ErrUpdateDisabledEG13a.Error(),
			})
		}
		return terr
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	fm, err := raceFetchManifest(ctx, *source, strings.TrimSpace(*manifestURL))
	if err != nil {
		return fmt.Errorf("获取更新清单失败，已保留原程序：%w", err)
	}
	var peek struct {
		SchemaVer string `json:"schema_ver"`
	}
	if json.Unmarshal(fm.raw, &peek) != nil || peek.SchemaVer != seal.UpdateManifestSchemaV2 {
		return fmt.Errorf("更新清单格式不受支持，已保留原程序：%w (legacy v1 manifests are disabled)", seal.ErrUpdateSchema)
	}
	cfg.Origin = fm.origin
	cfg.PreferCN = strings.Contains(fm.origin, "cn") || strings.EqualFold(*source, "cn")
	return runUpdateV2Manifest(ctx, fm.raw, trust, cfg)
}

func firstUpdateVal(a, b string) string {
	if t := strings.TrimSpace(a); t != "" {
		return t
	}
	return strings.TrimSpace(b)
}

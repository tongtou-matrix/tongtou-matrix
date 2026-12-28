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

// EmbeddedBuildMonotonicSeqStr is the built-in anti-downgrade floor stamped via
// -ldflags "-X main.EmbeddedBuildMonotonicSeqStr=..." on official signed builds (§4.7).
var EmbeddedBuildMonotonicSeqStr = "1"

const defaultGlobalManifestURL = "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download/release-manifest.json"

const updateUsage = `usage: tongtou update [--check] [--rollback] [--source auto|global|cn] [--manifest-url URL] [--json]
       tongtou update --sign-manifest --in FILE --privkey-hex HEX --out FILE
Self-upgrade Tongtou Matrix with Ed25519 verification.
  - --source auto (default) or global: GitHub Releases
  - --source cn: Unavailable. Exits offline. Separate option: npm i -g tongtou-matrix --registry=https://registry.npmmirror.com
  - --check:                 Check for a newer signed X.Y.Z release without modifying the local binary
  - --rollback:              Restore the previous local pinned .prev executable without network downloads
  - Fail-closed security:    Build-pinned root & release keys only (EG-13a disabled when unprovisioned).`

func updateSource(source, custom string) (origin, address string, err error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "cn":
		return "", "", errors.New("国内独立更新源暂未上线，请使用默认源或国内 npm 镜像安装（原程序未改动）")
	case "auto", "global", "":
		if custom != "" {
			return "custom", custom, seal.ValidateUpdateURL(custom)
		}
		return "global", defaultGlobalManifestURL, nil
	default:
		return "", "", errors.New("--source must be auto, global, or cn")
	}
}

func newUpdateHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("too many update redirects")
			}
			if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return errors.New("update redirect must use HTTPS")
			}
			return seal.ValidateUpdateURL(req.URL.String())
		},
	}
}

func fetchUpdate(ctx context.Context, address string, timeout time.Duration, limit int64) ([]byte, error) {
	if err := seal.ValidateUpdateURL(address); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := newUpdateHTTPClient(timeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("update download exceeded %d bytes", limit)
	}
	return raw, nil
}

func downloadVerifiedPayload(ctx context.Context, art *seal.UpdateArtifact) ([]byte, error) {
	raw, err := fetchUpdate(ctx, art.URL, 90*time.Second, maxUpdateArchiveBytes)
	if err != nil {
		return nil, err
	}
	if err := verifyArtifactDigest(raw, art.SHA256, art.SizeBytes); err != nil {
		return nil, err
	}
	return raw, nil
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
	installChannel := fs.String("install-channel", "", "optional deb channel hint (system /opt/tongtou-matrix always forces deb)")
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

	origin, address, err := updateSource(*source, strings.TrimSpace(*manifestURL))
	if err != nil {
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"ok": false, "network_used": false, "reason": err.Error(),
			})
		}
		return err
	}

	if *rollbackOnly {
		dest := strings.TrimSpace(*targetExe)
		if dest == "" {
			dest = selfBinaryPath()
		}
		if resolveInstallChannel(*installChannel, dest) == "deb" {
			return fmt.Errorf("本地回滚已禁用（.deb 系统包须由 apt/dpkg 管理）：%w", provenance.ErrDebSystemManagedOnly)
		}
		unlock, lerr := acquireUpdateTargetLock(dest)
		if lerr != nil {
			return lerr
		}
		defer unlock()
		if err := provenance.RollbackToLocalPrev(dest, ""); err != nil {
			return fmt.Errorf("本地回滚失败（请核查目标程序当前状态）：%w", err)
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

	// F5-03: Production CLI trust anchors come exclusively from build-pinned package variables (zero argv substitution).
	cfg := updateV2Config{
		KeyID:            strings.TrimSpace(ReleaseKeyID),
		PubHex:           strings.TrimSpace(ReleasePublicKeyHex),
		RootKeyID:        strings.TrimSpace(ReleaseRootKeyID),
		RootPubHex:       strings.TrimSpace(ReleaseRootPublicKeyHex),
		NextKeyID:        strings.TrimSpace(ReleaseNextKeyID),
		NextPubHex:       strings.TrimSpace(ReleaseNextPublicKeyHex),
		TransitionWindow: strings.EqualFold(strings.TrimSpace(ReleaseTransitionWindow), "true"),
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

	raw, err := fetchUpdate(ctx, address, 8*time.Second, 512<<10)
	if err != nil {
		return fmt.Errorf("获取更新清单失败，已保留原程序：%w", err)
	}
	var peek struct {
		SchemaVer string `json:"schema_ver"`
	}
	if json.Unmarshal(raw, &peek) != nil || peek.SchemaVer != seal.UpdateManifestSchemaV2 {
		return fmt.Errorf("更新清单格式不受支持，已保留原程序：%w (legacy v1 manifests are disabled)", seal.ErrUpdateSchema)
	}
	cfg.Origin = origin
	return runUpdateV2Manifest(ctx, raw, trust, cfg)
}

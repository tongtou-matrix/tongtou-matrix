package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

type updateV2Config struct {
	Origin           string
	KeyID            string
	PubHex           string
	RootKeyID        string
	RootPubHex       string
	NextKeyID        string
	NextPubHex       string
	TransitionWindow bool
	HWPath           string
	TargetExe        string
	InstallChannel   string
	CheckOnly        bool
	PreferCN         bool
	AsJSON           bool
}

// embeddedBuildMonotonicSeq parses the build-time -ldflags string EmbeddedBuildMonotonicSeqStr.
func embeddedBuildMonotonicSeq() (uint64, error) {
	v, err := strconv.ParseUint(strings.TrimSpace(EmbeddedBuildMonotonicSeqStr), 10, 64)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("ERR_UPDATE_BUILD_SEQ: invalid EmbeddedBuildMonotonicSeqStr %q", EmbeddedBuildMonotonicSeqStr)
	}
	return v, nil
}

func buildUpdateTrustSet(cfg updateV2Config) (seal.TrustKeySet, error) {
	pubRaw, err := hex.DecodeString(strings.TrimSpace(cfg.PubHex))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize || strings.TrimSpace(cfg.KeyID) == "" {
		return seal.TrustKeySet{}, seal.ErrUpdateDisabledEG13a
	}
	rootRaw, err := hex.DecodeString(strings.TrimSpace(cfg.RootPubHex))
	rootID := strings.TrimSpace(cfg.RootKeyID)
	if rootID == "" && len(rootRaw) == ed25519.PublicKeySize {
		rootID = "root"
	}
	if err != nil || len(rootRaw) != ed25519.PublicKeySize || rootID == "" {
		return seal.TrustKeySet{}, seal.ErrUpdateDisabledEG13a
	}
	trust := seal.TrustKeySet{
		RootKeyID:        rootID,
		RootPubKey:       ed25519.PublicKey(rootRaw),
		CurrentKeyID:     strings.TrimSpace(cfg.KeyID),
		CurrentPubKey:    ed25519.PublicKey(pubRaw),
		TransitionWindow: cfg.TransitionWindow,
	}
	if np := strings.TrimSpace(cfg.NextPubHex); np != "" || strings.TrimSpace(cfg.NextKeyID) != "" {
		nraw, nerr := hex.DecodeString(np)
		if nerr != nil || len(nraw) != ed25519.PublicKeySize || strings.TrimSpace(cfg.NextKeyID) == "" {
			return seal.TrustKeySet{}, seal.ErrUpdateKeyRejected
		}
		trust.NextKeyID = strings.TrimSpace(cfg.NextKeyID)
		trust.NextPubKey = ed25519.PublicKey(nraw)
	}
	if !trust.Provisioned() {
		return seal.TrustKeySet{}, seal.ErrUpdateDisabledEG13a
	}
	return trust, nil
}

// resolveInstallChannel enforces that system-managed paths (/opt/tongtou-matrix/...)
// ALWAYS resolve to "deb" regardless of any explicit CLI flag (F5-07).
func resolveInstallChannel(explicit, destPath string) string {
	clean := filepath.Clean(destPath)
	if strings.HasPrefix(clean, "/opt/tongtou-matrix/") || clean == "/opt/tongtou-matrix" {
		return "deb"
	}
	if strings.EqualFold(strings.TrimSpace(explicit), "deb") {
		return "deb"
	}
	return "cli"
}

func selectV2Artifact(arts []seal.UpdateArtifact, channel string) (*seal.UpdateArtifact, bool) {
	var cliMatch, debMatch *seal.UpdateArtifact
	for i := range arts {
		a := &arts[i]
		if a.Platform != runtime.GOOS || a.Arch != runtime.GOARCH {
			continue
		}
		if provenance.IsDebArtifact(a.PackageType, a.Filename) {
			if debMatch == nil {
				debMatch = a
			}
		} else if cliMatch == nil {
			cliMatch = a
		}
	}
	if channel == "deb" {
		if debMatch != nil {
			return debMatch, true
		}
		return cliMatch, true
	}
	if cliMatch != nil {
		return cliMatch, false
	}
	if debMatch != nil {
		return debMatch, true
	}
	return nil, false
}

func defaultDebHWPath(explicit string) string {
	if t := strings.TrimSpace(explicit); t != "" {
		return t
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".tongtou", "update-hw.json")
	}
	return ""
}

func runUpdateV2Manifest(ctx context.Context, rawManifest []byte, trust seal.TrustKeySet, cfg updateV2Config) error {
	var m seal.UpdateManifestV2
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return fmt.Errorf("ERR_UPDATE_SCHEMA: 更新清单 JSON 解析失败 (%w)", err)
	}
	buildSeq, err := embeddedBuildMonotonicSeq()
	if err != nil {
		return err
	}
	dest := strings.TrimSpace(cfg.TargetExe)
	if dest == "" {
		dest = selfBinaryPath()
	}
	channel := resolveInstallChannel(cfg.InstallChannel, dest)

	// F5-07: System-managed .deb channel NEVER creates lock files in read-only install dirs (e.g. /opt/tongtou-matrix).
	var hwPath string
	if channel == "deb" {
		hwPath = defaultDebHWPath(cfg.HWPath)
	} else {
		hwPath = strings.TrimSpace(cfg.HWPath)
		if hwPath == "" {
			hwPath = filepath.Join(filepath.Dir(dest), ".tongtou-update-hw.json")
		}
		unlock, lerr := acquireUpdateTargetLock(dest)
		if lerr != nil {
			return lerr
		}
		defer unlock()
	}

	hw := seal.UpdateHighWaterState{EmbeddedBuildMonotonicSeq: buildSeq}
	if hwPath != "" {
		loaded, lerr := seal.LoadUpdateHighWater(hwPath, buildSeq)
		if lerr != nil && !(channel == "deb" && os.IsPermission(lerr)) {
			return fmt.Errorf("ERR_UPDATE_HW_LOAD: 本地更新高水位读取失败 (%w)", lerr)
		}
		if lerr == nil {
			hw = loaded
		}
	}

	verified, verr := seal.VerifyUpdateManifestV2(m, trust, hw, time.Now().UTC())
	// F5-04: Persist verified root-signed revocation state EVEN WHEN the manifest's signing key is rejected!
	if hwPath != "" && (verified.NewMaxRevocationSeq > hw.MaxRevocationSeq || len(verified.MergedRevokedKeyIDs) > len(hw.RevokedKeyIDs)) {
		hw.MaxRevocationSeq = verified.NewMaxRevocationSeq
		hw.RevokedKeyIDs = verified.MergedRevokedKeyIDs
		if serr := seal.SaveUpdateHighWater(hwPath, hw); serr != nil && channel != "deb" {
			return fmt.Errorf("ERR_UPDATE_HW_SAVE: 吊销状态持久化失败 (%w)", serr)
		}
	}
	if verr != nil {
		return fmt.Errorf("更新校验失败，已保留原程序：%w", verr)
	}

	chosen, isDebManaged := selectV2Artifact(m.Artifacts, channel)
	if chosen == nil {
		return fmt.Errorf("ERR_UPDATE_NO_ARTIFACT: 当前平台 %s/%s 无发布包", runtime.GOOS, runtime.GOARCH)
	}
	if isDebManaged {
		if cfg.AsJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"schema_ver": m.SchemaVer, "latest_version": m.Version, "monotonic_seq": m.MonotonicSeq,
				"deb_system_managed": true, "auto_install": false, "hint": "有新版本，请通过 apt 升级",
			})
		}
		fmt.Fprintf(os.Stdout, "检测到新版本 %s；.deb 系统包请通过 apt/dpkg 升级（不执行用户态自覆写）。\n", m.Version)
		return nil
	}
	if cfg.CheckOnly {
		if cfg.AsJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"schema_ver": m.SchemaVer, "current_version": Version, "latest_version": m.Version,
				"monotonic_seq": m.MonotonicSeq, "origin": cfg.Origin, "signature_verified": true,
			})
		}
		fmt.Fprintf(os.Stdout, "检测到可升级版本 (v2): %s -> %s (seq=%d, origin=%s, Ed25519 PASS).\n", Version, m.Version, m.MonotonicSeq, cfg.Origin)
		return nil
	}

	art := releaseArtifact{URL: chosen.URL, CNURL: chosen.CNURL, SHA256: chosen.SHA256, Size: chosen.SizeBytes}
	payload, usedURL, err := downloadVerifiedPayload(ctx, art, cfg.PreferCN)
	if err != nil {
		return fmt.Errorf("更新下载或摘要校验失败，已保留原程序：%w", err)
	}
	pkg, err := provenance.StageVerifiedPackage(
		filepath.Dir(dest), chosen.Filename, chosen.PackageType, m.Version,
		m.MonotonicSeq, payload, chosen.SHA256, chosen.SizeBytes,
	)
	if err != nil {
		return fmt.Errorf("更新包暂存校验失败，已保留原程序：%w", err)
	}
	defer os.RemoveAll(pkg.PrivateDir)

	if _, err := provenance.AtomicSwapWithPrevAndVerify(
		dest, pkg,
		func(raw []byte) ([]byte, error) { return extractBinaryFromArchiveOrRaw(raw, "tongtou") },
		func(stagedBin string) error { return smokeVerifyUpdateBinary(stagedBin, m.Version) },
	); err != nil {
		return fmt.Errorf("更新安装或自检失败：%w", err)
	}
	// Advance local monotonic_seq high-water ONLY after installation + smoke verification pass (§4.7).
	// B1/F5-01: If saving the new high-water fails, roll back immediately to .prev so new binary + old floor never coexist!
	hw.PersistedMonotonicSeq = m.MonotonicSeq
	hw.MaxRevocationSeq = verified.NewMaxRevocationSeq
	hw.RevokedKeyIDs = verified.MergedRevokedKeyIDs
	if serr := seal.SaveUpdateHighWater(hwPath, hw); serr != nil {
		if rbErr := provenance.RollbackToLocalPrev(dest, ""); rbErr != nil {
			return fmt.Errorf("ERR_UPDATE_HW_SAVE_ROLLBACK_FAILED: 更新高水位落盘失败 (%w) 且自动回滚失败 (%v)", serr, rbErr)
		}
		return fmt.Errorf("ERR_UPDATE_HW_SAVE: 更新高水位落盘失败，已自动回滚至原程序 (%w)", serr)
	}
	if cfg.AsJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true, "schema_ver": m.SchemaVer, "installed_version": m.Version,
			"monotonic_seq": m.MonotonicSeq, "origin": cfg.Origin, "download_url": usedURL, "signature_verified": true,
		})
	}
	fmt.Fprintf(os.Stdout, "已成功升级 tongtou %s -> %s (v2 seq=%d, Ed25519+SHA256 校验通过).\n", Version, m.Version, m.MonotonicSeq)
	return nil
}

func smokeVerifyUpdateBinary(stagedBin, expectedVersion string) error {
	sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer scancel()
	out, err := exec.CommandContext(sctx, stagedBin, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("ERR_UPDATE_SMOKE_FAILED: 新二进制 --version 自检失败 (%s)", strings.TrimSpace(string(out)))
	}
	want := strings.TrimSpace(expectedVersion)
	if want == "" {
		return errors.New("ERR_UPDATE_SMOKE_VERSION_MISMATCH: missing expected version")
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	matched := (len(fields) == 2 && fields[0] == "tongtou" && fields[1] == want) ||
		(len(fields) == 1 && fields[0] == want)
	if !matched {
		return fmt.Errorf("ERR_UPDATE_SMOKE_VERSION_MISMATCH: got %q, expected exact version %q", strings.TrimSpace(string(out)), want)
	}
	return nil
}

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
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

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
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

// saveUpdateHighWaterFn is overridden only in unit tests to inject post-swap HW save faults.
var saveUpdateHighWaterFn = seal.SaveUpdateHighWater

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

func isSystemManagedDebPath(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	check := func(cand string) bool {
		c := filepath.ToSlash(filepath.Clean(cand))
		return c == "/opt/tongtou-matrix" || strings.HasPrefix(c, "/opt/tongtou-matrix/")
	}
	if check(p) {
		return true
	}
	if abs, err := filepath.Abs(p); err == nil {
		if check(abs) {
			return true
		}
		if realTarget, rerr := filepath.EvalSymlinks(abs); rerr == nil && check(realTarget) {
			return true
		}
		if linkDest, lerr := os.Readlink(abs); lerr == nil {
			if !filepath.IsAbs(linkDest) {
				linkDest = filepath.Join(filepath.Dir(abs), linkDest)
			}
			if check(linkDest) {
				return true
			}
		}
		if realDir, derr := filepath.EvalSymlinks(filepath.Dir(abs)); derr == nil && check(filepath.Join(realDir, filepath.Base(abs))) {
			return true
		}
	}
	return false
}

// resolveInstallChannel enforces that real system-managed paths (/opt/tongtou-matrix/...,
// including relative paths and symlink aliases) ALWAYS resolve to "deb" (F5-07).
func resolveInstallChannel(explicit, destPath string) string {
	if isSystemManagedDebPath(destPath) {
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

func mergeUniqueStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range append(append([]string(nil), a...), b...) {
		if t := strings.TrimSpace(s); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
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

	var hwPath string
	var debStateWarn string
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
	if hwPath == "" {
		if channel == "deb" {
			debStateWarn = "deb high-water path unavailable"
		}
	} else {
		loaded, lerr := seal.LoadUpdateHighWater(hwPath, buildSeq)
		if lerr != nil {
			if channel == "deb" {
				debStateWarn = fmt.Sprintf("deb high-water state unavailable: %v", lerr)
			} else {
				return fmt.Errorf("ERR_UPDATE_HW_LOAD: 本地更新高水位读取失败 (%w)", lerr)
			}
		} else {
			hw = loaded
		}
		if channel != "deb" {
			if rerr := reconcilePendingUpdateCommit(hwPath, dest, &hw); rerr != nil {
				return rerr
			}
		}
	}

	verified, verr := seal.VerifyUpdateManifestV2(m, trust, hw, time.Now().UTC())
	if hwPath != "" && (verified.NewMaxRevocationSeq > hw.MaxRevocationSeq || len(verified.MergedRevokedKeyIDs) > len(hw.RevokedKeyIDs)) {
		hw.MaxRevocationSeq = verified.NewMaxRevocationSeq
		hw.RevokedKeyIDs = verified.MergedRevokedKeyIDs
		if serr := saveUpdateHighWaterFn(hwPath, hw); serr != nil {
			if channel == "deb" {
				debStateWarn = fmt.Sprintf("deb revocation persistence unavailable: %v", serr)
			} else {
				return fmt.Errorf("ERR_UPDATE_HW_SAVE: 吊销状态持久化失败 (%w)", serr)
			}
		}
	}
	if verr != nil {
		if debStateWarn != "" {
			return fmt.Errorf("更新校验失败，已保留原程序（状态不可用警告：%s）：%w", debStateWarn, verr)
		}
		return fmt.Errorf("更新校验失败，已保留原程序：%w", verr)
	}

	chosen, isDebManaged := selectV2Artifact(m.Artifacts, channel)
	if chosen == nil {
		return fmt.Errorf("ERR_UPDATE_NO_ARTIFACT: 当前平台 %s/%s 无发布包", runtime.GOOS, runtime.GOARCH)
	}
	if isDebManaged {
		if cfg.AsJSON {
			out := map[string]any{
				"schema_ver": m.SchemaVer, "latest_version": m.Version, "monotonic_seq": m.MonotonicSeq,
				"deb_system_managed": true, "auto_install": false, "hint": "有新版本，请通过 apt 升级",
			}
			if debStateWarn != "" {
				out["hw_state_unavailable"] = true
				out["hw_state_warning"] = debStateWarn
			}
			return json.NewEncoder(os.Stdout).Encode(out)
		}
		if debStateWarn != "" {
			fmt.Fprintf(os.Stderr, "警告：本地高水位/吊销状态不可用（%s）。\n", debStateWarn)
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

	priorAbsent, priorSHA, perr := inspectPriorBinary(dest)
	if perr != nil {
		return perr
	}
	canonDest, cerr := canonicalUpdateTarget(dest)
	if cerr != nil {
		return fmt.Errorf("ERR_UPDATE_TARGET_PATH: 无法解析安装目标绝对路径 (%w)", cerr)
	}
	var extractedSHA string
	extractAndRecord := func(raw []byte) ([]byte, error) {
		bin, eerr := extractBinaryFromArchiveOrRaw(raw, "tongtou")
		if eerr != nil {
			return nil, eerr
		}
		s := sha256.Sum256(bin)
		extractedSHA = hex.EncodeToString(s[:])
		if werr := writePendingUpdateCommit(hwPath, pendingUpdateCommit{
			TargetPath:        canonDest,
			PriorAbsent:       priorAbsent,
			PriorBinSHA256:    priorSHA,
			ExpectedBinSHA256: extractedSHA,
			MonotonicSeq:      m.MonotonicSeq,
			MaxRevocationSeq:  verified.NewMaxRevocationSeq,
			RevokedKeyIDs:     verified.MergedRevokedKeyIDs,
		}); werr != nil {
			return nil, fmt.Errorf("ERR_UPDATE_HW_SAVE: 更新前写入待对账日志失败，已保留原程序 (%w)", werr)
		}
		return bin, nil
	}
	swapRcpt, err := provenance.AtomicSwapWithPrevAndVerify(
		dest, pkg, extractAndRecord,
		func(stagedBin string) error { return smokeVerifyUpdateBinary(stagedBin, m.Version) },
	)
	if err != nil {
		// Remove .pending ONLY if target on disk is verified unchanged from proven prior state; otherwise retain!
		if priorAbsent {
			if _, serr := os.Stat(dest); os.IsNotExist(serr) {
				_ = os.Remove(pendingJournalPath(hwPath))
			}
		} else if priorSHA != "" {
			if curBytes, rerr := os.ReadFile(dest); rerr == nil {
				s := sha256.Sum256(curBytes)
				if hex.EncodeToString(s[:]) == priorSHA {
					_ = os.Remove(pendingJournalPath(hwPath))
				}
			}
		}
		return fmt.Errorf("更新安装或自检失败：%w", err)
	}

	hw.PersistedMonotonicSeq = m.MonotonicSeq
	hw.MaxRevocationSeq = verified.NewMaxRevocationSeq
	hw.RevokedKeyIDs = verified.MergedRevokedKeyIDs
	if serr := saveUpdateHighWaterFn(hwPath, hw); serr != nil {
		if !swapRcpt.HadPriorTarget {
			return fmt.Errorf("ERR_UPDATE_HW_SAVE: 安装完成但高水位落盘失败且无原件可回滚，已保留 .pending 日志供下次对账 (%w)", serr)
		}
		if rbErr := provenance.RollbackToLocalPrev(dest, swapRcpt.PrevSHA256); rbErr != nil {
			return fmt.Errorf("ERR_UPDATE_HW_SAVE_ROLLBACK_FAILED: 更新高水位落盘失败 (%w) 且自动回滚失败 (%v)，已保留 .pending 日志", serr, rbErr)
		}
		_ = os.Remove(pendingJournalPath(hwPath))
		return fmt.Errorf("ERR_UPDATE_HW_SAVE: 更新高水位落盘失败，已自动回滚至本次备份原程序 (%w)", serr)
	}
	_ = os.Remove(pendingJournalPath(hwPath))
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
	cmd := exec.CommandContext(sctx, stagedBin, "--version")
	adapter.ConfigureBackground(cmd)
	var output lockedBuffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := runOwned(sctx, cmd, ""); err != nil {
		return fmt.Errorf("ERR_UPDATE_SMOKE_FAILED: 新二进制 --version 自检失败 (%s): %w", strings.TrimSpace(output.String()), err)
	}
	want := strings.TrimSpace(expectedVersion)
	if want == "" {
		return errors.New("ERR_UPDATE_SMOKE_VERSION_MISMATCH: missing expected version")
	}
	out := strings.TrimSpace(output.String())
	fields := strings.Fields(out)
	matched := (len(fields) == 2 && fields[0] == "tongtou" && fields[1] == want) ||
		(len(fields) == 1 && fields[0] == want)
	if !matched {
		return fmt.Errorf("ERR_UPDATE_SMOKE_VERSION_MISMATCH: got %q, expected exact version %q", out, want)
	}
	return nil
}

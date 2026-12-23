package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

type pendingUpdateCommit struct {
	TargetPath        string   `json:"target_path"`
	PriorAbsent       bool     `json:"prior_absent,omitempty"`
	PriorBinSHA256    string   `json:"prior_bin_sha256,omitempty"`
	ExpectedBinSHA256 string   `json:"expected_bin_sha256"`
	MonotonicSeq      uint64   `json:"monotonic_seq"`
	MaxRevocationSeq  uint64   `json:"max_revocation_seq"`
	RevokedKeyIDs     []string `json:"revoked_key_ids,omitempty"`
}

func pendingJournalPath(hwPath string) string { return hwPath + ".pending" }

// canonicalUpdateTarget returns a stable absolute target path so relative names
// across different working directories cannot collide in a shared high-water journal.
func canonicalUpdateTarget(p string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(p))
	if err != nil {
		return "", err
	}
	if realTarget, rerr := filepath.EvalSymlinks(abs); rerr == nil && realTarget != "" {
		return filepath.Clean(realTarget), nil
	}
	if realDir, derr := filepath.EvalSymlinks(filepath.Dir(abs)); derr == nil && realDir != "" {
		return filepath.Clean(filepath.Join(realDir, filepath.Base(abs))), nil
	}
	return filepath.Clean(abs), nil
}

func inspectPriorBinary(destPath string) (priorAbsent bool, priorSHA string, err error) {
	origBytes, oerr := os.ReadFile(destPath)
	if oerr != nil {
		if os.IsNotExist(oerr) {
			return true, "", nil
		}
		return false, "", fmt.Errorf("ERR_UPDATE_PRIOR_READ: 无法读取原程序以记录对账基线，已停止更新 (%w)", oerr)
	}
	s := sha256.Sum256(origBytes)
	return false, hex.EncodeToString(s[:]), nil
}

func writePendingUpdateCommit(hwPath string, p pendingUpdateCommit) error {
	if err := os.MkdirAll(filepath.Dir(hwPath), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(hwPath), ".update-pending-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, pendingJournalPath(hwPath))
}

// reconcilePendingUpdateCommit recovers from a crash/SIGKILL between binary swap and
// SaveUpdateHighWater. It verifies canonical TargetPath and ONLY deletes .pending when:
// (a) target matches ExpectedBinSHA256 and HW save succeeds,
// (b) target matches PriorBinSHA256, or
// (c) target is absent AND p.PriorAbsent == true (explicitly proven absent pre-swap).
// Legacy journals missing PriorAbsent/PriorBinSHA256, target mismatches, read errors,
// or ambiguous hashes retain .pending and stop update fail-closed (F5-01).
func reconcilePendingUpdateCommit(hwPath, destPath string, hw *seal.UpdateHighWaterState) error {
	jp := pendingJournalPath(hwPath)
	raw, err := os.ReadFile(jp)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var p pendingUpdateCommit
	if err := json.Unmarshal(raw, &p); err != nil {
		return fmt.Errorf("ERR_UPDATE_PENDING_CORRUPT: 待对账更新日志损坏，已保留日志并停止更新 (%w)", err)
	}
	curCanon, cerr := canonicalUpdateTarget(destPath)
	if cerr != nil {
		return fmt.Errorf("ERR_UPDATE_PENDING_TARGET_MISMATCH: 无法解析目标绝对路径 (%w)", cerr)
	}
	if !filepath.IsAbs(p.TargetPath) || filepath.Clean(p.TargetPath) != curCanon {
		return fmt.Errorf("ERR_UPDATE_PENDING_TARGET_MISMATCH: 待对账日志目标 %q 与当前目标 %q 不一致，已保留日志并停止更新", p.TargetPath, curCanon)
	}
	binBytes, rerr := os.ReadFile(destPath)
	if rerr != nil {
		if os.IsNotExist(rerr) && p.PriorAbsent && p.PriorBinSHA256 == "" {
			return os.Remove(jp)
		}
		return fmt.Errorf("ERR_UPDATE_PENDING_UNREADABLE: 无法读取待对账目标文件，已保留日志并停止更新 (%w)", rerr)
	}
	sum := sha256.Sum256(binBytes)
	curSHA := hex.EncodeToString(sum[:])
	if p.ExpectedBinSHA256 != "" && curSHA == strings.ToLower(strings.TrimSpace(p.ExpectedBinSHA256)) {
		if p.MonotonicSeq > hw.PersistedMonotonicSeq {
			hw.PersistedMonotonicSeq = p.MonotonicSeq
		}
		if p.MaxRevocationSeq > hw.MaxRevocationSeq {
			hw.MaxRevocationSeq = p.MaxRevocationSeq
		}
		if len(p.RevokedKeyIDs) > 0 {
			hw.RevokedKeyIDs = mergeUniqueStrings(hw.RevokedKeyIDs, p.RevokedKeyIDs)
		}
		if serr := saveUpdateHighWaterFn(hwPath, *hw); serr != nil {
			return fmt.Errorf("ERR_UPDATE_RECONCILE_HW: 对账保存高水位失败，已保留日志并停止更新 (%w)", serr)
		}
		return os.Remove(jp)
	}
	if p.PriorBinSHA256 != "" && curSHA == strings.ToLower(strings.TrimSpace(p.PriorBinSHA256)) {
		return os.Remove(jp)
	}
	return fmt.Errorf("ERR_UPDATE_PENDING_AMBIGUOUS: 目标文件摘要与预期新旧版本均不匹配，已保留日志并停止更新")
}

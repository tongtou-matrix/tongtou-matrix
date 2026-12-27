package provenance

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	// ErrDebSystemManagedOnly enforces §4.7: .deb packages exit self-install and use apt/dpkg only.
	ErrDebSystemManagedOnly = errors.New("ERR_UPDATE_DEB_SYSTEM_MANAGED: .deb updates are announcement-only; upgrade via apt/dpkg")
	// ErrBoundPackageTampered signals post-verification file tampering or swap (T-UPD-01).
	ErrBoundPackageTampered = errors.New("ERR_UPDATE_BOUND_TAMPERED: staged package bytes no longer match verified SHA-256")
	// ErrUpdateRollbackUnavailable signals no verified local .prev binary exists for rollback.
	ErrUpdateRollbackUnavailable = errors.New("ERR_UPDATE_ROLLBACK_UNAVAILABLE: no local .prev binary available")
)

// BoundUpdatePackage binds a verified package stored in a private 0700 temp directory
// as a 0400 read-only file with its verified SHA-256 digest and byte size (§4.7 T-UPD-01).
type BoundUpdatePackage struct {
	PrivateDir     string `json:"private_dir"`
	ReadOnlyPath   string `json:"readonly_path"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ExpectedSize   int64  `json:"expected_size"`
	PackageType    string `json:"package_type"`
	Version        string `json:"version"`
	MonotonicSeq   uint64 `json:"monotonic_seq"`
}

// IsDebArtifact reports whether an artifact belongs to the apt/dpkg-managed .deb lane.
func IsDebArtifact(packageType, filename string) bool {
	pt := strings.ToLower(strings.TrimSpace(packageType))
	fn := strings.ToLower(strings.TrimSpace(filename))
	return pt == "deb" || strings.HasSuffix(fn, ".deb")
}

// StageVerifiedPackage verifies payload SHA-256 and size, writes it to a private 0700
// directory, fsyncs, and locks the file read-only (0400). Refuses .deb artifacts.
func StageVerifiedPackage(parentDir, filename, packageType, version string, monotonicSeq uint64, payload []byte, expectedSHA256 string, expectedSize int64) (BoundUpdatePackage, error) {
	if IsDebArtifact(packageType, filename) {
		return BoundUpdatePackage{}, ErrDebSystemManagedOnly
	}
	base := filepath.Base(strings.TrimSpace(filename))
	if base == "" || base == "." || base == ".." || base != strings.TrimSpace(filename) || strings.ContainsAny(base, `/\`) {
		return BoundUpdatePackage{}, errors.New("invalid package filename")
	}
	if expectedSize <= 0 || int64(len(payload)) != expectedSize {
		return BoundUpdatePackage{}, fmt.Errorf("size mismatch: got %d expected %d", len(payload), expectedSize)
	}
	sum := sha256.Sum256(payload)
	gotHex := hex.EncodeToString(sum[:])
	wantHex := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if gotHex != wantHex {
		return BoundUpdatePackage{}, fmt.Errorf("sha256 mismatch: got %s expected %s", gotHex, wantHex)
	}
	if parentDir == "" {
		parentDir = os.TempDir()
	}
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return BoundUpdatePackage{}, err
	}
	privDir, err := os.MkdirTemp(parentDir, "tongtou-upd-stage-*")
	if err != nil {
		return BoundUpdatePackage{}, err
	}
	if err := os.Chmod(privDir, 0o700); err != nil {
		_ = os.RemoveAll(privDir)
		return BoundUpdatePackage{}, err
	}
	dst := filepath.Join(privDir, base)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(privDir)
		return BoundUpdatePackage{}, err
	}
	if _, err := f.Write(payload); err != nil {
		_ = f.Close()
		_ = os.RemoveAll(privDir)
		return BoundUpdatePackage{}, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.RemoveAll(privDir)
		return BoundUpdatePackage{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.RemoveAll(privDir)
		return BoundUpdatePackage{}, err
	}
	if err := os.Chmod(dst, 0o400); err != nil {
		_ = os.RemoveAll(privDir)
		return BoundUpdatePackage{}, err
	}
	return BoundUpdatePackage{
		PrivateDir:     privDir,
		ReadOnlyPath:   dst,
		ExpectedSHA256: wantHex,
		ExpectedSize:   expectedSize,
		PackageType:    strings.TrimSpace(packageType),
		Version:        strings.TrimSpace(version),
		MonotonicSeq:   monotonicSeq,
	}, nil
}

// OpenAndReverifyBoundPackage re-reads the exact local read-only file and verifies
// symlink rejection, exact byte size, and SHA-256 match (enforcing verified == installed, T-UPD-01).
func OpenAndReverifyBoundPackage(pkg BoundUpdatePackage) ([]byte, error) {
	if IsDebArtifact(pkg.PackageType, filepath.Base(pkg.ReadOnlyPath)) {
		return nil, ErrDebSystemManagedOnly
	}
	if strings.TrimSpace(pkg.ReadOnlyPath) == "" || pkg.ExpectedSize <= 0 || pkg.ExpectedSHA256 == "" {
		return nil, ErrBoundPackageTampered
	}
	lst, err := os.Lstat(pkg.ReadOnlyPath)
	if err != nil || lst.Mode()&os.ModeSymlink != 0 || !lst.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: path missing or non-regular/symlink", ErrBoundPackageTampered)
	}
	f, err := os.Open(pkg.ReadOnlyPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBoundPackageTampered, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, pkg.ExpectedSize+1))
	if err != nil || int64(len(raw)) != pkg.ExpectedSize {
		return nil, fmt.Errorf("%w: size mismatch on re-read", ErrBoundPackageTampered)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != strings.ToLower(strings.TrimSpace(pkg.ExpectedSHA256)) {
		return nil, fmt.Errorf("%w: sha256 mismatch on re-read", ErrBoundPackageTampered)
	}
	return raw, nil
}

// SwapReceipt reports exact pre-swap backup provenance and post-swap digest (F5-06).
type SwapReceipt struct {
	PrevPath        string
	HadPriorTarget  bool
	PrevSHA256      string
	InstalledSHA256 string
}

// AtomicSwapWithPrevAndVerify enforces T-UPD-01 byte-bound CLI replacement:
// re-verifies the bound read-only file, extracts binary bytes, smoke-tests before swap,
// preserves previous executable at targetPath+".prev", and atomically swaps into place.
func AtomicSwapWithPrevAndVerify(targetPath string, pkg BoundUpdatePackage, extractFn func([]byte) ([]byte, error), smokeVerifyFn func(stagedBinPath string) error) (SwapReceipt, error) {
	raw, err := OpenAndReverifyBoundPackage(pkg)
	if err != nil {
		return SwapReceipt{}, err
	}
	binBytes := raw
	if extractFn != nil {
		binBytes, err = extractFn(raw)
		if err != nil {
			return SwapReceipt{}, err
		}
	}
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".tongtou-bound-swap-*")
	if err != nil {
		return SwapReceipt{}, err
	}
	tmpPath := tmp.Name()
	cleanupTmp := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(binBytes); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return SwapReceipt{}, err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return SwapReceipt{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return SwapReceipt{}, err
	}
	if err := tmp.Close(); err != nil {
		cleanupTmp()
		return SwapReceipt{}, err
	}
	if smokeVerifyFn != nil {
		if err := smokeVerifyFn(tmpPath); err != nil {
			cleanupTmp()
			return SwapReceipt{}, err
		}
	}

	prevPath := targetPath + ".prev"
	prevSHAFile := prevPath + ".sha256"
	rcpt := SwapReceipt{PrevPath: prevPath}
	if _, serr := os.Stat(targetPath); serr == nil {
		rcpt.HadPriorTarget = true
		orig, rerr := os.ReadFile(targetPath)
		if rerr != nil {
			cleanupTmp()
			return SwapReceipt{}, fmt.Errorf("failed to read existing binary for backup before swap: %w", rerr)
		}
		if werr := writeAtomicFile(prevPath, orig, 0o755); werr != nil {
			cleanupTmp()
			return SwapReceipt{}, werr
		}
		origSum := sha256.Sum256(orig)
		rcpt.PrevSHA256 = hex.EncodeToString(origSum[:])
		if werr := writeAtomicFile(prevSHAFile, []byte(rcpt.PrevSHA256+"\n"), 0o600); werr != nil {
			cleanupTmp()
			return SwapReceipt{}, werr
		}
	} else if !os.IsNotExist(serr) {
		cleanupTmp()
		return SwapReceipt{}, fmt.Errorf("failed to stat target binary before swap: %w", serr)
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(targetPath + ".old")
		if rcpt.HadPriorTarget {
			if rerr := os.Rename(targetPath, targetPath+".old"); rerr != nil {
				cleanupTmp()
				return rcpt, rerr
			}
		}
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		cleanupTmp()
		if runtime.GOOS == "windows" && rcpt.HadPriorTarget {
			if restErr := os.Rename(targetPath+".old", targetPath); restErr != nil {
				return rcpt, fmt.Errorf("swap rename failed (%w) AND restore rename failed (%v)", err, restErr)
			}
		}
		return rcpt, err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(targetPath + ".old")
	}
	// Post-swap integrity verification: installed file SHA-256 must match exact staged binary bytes (§4.7).
	installed, rerr := os.ReadFile(targetPath)
	wantSum := sha256.Sum256(binBytes)
	gotSum := sha256.Sum256(installed)
	rcpt.InstalledSHA256 = hex.EncodeToString(wantSum[:])
	if rerr != nil || gotSum != wantSum {
		if !rcpt.HadPriorTarget {
			return rcpt, fmt.Errorf("%w: installed binary sha256 mismatch after swap (no prior binary existed to restore)", ErrBoundPackageTampered)
		}
		if rbErr := RollbackToLocalPrev(targetPath, rcpt.PrevSHA256); rbErr != nil {
			return rcpt, fmt.Errorf("%w: installed binary sha256 mismatch after swap AND rollback failed (%v)", ErrBoundPackageTampered, rbErr)
		}
		return rcpt, fmt.Errorf("%w: installed binary sha256 mismatch after swap (previous backup restored)", ErrBoundPackageTampered)
	}
	return rcpt, nil
}

// RollbackToLocalPrev restores targetPath strictly from the local .prev backup
// verified against expectedPrevSHA256 or the pinned .prev.sha256 sidecar (never fetches over network).
func RollbackToLocalPrev(targetPath, expectedPrevSHA256 string) error {
	prevPath := targetPath + ".prev"
	lst, err := os.Lstat(prevPath)
	if err != nil || lst.Mode()&os.ModeSymlink != 0 || !lst.Mode().IsRegular() {
		return ErrUpdateRollbackUnavailable
	}
	raw, err := os.ReadFile(prevPath)
	if err != nil || len(raw) == 0 {
		return ErrUpdateRollbackUnavailable
	}
	want := strings.ToLower(strings.TrimSpace(expectedPrevSHA256))
	if want == "" {
		pinned, perr := os.ReadFile(prevPath + ".sha256")
		if perr != nil {
			return fmt.Errorf("%w: missing pinned .prev.sha256 digest", ErrUpdateRollbackUnavailable)
		}
		want = strings.ToLower(strings.TrimSpace(string(pinned)))
	}
	if len(want) != 64 {
		return fmt.Errorf("%w: invalid pinned .prev sha256", ErrBoundPackageTampered)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != want {
		return fmt.Errorf("%w: .prev sha256 mismatch", ErrBoundPackageTampered)
	}
	return writeAtomicFile(targetPath, raw, 0o755)
}

func writeAtomicFile(dst string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tongtou-atomic-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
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
	if runtime.GOOS == "windows" {
		_ = os.Remove(dst + ".old")
		if _, serr := os.Stat(dst); serr == nil {
			if rerr := os.Rename(dst, dst+".old"); rerr != nil {
				_ = os.Remove(tmpPath)
				return rerr
			}
		}
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		if runtime.GOOS == "windows" {
			_ = os.Rename(dst+".old", dst)
		}
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(dst + ".old")
	}
	return nil
}

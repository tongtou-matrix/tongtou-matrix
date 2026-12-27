package transcript

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// Frozen §6.2 bounded workspace drift scan ceilings.
	DefaultDriftMaxDuration = 2 * time.Second
	DefaultDriftMaxFiles    = 1000
	DefaultDriftMaxBytes    = 64 * 1024 * 1024 // 64 MiB
)

// DriftScanBudget configures bounded scan limits (clamped strictly to §6.2 caps).
type DriftScanBudget struct {
	MaxDuration time.Duration
	MaxFiles    int
	MaxBytes    int64
}

// normalizeBudget clamps positive overrides so bounded scans can NEVER exceed
// the frozen 2s / 1000 files / 64 MiB §6.2 ceilings (F2-04).
func normalizeBudget(b DriftScanBudget) DriftScanBudget {
	if b.MaxDuration <= 0 || b.MaxDuration > DefaultDriftMaxDuration {
		b.MaxDuration = DefaultDriftMaxDuration
	}
	if b.MaxFiles <= 0 || b.MaxFiles > DefaultDriftMaxFiles {
		b.MaxFiles = DefaultDriftMaxFiles
	}
	if b.MaxBytes <= 0 || b.MaxBytes > DefaultDriftMaxBytes {
		b.MaxBytes = DefaultDriftMaxBytes
	}
	return b
}

// DriftScanResult reports the bounded or unbounded workspace fingerprint scan.
type DriftScanResult struct {
	Fingerprint    string
	FilesScanned   int
	BytesScanned   int64
	BudgetExceeded bool
	ExceededReason string
	ScannedPaths   map[string]bool
	Duration       time.Duration
}

// UnscannedRangeReport is the strictly read-only §6.4 ③ diagnostic beyond cutoff.
type UnscannedRangeReport struct {
	UnscannedDirs  []string `json:"unscanned_dirs"`
	UnscannedFiles int      `json:"unscanned_files"`
}

func hasUnsafeEntrySep(name string) bool {
	if strings.ContainsRune(name, '/') {
		return true
	}
	return os.PathSeparator == '\\' && strings.ContainsRune(name, '\\')
}
func openPinnedWorkspaceRoot(root string) (*os.Root, error) {
	before, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("workspace root must be a real directory")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	opened, err := r.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		_ = r.Close()
		return nil, errors.New("workspace root identity changed before confinement")
	}
	return r, nil
}

// ScanWorkspaceBounded hashes regular workspace files strictly inside a pinned
// os.Root within the clamped §6.2 2s / 1000 files / 64 MiB budget (F2-04 / F2-05).
func ScanWorkspaceBounded(root string, budget DriftScanBudget) (DriftScanResult, error) {
	budget = normalizeBudget(budget)
	return scanWorkspace(context.Background(), root, budget, true, nil)
}

// ScanWorkspaceFullCancelable executes the §6.4 ① user-selected unbounded
// foreground rescan inside a pinned os.Root with cancellation & progress.
func ScanWorkspaceFullCancelable(ctx context.Context, root string, onProgress func(files int, bytes int64)) (DriftScanResult, error) {
	return scanWorkspace(ctx, root, DriftScanBudget{}, false, onProgress)
}

func scanWorkspace(ctx context.Context, root string, budget DriftScanBudget, bounded bool, onProgress func(int, int64)) (DriftScanResult, error) {
	pinned, err := openPinnedWorkspaceRoot(root)
	if err != nil {
		return DriftScanResult{}, err
	}
	defer pinned.Close()

	start := time.Now()
	var res DriftScanResult
	res.ScannedPaths = make(map[string]bool)

	checkLimits := func() (canceled bool, exceeded bool) {
		if ctx != nil && ctx.Err() != nil {
			return true, false
		}
		if bounded && time.Since(start) > budget.MaxDuration {
			res.BudgetExceeded = true
			res.ExceededReason = "duration_budget_exceeded"
			return false, true
		}
		return false, false
	}

	var relPaths []string
	errStop := errors.New("stop scan")

	var walkDir func(rel string) error
	walkDir = func(rel string) error {
		if c, e := checkLimits(); c {
			return ctx.Err()
		} else if e {
			return errStop
		}
		f, err := pinned.Open(rel)
		if err != nil {
			return err
		}
		ents, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		for _, ent := range ents {
			if c, e := checkLimits(); c {
				return ctx.Err()
			} else if e {
				return errStop
			}
			name := ent.Name()
			if name == "." || name == ".." || hasUnsafeEntrySep(name) {
				continue
			}
			child := name
			if rel != "." {
				child = rel + "/" + name
			}
			info, lErr := pinned.Lstat(child)
			if lErr != nil {
				return lErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if bounded && len(relPaths)+1 > budget.MaxFiles {
					res.BudgetExceeded = true
					res.ExceededReason = "file_count_budget_exceeded"
					return errStop
				}
				relPaths = append(relPaths, child)
				continue
			}
			if info.IsDir() {
				if name == ".git" {
					continue
				}
				if err := walkDir(child); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if bounded && len(relPaths)+1 > budget.MaxFiles {
				res.BudgetExceeded = true
				res.ExceededReason = "file_count_budget_exceeded"
				return errStop
			}
			relPaths = append(relPaths, child)
		}
		return nil
	}

	if err := walkDir("."); err != nil && !errors.Is(err, errStop) {
		return res, err
	}
	if res.BudgetExceeded {
		res.Duration = time.Since(start)
		return res, nil
	}

	sort.Strings(relPaths)
	h := sha256.New()
	buf := make([]byte, 32*1024)

	for _, rel := range relPaths {
		if c, e := checkLimits(); c {
			return res, ctx.Err()
		} else if e {
			res.Duration = time.Since(start)
			return res, nil
		}
		info, lErr := pinned.Lstat(rel)
		if lErr != nil {
			return res, lErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// F2-05 / Grok B3: hash confined symlink target text via os.Root.Readlink
			// without following the symlink so retargeting always triggers drift!
			target, lErr := pinned.Readlink(rel)
			if lErr != nil {
				return res, lErr
			}
			h.Write([]byte("L:"))
			h.Write([]byte(rel))
			h.Write([]byte{0})
			h.Write([]byte(target))
			h.Write([]byte{0})
			res.FilesScanned++
			res.ScannedPaths[rel] = true
			if onProgress != nil {
				onProgress(res.FilesScanned, res.BytesScanned)
			}
			if c, e := checkLimits(); c {
				return res, ctx.Err()
			} else if e {
				res.Duration = time.Since(start)
				return res, nil
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if bounded && res.BytesScanned+info.Size() > budget.MaxBytes {
			res.BudgetExceeded = true
			res.ExceededReason = "byte_budget_exceeded"
			res.Duration = time.Since(start)
			return res, nil
		}
		// Strictly confined open through pinned os.Root (F2-05).
		f, oErr := pinned.Open(rel)
		if oErr != nil {
			return res, oErr
		}
		h.Write([]byte("F:"))
		h.Write([]byte(rel))
		h.Write([]byte{0})
		for {
			if c, e := checkLimits(); c {
				_ = f.Close()
				return res, ctx.Err()
			} else if e {
				_ = f.Close()
				res.Duration = time.Since(start)
				return res, nil
			}
			n, rErr := f.Read(buf)
			if n > 0 {
				res.BytesScanned += int64(n)
				if bounded && res.BytesScanned > budget.MaxBytes {
					_ = f.Close()
					res.BudgetExceeded = true
					res.ExceededReason = "byte_budget_exceeded"
					res.Duration = time.Since(start)
					return res, nil
				}
				h.Write(buf[:n])
			}
			if errors.Is(rErr, io.EOF) {
				break
			}
			if rErr != nil {
				_ = f.Close()
				return res, rErr
			}
		}
		_ = f.Close()
		h.Write([]byte{0})
		res.FilesScanned++
		res.ScannedPaths[rel] = true
		if onProgress != nil {
			onProgress(res.FilesScanned, res.BytesScanned)
		}
		// Recheck cancellation/deadline immediately after progress callback (F2-04).
		if c, e := checkLimits(); c {
			return res, ctx.Err()
		} else if e {
			res.Duration = time.Since(start)
			return res, nil
		}
	}

	// Final check before publishing complete fingerprint (F2-04).
	if c, e := checkLimits(); c {
		return res, ctx.Err()
	} else if e {
		res.Duration = time.Since(start)
		return res, nil
	}
	res.Fingerprint = hex.EncodeToString(h.Sum(nil))
	res.Duration = time.Since(start)
	return res, nil
}

// InspectUnscannedRange lists directories and file counts beyond the bounded
// scan cutoff strictly inside a pinned os.Root without reading file contents (§6.4 ③ / F2-05).
func InspectUnscannedRange(root string, scanned map[string]bool) (UnscannedRangeReport, error) {
	pinned, err := openPinnedWorkspaceRoot(root)
	if err != nil {
		return UnscannedRangeReport{}, err
	}
	defer pinned.Close()

	dirSet := make(map[string]bool)
	var count int
	var walk func(rel string) error
	walk = func(rel string) error {
		f, err := pinned.Open(rel)
		if err != nil {
			return err
		}
		ents, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, ent := range ents {
			name := ent.Name()
			if name == "." || name == ".." || hasUnsafeEntrySep(name) {
				continue
			}
			child := name
			if rel != "." {
				child = rel + "/" + name
			}
			info, lErr := pinned.Lstat(child)
			if lErr != nil {
				return lErr
			}
			if info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
				if name == ".git" {
					continue
				}
				if err := walk(child); err != nil {
					return err
				}
				continue
			}
			if scanned != nil && scanned[child] {
				continue
			}
			count++
			dirSet[filepath.ToSlash(filepath.Dir(child))] = true
		}
		return nil
	}
	if err := walk("."); err != nil {
		return UnscannedRangeReport{}, err
	}
	dirs := make([]string, 0, len(dirSet))
	for d := range dirSet {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return UnscannedRangeReport{UnscannedDirs: dirs, UnscannedFiles: count}, nil
}

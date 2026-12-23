package transcript

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	// Frozen §6.2 bounded workspace drift scan limits.
	DefaultDriftMaxDuration = 2 * time.Second
	DefaultDriftMaxFiles    = 1000
	DefaultDriftMaxBytes    = 64 * 1024 * 1024 // 64 MiB
)

// DriftScanBudget configures the §6.2 bounded scan limits.
type DriftScanBudget struct {
	MaxDuration time.Duration
	MaxFiles    int
	MaxBytes    int64
}

func normalizeBudget(b DriftScanBudget) DriftScanBudget {
	if b.MaxDuration <= 0 {
		b.MaxDuration = DefaultDriftMaxDuration
	}
	if b.MaxFiles <= 0 {
		b.MaxFiles = DefaultDriftMaxFiles
	}
	if b.MaxBytes <= 0 {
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

// ScanWorkspaceBounded hashes regular workspace files (skipping .git and never
// following symlinks into external dirs) within the §6.2 2s / 1000 files / 64 MiB
// budget. Exceeding any bound returns BudgetExceeded=true (-> drift_unverified).
func ScanWorkspaceBounded(root string, budget DriftScanBudget) (DriftScanResult, error) {
	budget = normalizeBudget(budget)
	return scanWorkspace(context.Background(), root, budget, true, nil)
}

// ScanWorkspaceFullCancelable executes the §6.4 ① user-selected unbounded
// foreground rescan with progress callback and context cancellation.
func ScanWorkspaceFullCancelable(ctx context.Context, root string, onProgress func(files int, bytes int64)) (DriftScanResult, error) {
	return scanWorkspace(ctx, root, DriftScanBudget{}, false, onProgress)
}

func scanWorkspace(ctx context.Context, root string, budget DriftScanBudget, bounded bool, onProgress func(int, int64)) (DriftScanResult, error) {
	st, err := os.Lstat(root)
	if err != nil {
		return DriftScanResult{}, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return DriftScanResult{}, errors.New("workspace root must be a real directory")
	}
	start := time.Now()
	var res DriftScanResult
	res.ScannedPaths = make(map[string]bool)

	type entry struct {
		rel     string
		symlink bool
	}
	var entries []entry
	errStopBudget := errors.New("drift budget exceeded")

	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if bounded && time.Since(start) > budget.MaxDuration {
			res.BudgetExceeded = true
			res.ExceededReason = "duration_budget_exceeded"
			return errStopBudget
		}
		if p == root {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		slash := filepath.ToSlash(rel)
		if bounded && len(entries)+1 > budget.MaxFiles {
			res.BudgetExceeded = true
			res.ExceededReason = "file_count_budget_exceeded"
			return errStopBudget
		}
		entries = append(entries, entry{rel: slash, symlink: d.Type()&os.ModeSymlink != 0})
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errStopBudget) {
		return res, walkErr
	}
	if res.BudgetExceeded {
		res.Duration = time.Since(start)
		return res, nil
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	h := sha256.New()
	buf := make([]byte, 32*1024)

	for _, ent := range entries {
		if ctx != nil && ctx.Err() != nil {
			return res, ctx.Err()
		}
		if bounded && time.Since(start) > budget.MaxDuration {
			res.BudgetExceeded = true
			res.ExceededReason = "duration_budget_exceeded"
			res.Duration = time.Since(start)
			return res, nil
		}
		full := filepath.Join(root, filepath.FromSlash(ent.rel))
		info, sErr := os.Lstat(full)
		if sErr != nil {
			return res, sErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, lErr := os.Readlink(full)
			if lErr != nil {
				return res, lErr
			}
			h.Write([]byte("L:"))
			h.Write([]byte(ent.rel))
			h.Write([]byte{0})
			h.Write([]byte(target))
			h.Write([]byte{0})
			res.FilesScanned++
			res.ScannedPaths[ent.rel] = true
			if onProgress != nil {
				onProgress(res.FilesScanned, res.BytesScanned)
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
		f, oErr := os.Open(full)
		if oErr != nil {
			return res, oErr
		}
		h.Write([]byte("F:"))
		h.Write([]byte(ent.rel))
		h.Write([]byte{0})
		for {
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
		res.ScannedPaths[ent.rel] = true
		if onProgress != nil {
			onProgress(res.FilesScanned, res.BytesScanned)
		}
	}

	res.Fingerprint = hex.EncodeToString(h.Sum(nil))
	res.Duration = time.Since(start)
	return res, nil
}

// InspectUnscannedRange lists directories and file counts beyond the bounded
// scan cutoff strictly read-only without reading file contents (§6.4 ③).
func InspectUnscannedRange(root string, scanned map[string]bool) (UnscannedRangeReport, error) {
	st, err := os.Lstat(root)
	if err != nil {
		return UnscannedRangeReport{}, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return UnscannedRangeReport{}, errors.New("workspace root must be a real directory")
	}
	dirSet := make(map[string]bool)
	var count int
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || p == root {
			return wErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		slash := filepath.ToSlash(rel)
		if scanned != nil && scanned[slash] {
			return nil
		}
		count++
		dir := filepath.ToSlash(filepath.Dir(rel))
		dirSet[dir] = true
		return nil
	})
	if err != nil {
		return UnscannedRangeReport{}, err
	}
	dirs := make([]string, 0, len(dirSet))
	for d := range dirSet {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return UnscannedRangeReport{UnscannedDirs: dirs, UnscannedFiles: count}, nil
}

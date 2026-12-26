package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

const desktopNoProxyValue = "127.0.0.1,localhost,.internal"

// desktopManagedLoopbackKey is set only by the desktop child sanitizer.
// A matching NO_PROXY value without this key is not application-managed.
const desktopManagedLoopbackKey = "TONGTOU_DESKTOP_MANAGED_LOOPBACK"

// desktopAllowedEnvKeys is the strict §4.5 allowlist rebuilt for Go-spawned child processes.
// All ELECTRON_*, NODE_OPTIONS, NODE_DEBUG, INSPECT*, V8_*, DYLD_*, LD_* are stripped.
var desktopAllowedEnvKeys = map[string]bool{
	"HOME":         true,
	"USER":         true,
	"LOGNAME":      true,
	"LANG":         true,
	"LC_ALL":       true,
	"LC_CTYPE":     true,
	"TERM":         true,
	"TMPDIR":       true,
	"TEMP":         true,
	"TMP":          true,
	"USERPROFILE":  true,
	"HOMEDRIVE":    true,
	"HOMEPATH":     true,
	"SYSTEMROOT":   true,
	"COMSPEC":      true,
	"APPDATA":      true,
	"LOCALAPPDATA": true,
	"PROGRAMDATA":  true,
	"HTTP_PROXY":   true,
	"http_proxy":   true,
	"HTTPS_PROXY":  true,
	"https_proxy":  true,
	"ALL_PROXY":    true,
	"all_proxy":    true,
}

// SanitizeDesktopChildEnv rebuilds a clean child environment from an explicit allowlist,
// strips all Electron/Node/debugger/loader injection variables, forces both NO_PROXY and
// no_proxy (§4.7), and injects a safe trusted PATH without invoking any login shell (§4.5).
func SanitizeDesktopChildEnv(baseEnv []string, extraTrustedPathDirs []string) []string {
	out := make([]string, 0, len(desktopAllowedEnvKeys)+4)
	seen := map[string]bool{}
	var existingPath string
	pathKey := "PATH"
	if runtime.GOOS == "windows" {
		baseEnv = adapter.MergeCLIEnv(baseEnv)
	}
	for _, kv := range baseEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		k := kv[:eq]
		v := kv[eq+1:]
		upper := strings.ToUpper(k)
		if strings.HasPrefix(upper, "ELECTRON_") ||
			strings.HasPrefix(upper, "NODE_") ||
			strings.HasPrefix(upper, "V8_") ||
			strings.HasPrefix(upper, "DYLD_") ||
			strings.HasPrefix(upper, "LD_") ||
			strings.Contains(upper, "INSPECT") ||
			upper == "SSLKEYLOGFILE" {
			continue
		}
		if upper == "PATH" {
			existingPath = v
			if runtime.GOOS == "windows" {
				pathKey = k
			}
			continue
		}
		if upper == "NO_PROXY" {
			continue
		}
		if desktopAllowedEnvKeys[k] || desktopAllowedEnvKeys[upper] {
			if !seen[k] {
				out = append(out, k+"="+v)
				seen[k] = true
			}
		}
	}
	safePath := BuildSafeDesktopPATH(runtime.GOOS, existingPath, extraTrustedPathDirs)
	if safePath != "" {
		out = append(out, pathKey+"="+safePath)
	}
	out = append(out, "NO_PROXY="+desktopNoProxyValue, "no_proxy="+desktopNoProxyValue, desktopManagedLoopbackKey+"=1")
	return out
}

// BuildSafeDesktopPATH constructs PATH strictly by enumerating trusted standard system
// directories plus validated explicit user directories — NEVER executing login shells or rc files (§4.5).
func BuildSafeDesktopPATH(goos, existingPath string, explicitUserDirs []string) string {
	var candidates []string
	if goos == "darwin" {
		candidates = append(candidates,
			"/opt/homebrew/bin",
			"/opt/homebrew/sbin",
			"/usr/local/bin",
			"/usr/bin",
			"/bin",
			"/usr/sbin",
			"/sbin",
		)
	} else if goos != "windows" {
		candidates = append(candidates,
			"/usr/local/bin",
			"/usr/bin",
			"/bin",
			"/usr/sbin",
			"/sbin",
		)
	} else {
		// F6G-05: Windows uses ONLY trusted system directories + explicit approved dirs (never blind inherited PATH).
		sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		progFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
		if progFiles == "" {
			progFiles = `C:\Program Files`
		}
		candidates = append(candidates,
			filepath.Join(sysRoot, "System32"),
			sysRoot,
			filepath.Join(progFiles, "Git", "cmd"),
			filepath.Join(progFiles, "Git", "usr", "bin"),
		)
	}
	for _, d := range explicitUserDirs {
		if t := strings.TrimSpace(d); t != "" {
			candidates = append(candidates, t)
		}
	}
	seen := map[string]bool{}
	var result []string
	for _, dir := range candidates {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		st, err := os.Stat(resolved)
		if err != nil || !st.IsDir() {
			continue
		}
		if goos != "windows" && st.Mode().Perm()&0o002 != 0 {
			// Reject world-writable PATH directories fail-closed.
			continue
		}
		clean := filepath.Clean(resolved)
		if !seen[clean] {
			seen[clean] = true
			result = append(result, clean)
		}
	}
	return strings.Join(result, string(os.PathListSeparator))
}

// ResolveDesktopSubprocessBinary strictly distinguishes approved absolute paths from bare names,
// rejects both '/' and '\' separators in bare names across all platforms, and applies the SAME
// EvalSymlinks + regular-executable + approved-directory verification across ALL paths (F6G-05).
func ResolveDesktopSubprocessBinary(name, safePath string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", os.ErrNotExist
	}
	approvedDirs := canonicalApprovedDirs(safePath)
	if filepath.IsAbs(trimmed) {
		return verifyApprovedExecutable(trimmed, approvedDirs)
	}
	// Bare executable names MUST NOT contain either Unix '/' or Windows '\' separators.
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
		return "", os.ErrPermission
	}
	for _, dir := range approvedDirs {
		cands := []string{filepath.Join(dir, trimmed)}
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(trimmed), ".exe") {
			cands = append(cands, filepath.Join(dir, trimmed)+".exe")
		}
		for _, cand := range cands {
			if _, lerr := os.Lstat(cand); lerr != nil {
				continue
			}
			resolved, verr := verifyApprovedExecutable(cand, approvedDirs)
			if verr != nil {
				return "", verr
			}
			return resolved, nil
		}
	}
	return "", os.ErrNotExist
}

// verifyApprovedExecutable resolves symlinks, verifies a regular executable file,
// and confirms the final target's parent directory is inside approvedDirs (F6G-05).
func verifyApprovedExecutable(cand string, approvedDirs []string) (string, error) {
	resolved, err := filepath.EvalSymlinks(cand)
	if err != nil {
		return "", os.ErrNotExist
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() || (runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0) {
		return "", os.ErrNotExist
	}
	if !isInsideApprovedDir(filepath.Dir(resolved), approvedDirs) {
		return "", os.ErrPermission
	}
	return resolved, nil
}

func canonicalApprovedDirs(safePath string) []string {
	var dirs []string
	seen := make(map[string]bool)
	for _, raw := range filepath.SplitList(safePath) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		clean := filepath.Clean(raw)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			clean = filepath.Clean(resolved)
		}
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if !seen[key] {
			seen[key] = true
			dirs = append(dirs, clean)
		}
	}
	return dirs
}

func isInsideApprovedDir(dir string, approvedDirs []string) bool {
	clean := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = filepath.Clean(resolved)
	}
	for _, approved := range approvedDirs {
		if runtime.GOOS == "windows" {
			if strings.EqualFold(clean, approved) {
				return true
			}
		} else if clean == approved {
			return true
		}
	}
	return false
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && (k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			return v
		}
	}
	return ""
}

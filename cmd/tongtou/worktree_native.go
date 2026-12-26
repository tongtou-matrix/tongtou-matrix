package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// NativeGitDisabledDiagnostic is the fail-closed text when Git is below 2.54.0.
const NativeGitDisabledDiagnostic = "检测到 Git 版本低于 2.54.0，原生 Worktree 功能已禁用（不降级至不安全路径）"

// NativeGitUnverifiedDiagnostic is used when the version is eligible and the platform gate is still closed.
const NativeGitUnverifiedDiagnostic = "原生 Worktree 功能在当前系统尚未完成运行态验证，已禁用（不降级至不安全路径）"

const nativeGitEvidenceGap = "EG-29"

const worktreeUsage = `usage: tongtou worktree check [--git-bin PATH] [--json]
Report whether native worktree create/cleanup is enabled.
Git below 2.54.0 disables that path.
`

var nativeGitVersionRe = regexp.MustCompile(`^git version (\d+)\.(\d+)\.(\d+)(\.windows\.\d+|\.vfs\.\d+(?:\.\d+)?| \(Apple Git-[0-9]+\))?$`)

// GitVersion is a clean X.Y.Z git version. The patch number is required.
type GitVersion struct {
	Major int
	Minor int
	Patch int
	Raw   string
}

// NativeGate is the result of CheckNativeWorktreeGate.
type NativeGate struct {
	Enabled         bool
	VersionEligible bool
	FeatureEnabled  bool
	Diagnostic      string
	Version         string
	Longpaths       bool
	EvidenceGap     string
	Residuals       []string
}

// ParseGitVersion accepts only "git version X.Y.Z" plus a known vendor suffix.
// Prerelease text, a missing patch, and any other trailer are rejected.
func ParseGitVersion(line string) (GitVersion, bool) {
	line = strings.TrimSpace(line)
	m := nativeGitVersionRe.FindStringSubmatch(line)
	if m == nil {
		return GitVersion{}, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return GitVersion{}, false
	}
	return GitVersion{Major: maj, Minor: min, Patch: pat, Raw: line}, true
}

func gitVersionAtLeast(v GitVersion, major, minor, patch int) bool {
	if v.Major != major {
		return v.Major > major
	}
	if v.Minor != minor {
		return v.Minor > minor
	}
	return v.Patch >= patch
}

// managedWorktreeGitPrefix is the argv prefix for managed native git.
// Windows passes -c core.longpaths=true. Other systems pass none.
func managedWorktreeGitPrefix(goos string) []string {
	if goos == "windows" {
		return []string{"-c", "core.longpaths=true"}
	}
	return nil
}

func nativeGitEnv() []string {
	return append(os.Environ(),
		"LC_ALL=C",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
	)
}

// Both write paths require runtime evidence for the platform (EG-29).
// The native path additionally requires Git >= 2.54.0. The Web path
// has its own pinned checkout and privilege checks.
var worktreePlatform = runtime.GOOS

func checkWorktreeWriteCapability(goos string) bool {
	return goos == "darwin" || goos == "linux"
}

func nativeFeatureEnabled(goos string, verOK bool) bool {
	return verOK && checkWorktreeWriteCapability(goos)
}

// CheckNativeWorktreeGate runs "<git> version" and fail-closes below 2.54.0.
// It does not consult the studio worktree allowlist.
func CheckNativeWorktreeGate(gitBin string) (NativeGate, error) {
	gitBin = strings.TrimSpace(gitBin)
	if gitBin == "" || strings.ContainsRune(gitBin, 0) {
		return disabledNativeGate(""), errors.New(NativeGitDisabledDiagnostic)
	}
	stdout, stderr, app, con, err := RunManagedCommand(gitBin, []string{"version"}, TreeOptions{Env: nativeGitEnv()})
	raw := strings.TrimSpace(stdout)
	if raw == "" {
		raw = strings.TrimSpace(stderr)
	}
	residuals := reportResiduals(app, con)
	gate, gerr := evalNativeGitGate(raw, residuals, err)
	if gerr == nil && gate.Enabled && app.Diagnostic != "" {
		gate.Diagnostic = app.Diagnostic
	}
	return gate, gerr
}

func evalNativeGitGate(raw string, residuals []string, runErr error) (NativeGate, error) {
	ver, ok := ParseGitVersion(raw)
	eligible := ok && gitVersionAtLeast(ver, 2, 54, 0)
	if runErr != nil || !eligible {
		gate := disabledNativeGate(raw)
		gate.VersionEligible = eligible
		gate.Enabled = false
		gate.FeatureEnabled = false
		gate.Residuals = residuals
		if eligible {
			gate.Diagnostic = NativeGitUnverifiedDiagnostic
		}
		return gate, runErr
	}
	enabled := nativeFeatureEnabled(worktreePlatform, eligible)
	gate := NativeGate{
		Enabled:         enabled,
		VersionEligible: true,
		FeatureEnabled:  enabled,
		Version:         raw,
		Longpaths:       worktreePlatform == "windows",
		Residuals:       residuals,
	}
	if !enabled {
		gate.Diagnostic = NativeGitUnverifiedDiagnostic
		gate.EvidenceGap = nativeGitEvidenceGap
	}
	return gate, nil
}

func checkDefaultGitGate() (NativeGate, error) {
	wd, err := os.Getwd()
	if err != nil {
		wd = os.TempDir()
	}
	if resolved, rerr := filepath.EvalSymlinks(wd); rerr == nil && resolved != "" {
		wd = resolved
	} else if resolved, rerr := filepath.EvalSymlinks(os.TempDir()); rerr == nil && resolved != "" {
		wd = resolved
	}
	out, runErr := gitOneShot(context.Background(), wd, nil, "version")
	return evalNativeGitGate(strings.TrimSpace(string(out)), nil, runErr)
}

func disabledNativeGate(raw string) NativeGate {
	return NativeGate{Enabled: false, Diagnostic: NativeGitDisabledDiagnostic, Version: raw}
}

func nativeGateOrDisabled(gitBin string) error {
	gate, err := CheckNativeWorktreeGate(gitBin)
	if err != nil || !gate.Enabled {
		if gate.Diagnostic != "" {
			return errors.New(gate.Diagnostic)
		}
		return errors.New(NativeGitDisabledDiagnostic)
	}
	return nil
}

// NativeWorktreeAdd creates a worktree only when the Git gate is open.
func NativeWorktreeAdd(gitBin, repo, target string) error {
	if err := requireAbsPath(repo); err != nil {
		return err
	}
	if err := requireAbsPath(target); err != nil {
		return err
	}
	if err := nativeGateOrDisabled(gitBin); err != nil {
		return err
	}
	return runNativeGit(gitBin, repo, "worktree", "add", target)
}

// NativeWorktreeCleanup unlinks reparse points inside the target, deletes the
// remaining real entries through os.Root, then prunes stale registrations.
// A closed gate leaves the directory untouched.
func NativeWorktreeCleanup(gitBin, repo, target string) error {
	if err := requireAbsPath(target); err != nil {
		return err
	}
	if repo != "" {
		if err := requireAbsPath(repo); err != nil {
			return err
		}
	}
	if err := nativeGateOrDisabled(gitBin); err != nil {
		return err
	}
	if err := cleanupManagedWorktree(repo, target); err != nil {
		return err
	}
	if repo == "" {
		return nil
	}
	return runNativeGit(gitBin, repo, "worktree", "prune")
}

func runNativeGit(gitBin, dir string, args ...string) error {
	if err := nativeArgvAllowed(args); err != nil {
		return err
	}
	argv := append(managedWorktreeGitPrefix(runtime.GOOS), args...)
	stdout, stderr, app, con, err := RunManagedCommand(gitBin, argv, TreeOptions{Dir: dir, Env: nativeGitEnv()})
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(stdout + "\n" + stderr)
	if extra := managedFailureText(app, con); extra != "" {
		if msg == "" {
			msg = extra
		} else {
			msg = msg + "\n" + extra
		}
	}
	if msg == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, msg)
}

func nativeArgvAllowed(args []string) error {
	if len(args) == 1 && args[0] == "version" {
		return nil
	}
	if len(args) >= 2 && args[0] == "worktree" && (args[1] == "add" || args[1] == "prune") {
		for _, tok := range args[2:] {
			if err := validateNativeToken(tok); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("operation disabled")
}

func validateNativeToken(tok string) error {
	if tok == "" || strings.ContainsRune(tok, 0) || strings.HasPrefix(tok, "-") {
		return errors.New("operation disabled")
	}
	return nil
}

func requireAbsPath(p string) error {
	if err := validateNativeToken(p); err != nil {
		return err
	}
	if !filepath.IsAbs(p) {
		return errors.New("operation disabled")
	}
	return nil
}

func runWorktreeCmd(args []string) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		fmt.Fprint(os.Stdout, worktreeUsage)
		return nil
	}
	if args[0] != "check" {
		return errors.New("usage: tongtou worktree check [--git-bin PATH] [--json]")
	}
	fs := flag.NewFlagSet("worktree", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	gitBin := fs.String("git-bin", "", "git executable")
	asJSON := fs.Bool("json", false, "json")
	if err := fs.Parse(args[1:]); err != nil {
		return errors.New("usage: tongtou worktree check [--git-bin PATH] [--json]")
	}
	if len(fs.Args()) != 0 {
		return errors.New("usage: tongtou worktree check [--git-bin PATH] [--json]")
	}
	bin := strings.TrimSpace(*gitBin)
	var gate NativeGate
	var err error
	if bin == "" {
		gate, err = checkDefaultGitGate()
	} else {
		gate, err = CheckNativeWorktreeGate(bin)
	}
	if *asJSON {
		payload := struct {
			Enabled         bool     `json:"enabled"`
			Diagnostic      string   `json:"diagnostic"`
			Version         string   `json:"version"`
			Longpaths       bool     `json:"longpaths"`
			VersionEligible bool     `json:"versionEligible"`
			FeatureEnabled  bool     `json:"featureEnabled"`
			EvidenceGap     string   `json:"evidenceGap"`
			Residuals       []string `json:"residuals"`
		}{
			gate.Enabled, gate.Diagnostic, gate.Version, gate.Longpaths,
			gate.VersionEligible, gate.FeatureEnabled, gate.EvidenceGap, gate.Residuals,
		}
		if jerr := json.NewEncoder(os.Stdout).Encode(payload); jerr != nil {
			return jerr
		}
	}
	if err != nil || !gate.Enabled {
		msg := gate.Diagnostic
		if msg == "" {
			msg = NativeGitDisabledDiagnostic
		}
		return errors.New(msg)
	}
	if !*asJSON {
		fmt.Fprintf(os.Stdout, "native worktree enabled (%s)\n", gate.Version)
	}
	return nil
}

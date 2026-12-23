package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// NativeGitDisabledDiagnostic is the fail-closed text when Git is below 2.54.0.
const NativeGitDisabledDiagnostic = "检测到 Git 版本低于 2.54.0，原生 Worktree 功能已禁用（不降级至不安全路径）"

const worktreeUsage = `usage: tongtou worktree check [--git-bin PATH] [--json]
Report whether native worktree create/cleanup is enabled.
Git below 2.54.0 disables that path.
`

var nativeGitVersionRe = regexp.MustCompile(`git version (\d+)\.(\d+)(?:\.(\d+))?`)

// GitVersion is the numeric prefix of a git version line.
type GitVersion struct {
	Major int
	Minor int
	Patch int
	Raw   string
}

// NativeGate is the result of CheckNativeWorktreeGate.
type NativeGate struct {
	Enabled    bool
	Diagnostic string
	Version    string
	Longpaths  bool
}

// ParseGitVersion reads "git version 2.54.0", "2.54.0.windows.1", and "2.54.1 (Apple Git-...)".
// A missing patch number is zero.
func ParseGitVersion(line string) (GitVersion, bool) {
	m := nativeGitVersionRe.FindStringSubmatch(line)
	if m == nil {
		return GitVersion{}, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return GitVersion{}, false
	}
	patch := 0
	if m[3] != "" {
		var err error
		patch, err = strconv.Atoi(m[3])
		if err != nil {
			return GitVersion{}, false
		}
	}
	return GitVersion{Major: maj, Minor: min, Patch: patch, Raw: strings.TrimSpace(line)}, true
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

// CheckNativeWorktreeGate runs "<git> version" and fail-closes below 2.54.0.
// It does not consult the studio worktree allowlist.
func CheckNativeWorktreeGate(gitBin string) (NativeGate, error) {
	gitBin = strings.TrimSpace(gitBin)
	if gitBin == "" || strings.ContainsRune(gitBin, 0) {
		return disabledNativeGate(""), errors.New(NativeGitDisabledDiagnostic)
	}
	cmd := exec.CommandContext(context.Background(), gitBin, "version")
	cmd.Env = nativeGitEnv()
	configureSubprocessGroup(cmd)
	out, err := cmd.Output()
	raw := strings.TrimSpace(string(out))
	if err != nil {
		return disabledNativeGate(raw), err
	}
	ver, ok := ParseGitVersion(raw)
	if !ok || !gitVersionAtLeast(ver, 2, 54, 0) {
		return disabledNativeGate(raw), nil
	}
	return NativeGate{
		Enabled:   true,
		Version:   raw,
		Longpaths: runtime.GOOS == "windows",
	}, nil
}

func disabledNativeGate(raw string) NativeGate {
	return NativeGate{Enabled: false, Diagnostic: NativeGitDisabledDiagnostic, Version: raw}
}

func nativeGateOrDisabled(gitBin string) error {
	gate, err := CheckNativeWorktreeGate(gitBin)
	if err != nil || !gate.Enabled {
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
	if _, err := SafeUnlinkWorktreeReparsePoints(target); err != nil {
		return err
	}
	if err := deleteRemainingInsideRoot(target); err != nil {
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
	cmd := exec.CommandContext(context.Background(), gitBin, argv...)
	cmd.Dir = dir
	cmd.Env = nativeGitEnv()
	configureSubprocessGroup(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return err
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	return nil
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

// SafeUnlinkWorktreeReparsePoints deletes symlink and reparse nodes inside rootDir.
// It stats with Lstat and does not descend into a link.
func SafeUnlinkWorktreeReparsePoints(rootDir string) ([]string, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var unlinked []string
	var walk func(rel string) error
	walk = func(rel string) error {
		f, err := root.Open(rel)
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			return err
		}
		for _, ent := range entries {
			name := ent.Name()
			if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
				continue
			}
			child := name
			if rel != "." && rel != "" {
				child = rel + "/" + name
			}
			info, err := root.Lstat(child)
			if err != nil {
				return err
			}
			if isLinkNode(info) {
				if err := root.Remove(child); err != nil {
					return err
				}
				unlinked = append(unlinked, child)
				continue
			}
			if info.IsDir() {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return unlinked, err
	}
	return unlinked, nil
}

func isLinkNode(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	return isReparsePoint(info)
}

func deleteRemainingInsideRoot(rootDir string) error {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	f, err := root.Open(".")
	if err != nil {
		root.Close()
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		root.Close()
		return err
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		if err := root.RemoveAll(name); err != nil {
			root.Close()
			return err
		}
	}
	if err := root.Close(); err != nil {
		return err
	}
	return os.Remove(rootDir)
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
	if bin == "" {
		bin = "git"
	}
	gate, err := CheckNativeWorktreeGate(bin)
	if *asJSON {
		payload := struct {
			Enabled    bool   `json:"enabled"`
			Diagnostic string `json:"diagnostic"`
			Version    string `json:"version"`
			Longpaths  bool   `json:"longpaths"`
		}{gate.Enabled, gate.Diagnostic, gate.Version, gate.Longpaths}
		if jerr := json.NewEncoder(os.Stdout).Encode(payload); jerr != nil {
			return jerr
		}
	}
	if err != nil || !gate.Enabled {
		return errors.New(NativeGitDisabledDiagnostic)
	}
	if !*asJSON {
		fmt.Fprintf(os.Stdout, "native worktree enabled (%s)\n", gate.Version)
	}
	return nil
}

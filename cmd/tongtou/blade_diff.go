package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var (
	bladeGitRunner = func(ctx context.Context, dir string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}
	strictBladeVerdictLineRe  = regexp.MustCompile("(?i)^\\s*(?:\\*{0,2}|_{0,2}|`?)verdict(?:\\*{0,2}|_{0,2}|`?)\\s*[:=](?:\\*{0,2}|_{0,2}|`?)\\s*(?:\\*{0,2}|_{0,2}|`?)(ACCEPT|CONTEST)(?:\\*{0,2}|_{0,2}|`?)\\s*$")
	strictBladeBlockersLineRe = regexp.MustCompile("(?i)^\\s*(?:\\*{0,2}|_{0,2}|`?)blockers(?:\\*{0,2}|_{0,2}|`?)\\s*[:=](?:\\*{0,2}|_{0,2}|`?)\\s*(?:\\*{0,2}|_{0,2}|`?)([0-9]+)(?:\\*{0,2}|_{0,2}|`?)\\s*$")
)

type bladeDiffMaterial struct {
	Text, Coverage              string
	IncludedFiles, OmittedFiles []string
	DiffTruncated               bool
}

func truncateBladeUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(s) > 0
	}
	if len(s) <= maxBytes {
		return s, false
	}
	cut := 0
	for i, r := range s {
		if sz := utf8.RuneLen(r); i+sz > maxBytes {
			break
		} else {
			cut = i + sz
		}
	}
	return s[:cut], true
}

func hasParentTraversalSegment(rel string) bool {
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// readRawWorkspaceFile reads a workspace-relative path verbatim without TrimSpace corruption
// (preserving leading/trailing spaces in raw Git -z paths) while enforcing boundary & binary checks.
func readRawWorkspaceFile(workDir, stateDir, rel string, maxBytes int) (string, error) {
	if workDir == "" {
		return "", errors.New("no workspace bound")
	}
	if maxBytes <= 0 || maxBytes > 48<<10 {
		maxBytes = 48 << 10
	}
	if rel == "" || strings.IndexByte(rel, 0) >= 0 || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") || filepath.IsAbs(rel) || hasParentTraversalSegment(rel) {
		return "", errors.New("forbidden file path")
	}
	if isSensitiveFileName(rel) || isSensitiveFileName(strings.TrimSpace(rel)) {
		return "", errors.New("forbidden file path")
	}
	rootReal, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return "", errors.New("workspace unavailable")
	}
	target := filepath.Join(rootReal, filepath.FromSlash(rel))
	info, err := os.Lstat(target)
	if err != nil {
		return "", errors.New("omitted file unreadable")
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("not a regular file")
	}
	if info.Size() > int64(maxBytes) {
		return "", errors.New("file exceeds context limit")
	}
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil || !withinDir(targetReal, rootReal) || (stateDir != "" && withinDir(targetReal, stateDir)) {
		return "", errors.New("file escapes workspace boundary")
	}
	if realRel, rerr := filepath.Rel(rootReal, targetReal); rerr != nil || isSensitiveFileName(realRel) || isSensitiveFileName(strings.TrimSpace(realRel)) {
		return "", errors.New("forbidden resolved file path")
	}
	f, err := os.Open(targetReal)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || len(raw) > maxBytes {
		return "", errors.New("file too large")
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", errors.New("binary file excluded")
	}
	return cleanWebLog(string(raw))
}

func readBladeUntrackedText(workDir, stateDir, rel string, maxBytes int) (string, string) {
	content, err := readRawWorkspaceFile(workDir, stateDir, rel, maxBytes)
	if err != nil {
		switch msg := strings.ToLower(err.Error()); {
		case strings.Contains(msg, "binary"):
			return "", "binary"
		case strings.Contains(msg, "limit") || strings.Contains(msg, "large"):
			return "", "oversized"
		case strings.Contains(msg, "forbidden") || strings.Contains(msg, "escapes"):
			return "", "sensitive"
		default:
			return "", "omitted"
		}
	}
	if len(content) > maxBytes {
		return "", "oversized"
	}
	return redact.RedactCrashText(content), ""
}

func parseGitStatusUntrackedZ(statusOut string) []string {
	entries := strings.Split(statusOut, "\x00")
	var untracked []string
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		xy := entry[:2]
		if xy == "??" && entry[2] == ' ' {
			untracked = append(untracked, entry[3:])
			continue
		}
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++
		}
	}
	return untracked
}

func parseGitNumstatZ(ns string, includedSet, omittedSet map[string]bool) {
	parts := strings.Split(ns, "\x00")
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if entry == "" {
			continue
		}
		p := strings.SplitN(entry, "\t", 3)
		if len(p) != 3 {
			continue
		}
		added, deleted, path := p[0], p[1], p[2]
		if path == "" {
			if i+2 < len(parts) {
				path = parts[i+2]
				i += 2
			} else {
				break
			}
		}
		if path == "" {
			continue
		}
		if added == "-" && deleted == "-" {
			omittedSet[path+" (binary)"] = true
		} else {
			includedSet[path] = true
		}
	}
}

func collectBladeGitDiff(ctx context.Context, dir, stateDir string, maxBytes int) (bladeDiffMaterial, error) {
	if strings.TrimSpace(dir) == "" {
		return bladeDiffMaterial{}, errors.New("no staged, unstaged, or untracked changes found for --diff: empty worktree")
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	runGitDir := func(args ...string) (string, error) { return bladeGitRunner(tctx, dir, args...) }
	if inside, err := runGitDir("rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(inside) != "true" {
		return bladeDiffMaterial{}, errors.New("no staged, unstaged, or untracked changes found for --diff: worktree is not a git repository")
	}
	topOut, err := runGitDir("rev-parse", "--show-toplevel")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to resolve git repository root: %w", err)
	}
	gitRootRaw := filepath.FromSlash(strings.TrimRight(topOut, "\r\n"))
	if gitRootRaw == "" {
		return bladeDiffMaterial{}, errors.New("failed to resolve git repository root: empty toplevel")
	}
	gitRoot, err := filepath.EvalSymlinks(filepath.Clean(gitRootRaw))
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to canonicalize git repository root: %w", err)
	}
	dirReal, err := filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil || !withinDir(dirReal, gitRoot) {
		return bladeDiffMaterial{}, errors.New("failed to align worktree directory with git repository root")
	}
	runGit := func(args ...string) (string, error) { return bladeGitRunner(tctx, gitRoot, args...) }
	staged, err := runGit("diff", "--cached", "--no-color")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to inspect staged git diff: %w", err)
	}
	unstaged, err := runGit("diff", "--no-color")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to inspect unstaged git diff: %w", err)
	}
	statusOut, err := runGit("status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to inspect git status: %w", err)
	}
	untracked := parseGitStatusUntrackedZ(statusOut)
	if strings.TrimSpace(staged) == "" && strings.TrimSpace(unstaged) == "" && len(untracked) == 0 {
		return bladeDiffMaterial{}, errors.New("no staged, unstaged, or untracked changes found for --diff")
	}
	includedSet, omittedSet := map[string]bool{}, map[string]bool{}
	for _, args := range [][]string{{"diff", "--cached", "--numstat", "-z"}, {"diff", "--numstat", "-z"}} {
		ns, nerr := runGit(args...)
		if nerr != nil {
			return bladeDiffMaterial{}, fmt.Errorf("failed to inspect git diff numstat (%s): %w", strings.Join(args, " "), nerr)
		}
		parseGitNumstatZ(ns, includedSet, omittedSet)
	}
	var b strings.Builder
	for _, sec := range [][2]string{{"# Staged changes (git diff --cached)", staged}, {"# Unstaged changes (git diff)", unstaged}} {
		if strings.TrimSpace(sec[1]) != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(sec[0] + "\n" + strings.TrimRight(redact.RedactCrashText(sec[1]), "\n") + "\n")
		}
	}
	if len(untracked) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("# Untracked files\n")
		for _, rel := range untracked {
			if text, reason := readBladeUntrackedText(gitRoot, stateDir, rel, bladeMaxUntrackedFileBytes); reason != "" {
				omittedSet[rel+" ("+reason+")"] = true
				fmt.Fprintf(&b, "?? %s [omitted: %s]\n", rel, reason)
			} else {
				includedSet[rel] = true
				fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n%s\n", rel, strings.TrimRight(text, "\n"))
			}
		}
	}
	trimmed, truncated := truncateBladeUTF8(strings.TrimRight(b.String(), "\n"), maxBytes)
	if truncated {
		trimmed += fmt.Sprintf("\n... [slim diff truncated at %d bytes; truncated=true]", maxBytes)
	}
	keys := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	mat := bladeDiffMaterial{Text: trimmed, Coverage: "full", IncludedFiles: keys(includedSet), OmittedFiles: keys(omittedSet), DiffTruncated: truncated}
	if mat.DiffTruncated || len(mat.OmittedFiles) > 0 {
		mat.Coverage = "partial"
	}
	return mat, nil
}

// parseBladeVerdict enforces strict whole-line grammar for VERDICT and BLOCKERS
// and rejects non-integer values, trailing tokens, or any extra/formatted conflicting keys.
func parseBladeVerdict(output string) (verdict string, blockers int, hasBlockers bool) {
	norm := strings.ReplaceAll(strings.ReplaceAll(output, "\r\n", "\n"), "\r", "\n")
	vKeyCount := len(anyVerdictKeyRe.FindAllStringIndex(norm, -1))
	bKeyCount := len(anyBlockersKeyRe.FindAllStringIndex(norm, -1))
	if vKeyCount > 1 || bKeyCount > 1 {
		return "CONFLICTING", 0, false
	}
	verdict = "UNPARSED"
	var validVerdictLine, validBlockersLine bool
	for _, ln := range strings.Split(norm, "\n") {
		if m := strictBladeVerdictLineRe.FindStringSubmatch(ln); len(m) == 2 {
			verdict = strings.ToUpper(m[1])
			validVerdictLine = true
		}
		if m := strictBladeBlockersLineRe.FindStringSubmatch(ln); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
				blockers, hasBlockers, validBlockersLine = n, true, true
			}
		}
	}
	if (vKeyCount == 1 && !validVerdictLine) || (bKeyCount == 1 && !validBlockersLine) {
		return "UNPARSED", 0, false
	}
	return verdict, blockers, hasBlockers
}

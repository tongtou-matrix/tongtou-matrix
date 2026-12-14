package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func isSensitiveFileName(rel string) bool {
	slashed := strings.ToLower(filepath.ToSlash(rel))
	for _, seg := range []string{".git", ".ssh", ".aws", ".gnupg", ".kube", ".docker", ".tongtou"} {
		if slashed == seg || strings.HasPrefix(slashed, seg+"/") || strings.Contains(slashed, "/"+seg+"/") {
			return true
		}
	}
	base := filepath.Base(slashed)
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".keychain-db"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	for _, exact := range []string{
		"id_rsa", "id_rsa.pub", "id_ed25519", "id_ed25519.pub", "id_ecdsa", "authorized_keys",
		"credentials", "credentials.json", "secrets.json", "rates.json",
		".npmrc", ".netrc", ".git-credentials", "web.token",
	} {
		if base == exact {
			return true
		}
	}
	return false
}

func listWorkspaceFiles(ctx context.Context, workDir, stateDir string) []string {
	if workDir == "" || withinDir(workDir, stateDir) {
		return []string{}
	}
	const maxFiles = 200
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "git", "ls-files", "-z")
	cmd.Dir = workDir
	var out bytes.Buffer
	cmd.Stdout = &out
	var candidates []string
	if err := cmd.Run(); err == nil && out.Len() > 0 {
		for _, entry := range bytes.Split(out.Bytes(), []byte{0}) {
			if len(entry) == 0 {
				continue
			}
			rel := filepath.ToSlash(string(entry))
			if isSensitiveFileName(rel) {
				continue
			}
			candidates = append(candidates, rel)
			if len(candidates) >= maxFiles {
				break
			}
		}
		sort.Strings(candidates)
		return candidates
	}

	skipDirs := map[string]bool{".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true, ".next": true}
	_ = filepath.WalkDir(workDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] || (d.Name() != "." && strings.HasPrefix(d.Name(), ".")) {
				if path != workDir {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(workDir, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if isSensitiveFileName(rel) {
			return nil
		}
		candidates = append(candidates, rel)
		if len(candidates) >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(candidates)
	return candidates
}

func readSafeWorkspaceFile(workDir, stateDir, rel string) (string, error) {
	if workDir == "" {
		return "", errors.New("no workspace bound")
	}
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") || isSensitiveFileName(rel) {
		return "", errors.New("forbidden file path")
	}
	rootReal, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return "", errors.New("workspace unavailable")
	}
	target := filepath.Join(rootReal, filepath.FromSlash(rel))
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("not a regular file")
	}
	if info.Size() > 48<<10 {
		return "", errors.New("file exceeds 48 KiB context limit")
	}
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil || !withinDir(targetReal, rootReal) || withinDir(targetReal, stateDir) {
		return "", errors.New("file escapes workspace boundary")
	}
	if realRel, rerr := filepath.Rel(rootReal, targetReal); rerr != nil || isSensitiveFileName(realRel) {
		return "", errors.New("forbidden resolved file path")
	}
	f, err := os.Open(targetReal)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 48<<10+1))
	if err != nil || len(raw) > 48<<10 {
		return "", errors.New("file too large")
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", errors.New("binary file excluded")
	}
	clean, err := cleanWebLog(string(raw))
	if err != nil {
		return "", err
	}
	return clean, nil
}

func (a *webApp) serveWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("worktree"))
	files := listWorkspaceFiles(r.Context(), a.studio.resolveSafeWorktree(q), a.state.dir)
	jsonReply(w, map[string]any{"files": files})
}

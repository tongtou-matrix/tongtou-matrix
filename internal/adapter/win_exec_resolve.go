package adapter

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

// CLIExecutable keeps the logical CLI distinct from its native interpreter.
// Path is the installed CLI candidate, never the command to pass to a shell.
type CLIExecutable struct {
	Name, Version, InstallRoot, Path string
	Identity                         string
	files                            []string
	binary                           string
	prefix                           []string
}

func (c CLIExecutable) CommandContext(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.binary, slices.Concat(c.prefix, args)...)
	ConfigureBackground(cmd)
	return cmd
}

func ResolveCLI(name string) (CLIExecutable, error) {
	if name == "" || strings.ContainsAny(name, "\x00\r\n") || !utf8.ValidString(name) {
		return CLIExecutable{}, ErrAdapterUnavailable
	}
	if runtime.GOOS == "windows" {
		return DiscoverCLI(name, "").Executable()
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return CLIExecutable{}, err
	}
	return CLIExecutable{Name: filepath.Base(name), Version: "unverified", Path: path, InstallRoot: filepath.Dir(path), binary: path}, nil
}

// Never search the working directory, consult PATHEXT or run a shim to probe it.
func windowsCandidate(name, path string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if strings.ContainsAny(name, "/\\:") || name == "." || name == ".." {
		return "", ErrAdapterUnavailable
	}
	suffixes := []string{".exe", ".cmd", ".ps1"}
	if filepath.Ext(name) != "" {
		suffixes = []string{""}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, suffix := range suffixes {
			candidate := filepath.Join(dir, name+suffix)
			if _, err := os.Lstat(candidate); err == nil {
				return candidate, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
	}
	return "", exec.ErrNotFound
}

func resolveWindowsCLI(path, programFiles string) (CLIExecutable, error) {
	var zero CLIExecutable
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") ||
		strings.HasPrefix(filepath.VolumeName(path), `\\`) {
		return zero, ErrAdapterUnavailable
	}
	root, err := cleanDirectory(filepath.Dir(path))
	if err != nil {
		return zero, err
	}
	file := filepath.Base(path)
	ext := filepath.Ext(file)
	name := strings.ToLower(strings.TrimSuffix(file, ext))
	switch name {
	case "codex", "claude", "agy", "grok", "gemini", "qwen", "kimi":
	default:
		return zero, ErrAdapterUnavailable
	}
	target, err := installedFile(root, file)
	if err != nil {
		return zero, err
	}
	cli := CLIExecutable{Name: name, Version: "unverified", InstallRoot: root, Path: target}
	switch strings.ToLower(ext) {
	case ".exe":
		if !nativeImage(target) {
			return zero, ErrAdapterUnavailable
		}
		cli.binary = target
		cli.Version = nativeVersion(target)
		return cli, nil
	case ".cmd", ".ps1":
		return resolvePackageCLI(cli, programFiles)
	}
	return zero, ErrAdapterUnavailable
}

// Require the exact installation layout, including after junction/symlink resolution.
// A redirected entry inside a different package under the same prefix is unsafe too.
func installedFile(root, rel string) (string, error) {
	if !filepath.IsAbs(root) || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return "", ErrAdapterUnavailable
	}
	candidate := filepath.Join(root, rel)
	if err := checkComponents(root, rel); err != nil {
		return "", err
	}
	path, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(path, candidate) || runtime.GOOS != "windows" && path != candidate {
		return "", ErrAdapterUnavailable
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", ErrAdapterUnavailable
	}
	return path, nil
}

// Check the PE signature, executable image flags, optional header and subsystem
// with bounded reads. A renamed text file or DLL is not a native CLI.
func nativeImage(path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".exe") {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var dos [64]byte
	var pe [96]byte
	if _, err = io.ReadFull(f, dos[:]); err != nil || string(dos[:2]) != "MZ" {
		return false
	}
	offset := int64(binary.LittleEndian.Uint32(dos[60:]))
	if _, err = f.ReadAt(pe[:], offset); err != nil || offset < 64 || string(pe[:4]) != "PE\x00\x00" {
		return false
	}
	word := func(i int) uint16 { return binary.LittleEndian.Uint16(pe[i:]) }
	machine, magic := word(4), word(24)
	valid := machine == 0x14c && magic == 0x10b || (machine == 0x8664 || machine == 0xaa64) && magic == 0x20b
	info, err := f.Stat()
	end := offset + 24 + int64(word(20)) + int64(word(6))*40
	return err == nil && valid && end <= info.Size() && word(6) > 0 && word(20) >= 72 &&
		word(22)&0x2002 == 2 && (word(92) == 2 || word(92) == 3)
}

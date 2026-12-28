//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func wireInstallDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "中文 空格 &^%")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func resolveWireCLI(t *testing.T, path string) adapter.CLIExecutable {
	t.Helper()
	cli, err := adapter.ResolveCLI(path)
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

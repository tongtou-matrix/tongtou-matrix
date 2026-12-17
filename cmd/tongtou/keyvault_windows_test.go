//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsDPAPIVaultRoundTripAndNoPlaintext(t *testing.T) {
	dir := filepath.Join(testStateDir(t), "state")
	v := windowsDPAPIVault{stateDir: dir}
	if !v.Supported() {
		t.Fatal("expected DPAPI vault to be supported")
	}
	const secret = "sk-test-dpapi-SYNTHETIC-9876543210"
	if err := v.Put("deepseek", secret); err != nil {
		t.Fatalf("Put: %v", err)
	}
	blobPath := filepath.Join(dir, "vault", "deepseek.dpapi")
	raw, err := os.ReadFile(blobPath)
	if err != nil {
		t.Fatalf("read vault blob: %v", err)
	}
	if len(raw) == 0 || bytes.Contains(raw, []byte("SYNTHETIC")) || bytes.Contains(raw, []byte(secret)) {
		t.Fatal("DPAPI vault blob leaked plaintext secret")
	}
	got, err := v.Get("deepseek")
	if err != nil || got != secret {
		t.Fatalf("Get: got=%q err=%v", got, err)
	}
	if err := v.Delete("deepseek"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := v.Get("deepseek"); err == nil {
		t.Fatal("expected error after Delete")
	}
}

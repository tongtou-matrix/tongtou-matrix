//go:build windows

package main

import (
	"os"
	"testing"
	"unsafe"
)

func TestProcJobWindowsNativeSkipped(t *testing.T) {
	if os.Getenv("TONGTOU_PROC_NATIVE") == "" {
		t.Skip("native job runtime is pending windows-latest")
	}
}

func TestWorktreeRMStructSize(t *testing.T) {
	if unsafe.Sizeof(rmProcessInfo{}) != 668 {
		t.Fatalf("size %d", unsafe.Sizeof(rmProcessInfo{}))
	}
}

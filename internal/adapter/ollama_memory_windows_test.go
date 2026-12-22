//go:build windows

package adapter

import "testing"

func TestWinNativeMemory(t *testing.T) {
	if physicalMemory() == 0 {
		t.Fatal("GlobalMemoryStatusEx returned no physical memory")
	}
}

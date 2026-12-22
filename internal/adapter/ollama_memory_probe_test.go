package adapter

import (
	"testing"
	"time"
	"unsafe"
)

func TestWinOllamaMemory(t *testing.T) {
	for _, tc := range []struct {
		total    uint64
		ok, clue bool
	}{
		{16 << 30, false, false}, {0, true, false}, {24<<30 - 1, true, true}, {24 << 30, true, false}, {64 << 30, true, false},
	} {
		ram := winPhysicalMemory(func(s *winMemoryStatus) bool {
			if unsafe.Sizeof(*s) != 64 || s.Length != 64 || unsafe.Offsetof(s.TotalPhys) != 8 {
				t.Fatal("MEMORYSTATUSEX layout")
			}
			s.TotalPhys, s.AvailPhys = tc.total, 1
			return tc.ok
		})
		if tc.ok && ram != tc.total || !tc.ok && ram != 0 {
			t.Fatalf("physical memory %d", ram)
		}
		const ps = `{"models":[{"model":"test","digest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}]}`
		w := loadedWindow([]byte(ps), "test", ram, time.Now())
		if w.Clue4K != tc.clue || w.Window != 0 || w.Reason != "context_missing" {
			t.Fatalf("ram=%d: %+v", ram, w)
		}
	}
}

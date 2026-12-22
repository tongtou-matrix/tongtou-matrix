//go:build windows

package adapter

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var memoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func physicalMemory() uint64 {
	return winPhysicalMemory(func(s *winMemoryStatus) bool {
		if memoryStatusEx.Find() != nil {
			return false
		}
		ok, _, _ := memoryStatusEx.Call(uintptr(unsafe.Pointer(s)))
		return ok != 0
	})
}

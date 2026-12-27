package adapter

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Read only the embedded version resource. Discovery never executes a candidate.
func nativeVersion(path string) string {
	var zero windows.Handle
	n, err := windows.GetFileVersionInfoSize(path, &zero)
	if err != nil || n == 0 || n > 1<<20 {
		return "unverified"
	}
	buf := make([]byte, n)
	ptr := unsafe.Pointer(&buf[0])
	var info *windows.VS_FIXEDFILEINFO
	var size uint32
	if windows.GetFileVersionInfo(path, 0, n, ptr) != nil ||
		windows.VerQueryValue(ptr, "\\", unsafe.Pointer(&info), &size) != nil ||
		info == nil || uintptr(size) < unsafe.Sizeof(*info) || info.Signature != 0xfeef04bd {
		return "unverified"
	}
	ms, ls := info.FileVersionMS, info.FileVersionLS
	return fmt.Sprintf("%d.%d.%d", ms>>16, ms&65535, ls>>16)
}

func machineProgramFiles() string {
	path, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return path
}

//go:build windows

package main

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FileLockHolder is one read-only lock diagnostic row.
type FileLockHolder struct {
	PID int
	App string
}

type rmUniqueProcess struct {
	PID uint32
	Lo  uint32
	Hi  uint32
}

type rmProcessInfo struct {
	Process     rmUniqueProcess
	AppName     [256]uint16
	Service     [64]uint16
	AppType     uint32
	AppStatus   uint32
	SessionID   uint32
	Restartable uint32
}

// A wrong struct size fails the Windows build. There is no init panic.
var _ = map[bool]struct{}{
	false:                                 {},
	unsafe.Sizeof(rmProcessInfo{}) == 668: {},
}

var (
	rstrtDLL      = windows.NewLazySystemDLL("rstrtmgr.dll")
	rmStartProc   = rstrtDLL.NewProc("RmStartSession")
	rmRegProc     = rstrtDLL.NewProc("RmRegisterResources")
	rmGetListProc = rstrtDLL.NewProc("RmGetList")
	rmEndProc     = rstrtDLL.NewProc("RmEndSession")
)

// DiagnoseFileLocks asks Restart Manager which processes hold paths.
// Only file names are registered. Applications and services counts stay zero.
func DiagnoseFileLocks(paths []string) ([]FileLockHolder, error) {
	if len(paths) == 0 {
		return nil, errors.New("no file paths")
	}
	var handle uint32
	key := make([]uint16, 33)
	r, _, _ := rmStartProc.Call(
		uintptr(unsafe.Pointer(&handle)),
		0,
		uintptr(unsafe.Pointer(&key[0])),
	)
	runtime.KeepAlive(key)
	if r != 0 {
		return nil, rmErrno(r)
	}
	defer func() {
		_, _, _ = rmEndProc.Call(uintptr(handle))
		runtime.KeepAlive(key)
	}()

	ptrs := make([]*uint16, len(paths))
	bufs := make([][]uint16, len(paths))
	for i, p := range paths {
		u, err := windows.UTF16FromString(p)
		if err != nil {
			return nil, err
		}
		bufs[i] = u
		ptrs[i] = &bufs[i][0]
	}
	r, _, _ = rmRegProc.Call(
		uintptr(handle),
		uintptr(uint32(len(paths))),
		uintptr(unsafe.Pointer(&ptrs[0])),
		0,
		0,
		0,
		0,
	)
	runtime.KeepAlive(bufs)
	runtime.KeepAlive(ptrs)
	if r != 0 {
		return nil, rmErrno(r)
	}
	var needed, count, reason uint32
	r, _, _ = rmGetListProc.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		0,
		uintptr(unsafe.Pointer(&reason)),
	)
	runtime.KeepAlive(key)
	if r == 0 {
		return nil, nil
	}
	if r != 234 || needed == 0 {
		return nil, rmErrno(r)
	}
	infos := make([]rmProcessInfo, needed)
	count = needed
	r, _, _ = rmGetListProc.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&infos[0])),
		uintptr(unsafe.Pointer(&reason)),
	)
	runtime.KeepAlive(infos)
	runtime.KeepAlive(key)
	if r != 0 {
		return nil, rmErrno(r)
	}
	if count > uint32(len(infos)) {
		count = uint32(len(infos))
	}
	out := make([]FileLockHolder, 0, count)
	for i := uint32(0); i < count; i++ {
		out = append(out, FileLockHolder{
			PID: int(infos[i].Process.PID),
			App: windows.UTF16ToString(infos[i].AppName[:]),
		})
	}
	return out, nil
}

func rmErrno(r uintptr) error {
	return syscall.Errno(r)
}

func isReparsePoint(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || data == nil {
		return false
	}
	return data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

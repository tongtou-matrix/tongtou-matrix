//go:build darwin || linux

package main

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"runtime"
	"strings"
)

func interactiveTerminal(f *os.File) bool {
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}

// An inherited pipe has no filesystem name. Never accept a regular file,
// named FIFO, Unix socket, or one of the standard streams.
func privatePairPipe(fd int) bool {
	if fd < 3 {
		return false
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO || int(st.Uid) != os.Geteuid() {
		return false
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_WRONLY {
		return false
	}
	if runtime.GOOS == "linux" {
		target, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
		return err == nil && strings.HasPrefix(target, "pipe:[") && strings.HasSuffix(target, "]")
	}
	return st.Nlink == 0 && st.Dev == 0
}

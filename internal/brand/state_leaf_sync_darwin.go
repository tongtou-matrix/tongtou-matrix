//go:build darwin

package brand

import (
	"os"

	"golang.org/x/sys/unix"
)

func syncFilePlatform(f *os.File) error {
	if _, err := unix.FcntlInt(f.Fd(), unix.F_FULLFSYNC, 0); err == nil {
		return nil
	}
	return f.Sync()
}

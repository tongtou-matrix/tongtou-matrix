//go:build !(darwin || linux || freebsd || openbsd || netbsd)

package adapter

import (
	"fmt"
	"runtime"
)

func openRelayFileNoFollow(rootDir, classDir, relPath string) ([]byte, error) {
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("%w: windows dirfd nofollow isolation unsupported", ErrUnsupportedPlatformIsolation)
	}
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedPlatformIsolation, runtime.GOOS)
}

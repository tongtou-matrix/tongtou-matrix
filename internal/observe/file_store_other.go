//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || solaris || windows)

package observe

import (
	"errors"
	"os"
)

func openLockedAudit(string, bool) (*os.File, error) {
	return nil, errors.New("locked audit storage unavailable on this platform")
}

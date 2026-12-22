//go:build windows

package observe

import (
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func openLockedAudit(dir string, create bool) (*os.File, error) {
	h, err := brand.OpenStateDir(dir, false)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	return brand.LockStateFile(h, "audit.jsonl", create)
}

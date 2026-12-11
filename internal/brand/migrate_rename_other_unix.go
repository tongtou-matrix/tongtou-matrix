//go:build unix && !darwin && !linux

package brand

import (
	"errors"
	"os"
)

func renameNoReplace(*os.File, string, string) error {
	return errors.New("brand migration requires atomic no-replace rename")
}

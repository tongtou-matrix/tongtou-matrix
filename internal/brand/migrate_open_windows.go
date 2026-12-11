//go:build windows

package brand

import (
	"errors"
	"os"
)

type fileIdentity struct {
	size int64
}

var errResumeUnsupported = errors.New("brand migration resume requires no-follow directory handles")

func openPinnedRegular(*os.File, string) (*os.File, fileIdentity, error) {
	return nil, fileIdentity{}, errResumeUnsupported
}
func openPinnedDirectory(*os.File, string) (*os.File, fileIdentity, error) {
	return nil, fileIdentity{}, errResumeUnsupported
}
func pinnedIdentity(*os.File) (fileIdentity, error) {
	return fileIdentity{}, errResumeUnsupported
}
func pathIdentityAt(*os.File, string) (fileIdentity, error) {
	return fileIdentity{}, errResumeUnsupported
}
func pathDirectoryIdentityAt(*os.File, string) (fileIdentity, error) {
	return fileIdentity{}, errResumeUnsupported
}
func renameNoReplace(*os.File, string, string) error { return errResumeUnsupported }

//go:build windows

package evidence

import "os"

type packDir struct{}

func openTrustedAnchor(_ string) (*os.File, error) {
	return nil, ErrUnsupportedPlatformIsolation
}

func createPackDirectory(_, _ string) (packDir, error) {
	return packDir{}, ErrUnsupportedPlatformIsolation
}
func openPackDirectory(_ string) (packDir, error)    { return packDir{}, ErrUnsupportedPlatformIsolation }
func (packDir) close()                               {}
func (packDir) write(_ string, _ []byte) error       { return ErrUnsupportedPlatformIsolation }
func (packDir) read(_ string) ([]byte, error)        { return nil, ErrUnsupportedPlatformIsolation }
func (packDir) names() ([]string, error)             { return nil, ErrUnsupportedPlatformIsolation }
func (packDir) rollback(_ []string)                  {}
func (packDir) publish() error                       { return ErrUnsupportedPlatformIsolation }
func listPacksBound(_ string) ([]PackSummary, error) { return nil, ErrUnsupportedPlatformIsolation }
func openRollbackRoot(_ string) (int, error)         { return -1, ErrUnsupportedPlatformIsolation }
func closeRollbackRoot(_ int)                        {}
func openRollbackAt(_ int, _ string) (*os.File, string, error) {
	return nil, "", ErrUnsupportedPlatformIsolation
}

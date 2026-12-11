//go:build windows

package seal

import "errors"

// ErrWindowsUnsupportedV01 marks Windows stepwise no-reparse seal as explicitly disabled in v0.1
// rather than providing a racy Lstat+Open implementation. Native Windows support is scheduled for v1.0.
var ErrWindowsUnsupportedV01 = errors.New("seal stepwise no-reparse verification is not enabled on Windows in v0.1")

func readFileStepwiseNoFollow(_, _ string) ([]byte, error) {
	return nil, ErrWindowsUnsupportedV01
}

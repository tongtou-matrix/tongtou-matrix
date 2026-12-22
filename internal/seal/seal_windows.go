//go:build windows

package seal

func readFileStepwiseNoFollow(_, _ string) ([]byte, error) {
	return nil, ErrUnsupportedWindowsStepwiseSeal
}

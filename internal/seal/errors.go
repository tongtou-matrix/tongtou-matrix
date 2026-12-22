package seal

import "errors"

// ErrUnsupportedWindowsStepwiseSeal identifies the Windows Preview file verification boundary.
var ErrUnsupportedWindowsStepwiseSeal = errors.New("seal stepwise no-reparse verification is not supported on Windows Preview")

package observe

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var ErrCrashReportOptOut = errors.New("crash report opt-out")

type CrashInput struct {
	AppVersion           string
	OSArch               string
	PanicStackSymbolized string
	RedactedErrCode      string
}

// CrashReportPreview intentionally has exactly the four approved wire fields.
type CrashReportPreview struct {
	AppVersion           string `json:"app_version"`
	OSArch               string `json:"os_arch"`
	PanicStackSymbolized string `json:"panic_stack_symbolized"`
	RedactedErrCode      string `json:"redacted_err_code"`
}

func BuildCrashPreview(optIn bool, in CrashInput) (*CrashReportPreview, []byte, error) {
	if !optIn {
		return nil, nil, ErrCrashReportOptOut
	}
	if redact.HasCrashForbiddenP3Marker([]string{in.AppVersion, in.OSArch, in.PanicStackSymbolized, in.RedactedErrCode}) {
		return nil, nil, redact.ErrRedactionFailed
	}
	preview := &CrashReportPreview{
		AppVersion: redact.RedactCrashText(in.AppVersion), OSArch: redact.RedactCrashText(in.OSArch),
		PanicStackSymbolized: redact.RedactCrashText(in.PanicStackSymbolized), RedactedErrCode: redact.RedactCrashText(in.RedactedErrCode),
	}
	wire, err := json.Marshal(preview)
	if err != nil {
		return nil, nil, err
	}
	wire, err = redact.RedactFinalBytes(wire)
	if err != nil {
		return nil, nil, err
	}
	if err := redact.VerifyCleanFinalBytes(wire); err != nil {
		return nil, nil, err
	}
	if redact.ClassifyFragments([]string{string(wire)}, nil) == protocol.DataClassP3 {
		return nil, nil, redact.ErrRedactionFailed
	}
	if err := json.Unmarshal(wire, preview); err != nil {
		return nil, nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(wire, &fields); err != nil {
		return nil, nil, err
	}
	allowed := map[string]bool{"app_version": true, "os_arch": true, "panic_stack_symbolized": true, "redacted_err_code": true}
	for key := range fields {
		if !allowed[key] {
			return nil, nil, fmt.Errorf("unapproved crash field: %s", key)
		}
	}
	return preview, wire, nil
}

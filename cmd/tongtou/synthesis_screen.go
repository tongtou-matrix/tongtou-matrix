package main

import "github.com/tongtou-matrix/tongtou-matrix/internal/redact"

func screenSynthesisBeforeTransform(raw string) error {
	if redact.HasCrashForbiddenP3Marker([]string{raw}) || redact.HasCoreP3Marker([]byte(raw)) {
		return evidenceGapErr("P3 secret material forbidden before synthesis transform")
	}
	if len(raw) > maxLosslessTransportBytes || len(raw) > maxLosslessReviewItemBytes {
		return evidenceGapErr("synthesis exceeds lossless cap")
	}
	return nil
}

package main

import "github.com/tongtou-matrix/tongtou-matrix/internal/redact"

func emitScreenedVerdict(sse *sseWriter, studio *studioState, role, execID, raw string) (string, error) {
	if err := screenSynthesisBeforeTransform(raw); err != nil {
		sse.send("error", map[string]string{"message": err.Error()})
		return "", err
	}
	clean := studio.scrubText(raw)
	if err := verifyBytesWithRedactFinal([]byte(clean)); err != nil {
		sse.send("error", map[string]string{"message": err.Error()})
		return "", err
	}
	sse.send("delta", map[string]any{"role": role, "chunk": clean, "reasoning": false, "phase": "verdict", "exec_id": execID})
	return clean, nil
}

func screenSynthesisBeforeTransform(raw string) error {
	if redact.HasCrashForbiddenP3Marker([]string{raw}) || redact.HasCoreP3Marker([]byte(raw)) {
		return evidenceGapErr("P3 secret material forbidden before synthesis transform")
	}
	if len(raw) > maxLosslessTransportBytes || len(raw) > maxLosslessReviewItemBytes {
		return evidenceGapErr("synthesis exceeds lossless cap")
	}
	return nil
}

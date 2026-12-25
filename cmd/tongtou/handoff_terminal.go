package main

import (
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func failDelivery(dir string, rec *deliveryRecord) error {
	rec.Staged = false
	rec.Delivered = false
	rec.Failed = true
	return saveDeliveryRecord(dir, *rec)
}

func settleDelivery(dir string, rec *deliveryRecord, delivered bool) error {
	rec.Staged = false
	rec.Delivered = delivered
	rec.Failed = !delivered
	return saveDeliveryRecord(dir, *rec)
}

func bindOriginalArtifact(env *protocol.Envelope, rec deliveryRecord) {
	if rec.SpillRel == "" || rec.OriginalSHA256 == "" {
		return
	}
	env.ArtifactRef = rec.SpillRel
	env.ArtifactSHA256 = rec.OriginalSHA256
}

func screenFinalHandoffPrompt(prompt string) error {
	if redact.HasCrashForbiddenP3Marker([]string{prompt}) || redact.HasCoreP3Marker([]byte(prompt)) {
		return evidenceGapErr("P3 secret material forbidden in handoff prompt")
	}
	if verifyBytesWithRedactFinal([]byte(prompt)) != nil {
		return evidenceGapErr("redaction verification failed")
	}
	return nil
}

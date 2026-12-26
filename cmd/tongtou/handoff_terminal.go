package main

import (
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// Publish the terminal state only after the same directory acknowledges it.
// Keep the original staged instance ID available for recovery on failure.
func (h *handoffAdmitted) settle(delivered bool) error {
	next := h.Delivery
	next.Staged = false
	next.Delivered = delivered
	next.Failed = !delivered
	if err := writeDeliveryRecord(h.root, next); err != nil {
		return evidenceGapErr("delivery settlement failed for instance " + next.InstanceID)
	}
	h.Delivery = next
	return nil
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

func (h *handoffAdmitted) preflight(prompt string) error {
	if err := verifyLosslessRoot(h.root); err != nil {
		return err
	}
	return screenFinalHandoffPrompt(prompt)
}

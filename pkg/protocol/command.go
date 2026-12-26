package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	PhaseUnknown             DispatchPhase = "unknown"
	PhaseHalted              DispatchPhase = "halted"
	PhaseRecoveryCrash       DispatchPhase = "recovery_crash"
	PhaseLateEvidence        DispatchPhase = "late_evidence"
	PhaseInfrastructureRetry DispatchPhase = "infrastructure_retry"
)

// CommandIntent is an immutable, in-memory request. The caller allocates one
// stable ID per effect and supplies the complete canonical request (including
// all options, arguments and attachment contents or digests) as Payload.
// Payload is a byte string, never a summary. Only its commitment goes to disk.
type CommandIntent struct {
	SessionID           string `json:"session_id"`
	TaskID              string `json:"task_id"`
	CommandID           string `json:"command_id"`
	Gen                 uint64 `json:"gen"`
	ClearEpoch          uint64 `json:"clear_epoch"`
	WorktreeFingerprint string `json:"worktree_fingerprint"`
	Target              string `json:"target"`
	Infrastructure      bool   `json:"infrastructure"`
	Payload             string `json:"-"`
}

func digestBytes(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// RequestDigest binds a fixed-order, typed v1 header and the exact payload
// bytes. Reject malformed UTF-8 in JSON fields to avoid lossy substitution.
func (c CommandIntent) RequestDigest() (string, error) {
	for _, v := range []string{c.SessionID, c.TaskID, c.CommandID, c.Target} {
		if strings.TrimSpace(v) == "" || !utf8.ValidString(v) || hasControl(v) {
			return "", errors.New("invalid command identity or target")
		}
	}
	if c.Gen == 0 || c.Payload == "" || !utf8.ValidString(c.WorktreeFingerprint) || hasControl(c.WorktreeFingerprint) {
		return "", errors.New("invalid generation, fingerprint or missing command payload")
	}
	header, err := json.Marshal(struct {
		CommandIntent
		PayloadDigest string `json:"payload_sha256"`
	}{c, digestBytes(c.Payload)})
	if err != nil {
		return "", err
	}
	return digestBytes("command-request.v1\x00" + string(header)), nil
}

// ResultReceipt is returned by a trusted result verifier. Verified attests to
// a final outcome, never transport progress. Result contains the exact evidence
// bytes for local digest verification and is excluded from logs and the WAL.
type ResultReceipt struct {
	CommandID     string `json:"command_id"`
	RequestDigest string `json:"request_digest"`
	ResultDigest  string `json:"result_digest"`
	Verified      bool   `json:"verified"`
	Result        string `json:"-"`
}

// Validate checks the verifier's explicit verdict, request binding and result
// bytes. Determining finality for a specific provider belongs to its verifier.
func (r ResultReceipt) Validate(id, digest string) error {
	if !r.Verified || r.Result == "" || id == "" || r.CommandID != id ||
		!sha256HexRe.MatchString(digest) || r.RequestDigest != digest || r.ResultDigest != digestBytes(r.Result) {
		return errors.New("missing, mismatched or unverified command result")
	}
	return nil
}

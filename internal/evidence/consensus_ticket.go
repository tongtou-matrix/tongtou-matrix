package evidence

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

// QuorumRuleWholeFileVote requires the signed projection to include a ticket.
const QuorumRuleWholeFileVote = "strict_whole_file_vote"

// VerifyConsensusTicket checks a received ballot against the task, revision
// and exact bytes delivered to the seats, including the last byte of any footer.
func VerifyConsensusTicket(got seal.ConsensusTicket, taskID, version string, whole []byte) error {
	return seal.VerifyConsensusTicket(got, seal.NewConsensusTicket(taskID, version, whole))
}

// A ticket-bearing V2 review covers the author's original attachment. Pack
// construction derives its metadata from final bytes and verifyPackFiles
// checks both the size and digest again on disk. The generated summary has
// its own Caliber A seal and cannot stand in for that attachment.
func validateConsensusProjection(m EvidenceManifestV2, c ConfigProjectionV1) error {
	if c.ConsensusTicket == nil {
		if strings.EqualFold(strings.TrimSpace(c.QuorumRule), QuorumRuleWholeFileVote) {
			return ErrInvalidManifest
		}
		return nil
	}
	if m.PolicyMode != provenance.PolicyStrict || m.WorkflowContext != provenance.WorkflowFormalGate {
		return ErrInvalidManifest
	}
	for _, v := range m.ReviewTickets {
		if v.TargetEffectiveConfigDigest != m.Fingerprint.EffectiveConfigDigest ||
			v.TargetRevision != m.Author.Revision || v.TargetArtifactHash != m.Author.ArtifactHash {
			return ErrInvalidManifest
		}
		if strings.TrimSpace(v.Verdict) == provenance.VerdictAccept &&
			(v.OpenBlockers != 0 || !provenance.EligibleReviewer(m.Author, v)) {
			return ErrInvalidManifest
		}
	}
	for _, a := range m.Artifacts {
		if len(a.SHA256) != 64 || a.SHA256 != m.Author.ArtifactHash {
			continue
		}
		expected := seal.ConsensusTicket{
			TaskID: m.ObjectID, Version: m.Author.Revision, ByteLength: int64(a.SizeBytes),
			EOFSHA256: a.SHA256, SHA25616: a.SHA256[:16], Domain: seal.DomainWholeFileVote,
		}
		if seal.VerifyConsensusTicket(*c.ConsensusTicket, expected) == nil {
			return nil
		}
	}
	return ErrInvalidManifest
}

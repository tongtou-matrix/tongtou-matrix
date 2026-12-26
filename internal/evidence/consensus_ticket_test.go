package evidence

import (
	"errors"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestVerifyConsensusTicketChecksFinalBytes(t *testing.T) {
	whole := []byte("文本\r\n")
	ticket := seal.NewConsensusTicket("task", "v2", whole)
	if err := VerifyConsensusTicket(ticket, "task", "v2", whole); err != nil {
		t.Fatal(err)
	}
	if VerifyConsensusTicket(ticket, "task", "v2", []byte("文本\n")) == nil ||
		VerifyConsensusTicket(ticket, "task", "v2", []byte("文案\r\n")) == nil ||
		VerifyConsensusTicket(ticket, "task", "v3", whole) == nil ||
		VerifyConsensusTicket(ticket, "other", "v2", whole) == nil {
		t.Fatal("accepted a different task, revision or body")
	}
}

func consensusPackInput(t *testing.T) PackInputV2 {
	t.Helper()
	in, _ := v2PackFixtureInput(trustedTempDir(t), "consensus-pack")
	in.ConfigProjection.QuorumRule = QuorumRuleWholeFileVote
	ticket := seal.NewConsensusTicket(in.ObjectID, in.Author.Revision, in.Attachments["report.txt"])
	in.ConfigProjection.ConsensusTicket = &ticket
	return in
}

func bindConsensusConfig(in *PackInputV2) {
	in.Fingerprint.EffectiveConfigDigest = ComputeEffectiveConfigDigest(*in.ConfigProjection)
	for i := range in.ReviewTickets {
		in.ReviewTickets[i].TargetEffectiveConfigDigest = in.Fingerprint.EffectiveConfigDigest
	}
}

func TestConsensusTicketSignedV2(t *testing.T) {
	in := consensusPackInput(t)
	bindConsensusConfig(&in)
	key := signFixtureInput(t, in.StateDir, &in)
	path, m, err := BuildPackV2(in)
	if err != nil || !m.OfficialPass {
		t.Fatalf("build: %v, official=%t", err, m.OfficialPass)
	}
	if verified, err := VerifyPack(path); err != nil || !verified.OfficialPass {
		t.Fatalf("verify: %v, official=%t", err, verified.OfficialPass)
	}
	// Re-signing the manifest for a different task cannot repurpose votes
	// whose independently signed config digest still targets the old task.
	rewriteManifestV2(t, path, func(m *EvidenceManifestV2) {
		m.ObjectID = "other-task"
		m.ConfigProjection.ConsensusTicket.TaskID = m.ObjectID
		m.Fingerprint.EffectiveConfigDigest = ComputeEffectiveConfigDigest(*m.ConfigProjection)
	}, key)
	if _, err := VerifyPack(path); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("accepted replayed votes: %v", err)
	}
}

func TestConsensusTicketV2InvalidBindings(t *testing.T) {
	for name, mutate := range map[string]func(*PackInputV2){
		"missing":    func(in *PackInputV2) { in.ConfigProjection.ConsensusTicket = nil },
		"task":       func(in *PackInputV2) { in.ObjectID += "-other" },
		"version":    func(in *PackInputV2) { in.ConfigProjection.ConsensusTicket.Version += "-other" },
		"bytes":      func(in *PackInputV2) { in.ConfigProjection.ConsensusTicket.ByteLength++ },
		"domain":     func(in *PackInputV2) { in.ConfigProjection.ConsensusTicket.Domain = seal.DomainD09PostCommit },
		"author":     func(in *PackInputV2) { in.ReviewTickets[0].SeatRole = in.Author.OriginSeat },
		"blocker":    func(in *PackInputV2) { in.ReviewTickets[1].OpenBlockers = 1 },
		"attachment": func(in *PackInputV2) { in.Attachments["report.txt"] = []byte("revised text\n") },
	} {
		t.Run(name, func(t *testing.T) {
			in := consensusPackInput(t)
			mutate(&in)
			bindConsensusConfig(&in)
			if _, _, err := BuildPackV2(in); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("accepted invalid binding: %v", err)
			}
		})
	}
}

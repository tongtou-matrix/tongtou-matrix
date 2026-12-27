package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ConsensusTicket binds a zero-blocker confirmation to one exact revision.
// The caller verifies the identity and authority of the seat separately.
// Keep JSON keys in lexical order for the signed V2 config projection.
type ConsensusTicket struct {
	Blockers   int        `json:"blockers"`
	ByteLength int64      `json:"byte_length"`
	Domain     HashDomain `json:"domain"`
	EOFSHA256  string     `json:"eof_sha256"`
	SHA25616   string     `json:"sha256_16"`
	TaskID     string     `json:"task_id"`
	Version    string     `json:"version"`
}

// NewConsensusTicket derives the expected fields from the unmodified EOF bytes.
// It never records a vote. The seat must independently supply its own ticket.
func NewConsensusTicket(taskID, version string, whole []byte) ConsensusTicket {
	sum := sha256.Sum256(whole)
	full := hex.EncodeToString(sum[:])
	return ConsensusTicket{
		TaskID: taskID, Version: version, ByteLength: int64(len(whole)),
		EOFSHA256: full, SHA25616: full[:16], Domain: DomainWholeFileVote,
	}
}

// ValidateDeclaration checks the fields available at send time. A CONTEST
// may declare blockers. Approval additionally requires VerifyConsensusTicket.
func (got ConsensusTicket) ValidateDeclaration() error {
	if got.Domain != DomainWholeFileVote {
		return errors.New("consensus requires the whole-file vote domain")
	}
	if !validTicketID(got.TaskID) || !validTicketID(got.Version) || got.ByteLength <= 0 {
		return errors.New("missing or invalid consensus task, version or byte length")
	}
	if !lowerHex64.MatchString(got.EOFSHA256) || got.SHA25616 != got.EOFSHA256[:16] {
		return errors.New("invalid whole-file vote digest or prefix")
	}
	if got.Blockers < 0 {
		return errors.New("negative blockers")
	}
	return nil
}

// VerifyConsensusTicket checks an explicit ballot against an independently
// derived expectation. Equality alone would allow two incomplete tickets.
func VerifyConsensusTicket(got, expected ConsensusTicket) error {
	if err := got.ValidateDeclaration(); err != nil {
		return err
	}
	if got.Blockers != 0 || got != expected {
		return errors.New("consensus ticket blocked or mismatched")
	}
	return nil
}

func validTicketID(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

// UnmarshalJSON requires all seven fields exactly once. In particular an
// omitted or null blockers field must never decode as an explicit zero.
func (t *ConsensusTicket) UnmarshalJSON(raw []byte) error {
	var ticket ConsensusTicket
	var blockers *int
	fields := map[string]any{
		"task_id": &ticket.TaskID, "version": &ticket.Version, "byte_length": &ticket.ByteLength,
		"eof_sha256": &ticket.EOFSHA256, "sha256_16": &ticket.SHA25616,
		"blockers": &blockers, "domain": &ticket.Domain,
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') || !utf8.Valid(raw) {
		return errors.New("invalid consensus ticket object")
	}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil {
			return errors.New("invalid or repeated consensus ticket field")
		}
		if err := dec.Decode(fields[name]); err != nil {
			return err
		}
		delete(fields, name)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || len(fields) != 0 || blockers == nil {
		return errors.New("incomplete consensus ticket")
	}
	ticket.Blockers = *blockers
	*t = ticket
	return nil
}

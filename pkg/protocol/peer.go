package protocol

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// PeerTool describes the same operation on both stdio and structured transports.
type PeerTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// PeerSend deliberately has no caller, task or authority fields. Only the
// host can mint the actual Envelope, after checking the connection binding.
type PeerSend struct {
	To        string    `json:"to"`
	Kind      string    `json:"kind"`
	Body      string    `json:"body,omitempty"`
	Summary   string    `json:"summary,omitempty"`
	InReplyTo string    `json:"in_reply_to,omitempty"`
	DataClass DataClass `json:"data_class"`
}

var peerID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// Validate preflights the untrusted message before invoking a provider. The
// routing placeholders are local to validation and never enter the ledger.
func (s PeerSend) Validate() error {
	if s.To != "*" && !peerID.MatchString(s.To) || s.InReplyTo != "" && !peerID.MatchString(s.InReplyTo) {
		return errors.New("invalid peer destination or reply reference")
	}
	if strings.TrimSpace(s.Body) == "" && strings.TrimSpace(s.Summary) == "" {
		return errors.New("peer message requires body or summary")
	}
	if !utf8.ValidString(s.Body) || !utf8.ValidString(s.Summary) || strings.ContainsRune(s.Body, 0) {
		return errors.New("invalid peer text")
	}
	header := Envelope{
		SchemaVersion: SchemaVersion, EnvelopeID: "preflight", CreatedAt: time.Unix(0, 0),
		TaskID: "bound", StageID: "bound", FromSeat: "bound",
		ToSeat: s.To, Kind: s.Kind, DataClass: s.DataClass, Summary: s.Summary,
	}
	return header.Validate()
}

// PeerRead is a normalized cursor. Visibility is always determined by the host.
type PeerRead struct {
	SinceSeq  int  `json:"since_seq"`
	UseCursor bool `json:"-"`
}

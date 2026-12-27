package protocol

import (
	"strings"
	"testing"
)

func TestPeerSendEnvelopePreflight(t *testing.T) {
	msg := PeerSend{
		To: "*", Kind: "critique", Body: strings.Repeat("多行\n", 3000),
		InReplyTo: "env-reply_123", DataClass: DataClassP2,
	}
	for _, class := range []DataClass{DataClassP0, DataClassP1, DataClassP2} {
		msg.DataClass = class
		if err := msg.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	short := PeerSend{To: "deputy_b", Kind: "vote", Summary: strings.Repeat("a", MaxSummaryBytes), DataClass: DataClassP1}
	if err := short.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*PeerSend){
		"forbidden":   func(m *PeerSend) { m.DataClass = DataClassP3 },
		"unknown":     func(m *PeerSend) { m.DataClass = "p1" },
		"missing":     func(m *PeerSend) { m.DataClass = "" },
		"long":        func(m *PeerSend) { m.Summary = strings.Repeat("a", MaxSummaryBytes+1) },
		"control":     func(m *PeerSend) { m.Summary = "bad\n" },
		"invalidKind": func(m *PeerSend) { m.Kind = "unseal" },
		"empty":       func(m *PeerSend) { m.Body = "\n\t " },
		"nul":         func(m *PeerSend) { m.Body = "a\x00b" },
		"utf8":        func(m *PeerSend) { m.Body = "\xff" },
		"reply":       func(m *PeerSend) { m.InReplyTo = "../outside" },
		"target":      func(m *PeerSend) { m.To = "other seat" },
	} {
		m := msg
		change(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

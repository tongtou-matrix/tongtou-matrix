package redact

import (
	"strings"
	"testing"
)

func TestWorktreePathID(t *testing.T) {
	if got := WorktreePathID([]byte("Jefe"), []byte("what do ya want for nothing?")); got != "5bdcc146bf60754e" {
		t.Fatal(got)
	}
	path := []byte("/home/example/private/.env.local")
	key := []byte("session-a")
	got := WorktreePathID(key, path)
	if len(got) != 16 || strings.Contains(got, "private") || got != WorktreePathID(key, path) ||
		got == WorktreePathID([]byte("session-b"), path) || got == WorktreePathID(key, append(path, ' ')) || WorktreePathID(nil, path) != "" {
		t.Fatal("invalid path pseudonym")
	}
}

package seal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestConsensusTicketWholeFile(t *testing.T) {
	whole, res, err := SealBytes([]byte("审阅稿\n"), "draft.md")
	if err != nil {
		t.Fatal(err)
	}
	expected := NewConsensusTicket("task-1", "v2", whole)
	if expected.ByteLength != int64(len(whole)) || expected.EOFSHA256 != res.FullSHA256 ||
		expected.SHA25616 != res.FullSHA256[:16] || VerifyConsensusTicket(expected, expected) != nil {
		t.Fatalf("bad EOF binding: %+v", expected)
	}
	prefix, _, err := ParseCaliberArtifact(whole)
	if err != nil {
		t.Fatal(err)
	}
	d09 := sha256.Sum256([]byte("post-commit receipt"))
	for name, digest := range map[string]string{
		"prefix":          NewConsensusTicket("task-1", "v2", prefix).EOFSHA256,
		"D09":             hex.EncodeToString(d09[:]),
		"same short hash": expected.SHA25616 + strings.Repeat("f", 48),
	} {
		got := expected
		got.EOFSHA256, got.SHA25616 = digest, digest[:16]
		if VerifyConsensusTicket(got, expected) == nil {
			t.Errorf("%s substituted for EOF", name)
		}
	}
}

func TestConsensusTicketStrictFields(t *testing.T) {
	want := NewConsensusTicket("task", "v2", []byte("body\n"))
	for name, mutate := range map[string]func(*ConsensusTicket){
		"task":           func(v *ConsensusTicket) { v.TaskID = "Task" },
		"version":        func(v *ConsensusTicket) { v.Version = "v1" },
		"size":           func(v *ConsensusTicket) { v.ByteLength-- },
		"empty task":     func(v *ConsensusTicket) { v.TaskID = " " },
		"empty version":  func(v *ConsensusTicket) { v.Version = "" },
		"empty body":     func(v *ConsensusTicket) { v.ByteLength = 0 },
		"missing domain": func(v *ConsensusTicket) { v.Domain = "" },
		"caliber":        func(v *ConsensusTicket) { v.Domain = DomainCaliberAPrefix },
		"d09":            func(v *ConsensusTicket) { v.Domain = DomainD09PostCommit },
		"nonhex":         func(v *ConsensusTicket) { v.EOFSHA256 = v.EOFSHA256[:63] + "g" },
		"short":          func(v *ConsensusTicket) { v.EOFSHA256 = v.SHA25616 },
		"bad prefix":     func(v *ConsensusTicket) { v.SHA25616 = "ffffffffffffffff" },
		"blocker":        func(v *ConsensusTicket) { v.Blockers = 1 },
		"negative":       func(v *ConsensusTicket) { v.Blockers = -1 },
	} {
		got := want
		mutate(&got)
		if VerifyConsensusTicket(got, want) == nil || VerifyConsensusTicket(want, got) == nil {
			t.Errorf("accepted mismatch in %s", name)
		}
		if name != "task" && name != "version" && name != "size" && VerifyConsensusTicket(got, got) == nil {
			t.Errorf("accepted invalid %s even with identical expectation", name)
		}
	}
}

func TestConsensusTicketJSONRequiresExplicitBlockers(t *testing.T) {
	want := NewConsensusTicket("task", "v1", []byte("draft"))
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got ConsensusTicket
	if err := json.Unmarshal(b, &got); err != nil || got != want {
		t.Fatalf("ticket round trip failed: %+v %v", got, err)
	}
	const field = `"blockers":0,`
	for _, replacement := range []string{
		"", `"blockers":null,`, `"blockers":1,"blockers":0,`, `"Blockers":0,`, `"blockers":0,"other":0,`,
	} {
		raw := strings.Replace(string(b), field, replacement, 1)
		if err := json.Unmarshal([]byte(raw), &got); err == nil {
			t.Errorf("accepted ambiguous ticket: %s", raw)
		}
	}
}

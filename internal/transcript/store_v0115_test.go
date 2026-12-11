package transcript

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestV0115_P3DropNoticeWithoutSession(t *testing.T) {
	s := v0110Store(t, Options{})
	turn, err := s.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Append(turn, AppendInput{SessionID: "sensitive", RawInput: "private content", DeclaredDataClass: protocol.DataClassP3})
	if err != nil || result.Persisted || result.EffectiveMode != ModeNone {
		t.Fatalf("P3 drop: %+v %v", result, err)
	}
	config, err := os.ReadFile(filepath.Join(s.opts.StateDir, "transcripts", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "private content") || strings.Contains(string(config), "P3") || !strings.Contains(string(config), "sensitive classification omitted") {
		t.Fatalf("unsafe or missing drop notice: %s", config)
	}
	if _, err := os.Stat(filepath.Join(s.opts.StateDir, "transcripts", "sessions")); !os.IsNotExist(err) {
		t.Fatalf("drop created session directory: %v", err)
	}
	summary, err := s.SnapshotSummary()
	if err != nil || summary.HistoryPresent || summary.StatusNotice != "sensitive classification omitted" || summary.ForcedNoneReason != "" {
		t.Fatalf("drop summary: %+v %v", summary, err)
	}
}

func v0115SetRecordTime(t *testing.T, path string, when int64) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk diskRecord
	if err := json.Unmarshal(b, &disk); err != nil {
		t.Fatal(err)
	}
	payload, err := base64.StdEncoding.DecodeString(disk.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var plain Record
	if err := json.Unmarshal(payload, &plain); err != nil {
		t.Fatal(err)
	}
	disk.CreatedAtUnix, plain.CreatedAtUnix = when, when
	payload, err = json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	disk.Payload = base64.StdEncoding.EncodeToString(payload)
	b, err = json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestV0115_MonotonicRecordTimeAndRecentSort(t *testing.T) {
	s := v0110Store(t, Options{})
	v0110Append(t, s, ModeFull, "a", "first")
	v0110Append(t, s, ModeFull, "z", "second")
	future := time.Now().Unix() + 60
	v0115SetRecordTime(t, filepath.Join(s.opts.StateDir, "transcripts", "sessions", "a.ndjson"), future)
	v0110Append(t, s, ModeFull, "a", "third")
	rows, err := s.Show("a")
	if err != nil || len(rows) != 2 || rows[0].CreatedAtUnix != future || rows[1].CreatedAtUnix != future {
		t.Fatalf("nonmonotonic record time: %+v %v", rows, err)
	}
	summary, err := s.SnapshotSummary()
	if err != nil || len(summary.RecentEntries) != 3 {
		t.Fatalf("recent entries: %+v %v", summary, err)
	}
	if summary.RecentEntries[0].SessionID != "z" || summary.RecentEntries[1].Seq != 1 || summary.RecentEntries[2].Seq != 2 {
		t.Fatalf("recent entries not time/sequence sorted: %+v", summary.RecentEntries)
	}
}

func TestV0115_EncryptedTranscriptZeroPlaintextPreviewAndForceNoneOrder(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := NewAEADCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	s := v0110Store(t, Options{Cipher: cipher})
	turn, err := s.BeginTurn(ModeSummary)
	if err != nil {
		t.Fatal(err)
	}
	input := "goal: release blue widgets safely"
	if _, err := s.Append(turn, AppendInput{SessionID: "encrypted", RawInput: input, DeclaredDataClass: protocol.DataClassP0}); err != nil {
		t.Fatal(err)
	}
	diskBytes, err := os.ReadFile(filepath.Join(s.opts.StateDir, "transcripts", "sessions", "encrypted.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	var disk diskRecord
	if err := json.Unmarshal(diskBytes, &disk); err != nil {
		t.Fatal(err)
	}
	if disk.Preview != "" || strings.Contains(string(diskBytes), "blue widgets") {
		t.Fatalf("plaintext preview leaked: %s", diskBytes)
	}
	rows, err := s.Show("encrypted")
	if err != nil || len(rows) != 1 || rows[0].Preview == "" {
		t.Fatalf("encrypted preview not recovered: %+v %v", rows, err)
	}
	for _, tc := range []struct {
		name  string
		turn  Mode
		force bool
	}{
		{"none", ModeNone, false}, {"force", ModeFull, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			store, err := NewStore(Options{StateDir: root, Cipher: cipher})
			if err != nil {
				t.Fatal(err)
			}
			result, err := store.Append(TurnHandle{UserModeSnapshot: tc.turn}, AppendInput{SessionID: "sensitive", RawInput: "private", DeclaredDataClass: protocol.DataClassP3, WorkspaceForceNone: tc.force})
			if err != nil || result.Persisted || result.EffectiveMode != ModeNone {
				t.Fatalf("mode none: %+v %v", result, err)
			}
			if _, err := os.Stat(filepath.Join(root, "transcripts", "config.json")); !os.IsNotExist(err) {
				t.Fatalf("mode none wrote config: %v", err)
			}
		})
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(Options{StateDir: root}); err == nil {
		t.Fatal("implicit plaintext downgrade accepted")
	}
}

func TestW1_ReworkEncryptedPreviewTamperAndDropLockRecheck(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := NewAEADCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	s := v0110Store(t, Options{Cipher: cipher})
	turn, err := s.BeginTurn(ModeSummary)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(turn, AppendInput{SessionID: "tamper", RawInput: "objective: clean", DeclaredDataClass: protocol.DataClassP0}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.opts.StateDir, "transcripts", "sessions", "tamper.ndjson")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk diskRecord
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	disk.Preview = "leaked preview"
	raw, err = json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Show("tamper"); err != ErrCorruptTranscriptRecord {
		t.Fatalf("tampered encrypted preview accepted: %v", err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dropStore, err := NewStore(Options{StateDir: root, Cipher: cipher})
	if err != nil {
		t.Fatal(err)
	}
	if err := dropStore.SetMode(ModeSummary); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "transcripts", "config.json"), []byte(`{"mode":"summary","force_none":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := dropStore.recordSensitiveDrop(ModeFull, AppendInput{}); err != nil {
		t.Fatal(err)
	}
	modeCfg, err := os.ReadFile(filepath.Join(root, "transcripts", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(modeCfg), "last_drop_notice") {
		t.Fatal("mode none wrote drop notice after lock")
	}
}

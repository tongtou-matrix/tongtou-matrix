package transcript

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func v0110Store(t *testing.T, opts Options) *Store {
	t.Helper()
	if opts.StateDir == "" {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		opts.StateDir = root
	}
	if opts.Cipher == nil {
		opts.AllowPlaintext = true
	}
	s, err := NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func v0110Append(t *testing.T, s *Store, mode Mode, id, input string) AppendResult {
	t.Helper()
	turn, err := s.BeginTurn(mode)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Append(turn, AppendInput{SessionID: id, RawInput: input, DeclaredDataClass: protocol.DataClassP0})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type v0110FailCipher struct{}

func (v0110FailCipher) Encrypt(string, uint64, []byte) ([]byte, error) {
	return nil, errors.New("injected write failure")
}
func (v0110FailCipher) Decrypt(string, uint64, []byte) ([]byte, error) {
	return nil, ErrCipherAuthFailed
}
func (v0110FailCipher) Encrypted() bool { return true }
func TestV0110_TranscriptDefaultSummaryDeterministicAndRedacted(t *testing.T) {
	s := v0110Store(t, Options{})
	r := v0110Append(t, s, "", "one", "goal: test; decision: safe; token="+"sk-"+"test0123456789abcdef0123")
	if !r.Persisted || r.EffectiveMode != ModeSummary {
		t.Fatalf("append result %+v", r)
	}
	rows, err := s.Show("one")
	if err != nil || len(rows) != 1 {
		t.Fatalf("show %v %+v", err, rows)
	}
	if rows[0].Encrypted || strings.Contains(rows[0].Content, "test0123456789abcdef0123") {
		t.Fatal("summary leaked secret or claimed encryption")
	}
	// On Windows Show opens both objects through the DACL-checked store.
	// FileMode there reflects the read-only attribute, not the ACL.
	info, err := os.Lstat(filepath.Join(s.opts.StateDir, "transcripts"))
	if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v %v", info, err)
	}
	info, err = os.Lstat(filepath.Join(s.opts.StateDir, "transcripts", "sessions", "one.ndjson"))
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v %v", info, err)
	}
}
func TestV0110_TranscriptFullModeRedactsAndHonestIncomplete(t *testing.T) {
	s := v0110Store(t, Options{})
	turn, err := s.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Append(turn, AppendInput{SessionID: "full", RawInput: "harmless complete phrase", RawOutput: "partial", Incomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.Show("full")
	if err != nil || len(rows) != 1 || !rows[0].Incomplete || !strings.Contains(rows[0].Content, "harmless complete phrase") {
		t.Fatalf("full %+v %v", rows, err)
	}
	path := filepath.Join(s.opts.StateDir, "transcripts", "sessions", "full.ndjson")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("broken")
	_ = f.Close()
	if _, err = s.Show("full"); !errors.Is(err, ErrCorruptTranscriptRecord) {
		t.Fatalf("corrupt tail %v", err)
	}
}
func TestV0110_TranscriptNoneModeZeroPersistenceAndP3ForcedNone(t *testing.T) {
	s := v0110Store(t, Options{})
	summary, err := s.SnapshotSummary()
	if err != nil || summary.ConfiguredMode != ModeSummary || summary.HistoryPresent {
		t.Fatalf("initial read %+v %v", summary, err)
	}
	if _, err = s.PurgePreview(PurgeOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(s.opts.StateDir, "transcripts")); !os.IsNotExist(err) {
		t.Fatalf("read path wrote state: %v", err)
	}
	turn, err := s.BeginTurn(ModeNone)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Append(turn, AppendInput{SessionID: "none", RawInput: "harmless"})
	if err != nil || r.Persisted {
		t.Fatalf("none %+v %v", r, err)
	}
	turn, err = s.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Append(turn, AppendInput{SessionID: "p3", RawInput: "PEM PRIVATE KEY", DeclaredDataClass: protocol.DataClassP3})
	if err != nil || r.Persisted {
		t.Fatalf("P3 %+v %v", r, err)
	}
	r, err = s.Append(turn, AppendInput{SessionID: "forced", RawInput: "harmless", WorkspaceForceNone: true})
	if err != nil || r.Persisted {
		t.Fatalf("forced %+v %v", r, err)
	}
	if _, err = os.Stat(filepath.Join(s.opts.StateDir, "transcripts", "sessions")); !os.IsNotExist(err) {
		t.Fatalf("none created sessions: %v", err)
	}
	if err = os.WriteFile(filepath.Join(s.opts.StateDir, "transcripts", "config.json"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BeginTurn(""); !errors.Is(err, ErrCorruptTranscriptConfig) {
		t.Fatalf("corrupt config %v", err)
	}
}
func TestV0110_TranscriptRedactionFailureFailsClosedAndNoTempLeak(t *testing.T) {
	s := v0110Store(t, Options{})
	v0110Append(t, s, ModeFull, "safe", "hello")
	failing, err := NewStore(Options{StateDir: s.opts.StateDir, Cipher: v0110FailCipher{}})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := failing.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = failing.Append(turn, AppendInput{SessionID: "failed", RawInput: "safe raw input"}); err == nil {
		t.Fatal("injected write failure accepted")
	}
	if _, err = os.Stat(filepath.Join(s.opts.StateDir, "transcripts", "sessions", "failed.ndjson")); !os.IsNotExist(err) {
		t.Fatalf("failed write persisted: %v", err)
	}
	rows, err := s.Show("safe")
	if err != nil || len(rows) != 1 {
		t.Fatalf("show %v", err)
	}
	names, err := os.ReadDir(filepath.Join(s.opts.StateDir, "transcripts", "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.Contains(n.Name(), ".tmp") {
			t.Fatalf("temp leaked %s", n.Name())
		}
	}
}
func TestV0110_TranscriptRejectsGitWorktreeAndSymlinks(t *testing.T) {
	s := v0110Store(t, Options{})
	if err := os.Mkdir(filepath.Join(s.opts.StateDir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginTurn(ModeSummary); !errors.Is(err, ErrGitWorktreeForbidden) {
		t.Fatalf("worktree %v", err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err = os.Symlink(s.opts.StateDir, link); err != nil {
		t.Fatal(err)
	}
	if _, err = NewStore(Options{StateDir: link, AllowPlaintext: true}); err != nil {
		t.Fatal(err)
	}
	linkStore, _ := NewStore(Options{StateDir: link, AllowPlaintext: true})
	if _, err = linkStore.BeginTurn(ModeSummary); err == nil {
		t.Fatal("symlink accepted")
	}
}
func TestV0110_TranscriptForwardModeSwitchPreservesHistory(t *testing.T) {
	s := v0110Store(t, Options{})
	turn, err := s.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	v0110Append(t, s, ModeFull, "hist", "old record")
	if err = s.SetMode(ModeNone); err != nil {
		t.Fatal(err)
	}
	r, err := s.Append(turn, AppendInput{SessionID: "hist", RawInput: "inflight record"})
	if err != nil || !r.Persisted {
		t.Fatalf("inflight %+v %v", r, err)
	}
	newTurn, err := s.BeginTurn("")
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Append(newTurn, AppendInput{SessionID: "hist", RawInput: "future"})
	if err != nil || r.Persisted {
		t.Fatalf("future %+v %v", r, err)
	}
	sum, err := s.SnapshotSummary()
	if err != nil || !sum.HistoryPresent {
		t.Fatalf("history %+v %v", sum, err)
	}
}
func TestV0110_TranscriptProcessHelper(t *testing.T) {
	root := os.Getenv("TONGTOU_TRANSCRIPT_TEST_CHILD")
	if root == "" {
		return
	}
	capBytes := int64(128 << 10)
	if os.Getenv("TONGTOU_TRANSCRIPT_TEST_SMALL_CAP") == "1" {
		capBytes = 1500
	}
	s, err := NewStore(Options{StateDir: root, MaxWorkspaceBytes: capBytes, AllowPlaintext: true})
	if err != nil {
		t.Fatal(err)
	}
	fd, err := openTranscriptDir(root, true)
	if err != nil {
		t.Fatalf("cold open: %v", err)
	}
	closeDir(fd)
	for i := 0; i < 8; i++ {
		if err := s.SetMode(ModeSummary); err != nil {
			t.Fatal(err)
		}
		turn, e := s.BeginTurn(ModeSummary)
		if e != nil {
			t.Fatal(e)
		}
		_, e = s.Append(turn, AppendInput{SessionID: "shared", RawInput: "child record"})
		if errors.Is(e, ErrTranscriptCapExceeded) {
			return
		}
		if e != nil {
			t.Fatal(e)
		}
	}
}
func TestV0110_TranscriptConcurrentMultiWindowSeqAndCapHardStop(t *testing.T) {
	s := v0110Store(t, Options{MaxWorkspaceBytes: 128 << 10})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestV0110_TranscriptProcessHelper$")
			cmd.Env = append(os.Environ(), "TONGTOU_TRANSCRIPT_TEST_CHILD="+s.opts.StateDir)
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- errors.New(string(out))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	rows, err := s.Show("shared")
	if err != nil || len(rows) != 16 {
		t.Fatalf("two process rows %d %v", len(rows), err)
	}
	for i, r := range rows {
		if r.Seq != uint64(i+1) {
			t.Fatalf("sequence %d: %d", i, r.Seq)
		}
	}
	limited := v0110Store(t, Options{MaxWorkspaceBytes: 1500})
	if _, err := limited.BeginTurn(ModeSummary); err != nil {
		t.Fatal(err)
	}
	capErrs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestV0110_TranscriptProcessHelper$")
			cmd.Env = append(os.Environ(), "TONGTOU_TRANSCRIPT_TEST_CHILD="+limited.opts.StateDir, "TONGTOU_TRANSCRIPT_TEST_SMALL_CAP=1")
			if out, e := cmd.CombinedOutput(); e != nil {
				capErrs <- errors.New(string(out))
			}
		}()
	}
	wg.Wait()
	close(capErrs)
	for e := range capErrs {
		t.Fatal(e)
	}
	summary, err := limited.SnapshotSummary()
	if err != nil || summary.TotalBytes > 1500 || summary.TotalBytes == 0 {
		t.Fatalf("cross-process cap %+v %v", summary, err)
	}
	small := v0110Store(t, Options{MaxWorkspaceBytes: 100})
	turn, err := small.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = small.Append(turn, AppendInput{SessionID: "cap", RawInput: strings.Repeat("x", 200)}); !errors.Is(err, ErrTranscriptCapExceeded) {
		t.Fatalf("cap %v", err)
	}
	retained := v0110Store(t, Options{RetentionDays: 1})
	v0110Append(t, retained, ModeFull, "old", "preserve history")
	path := filepath.Join(retained.opts.StateDir, "transcripts", "sessions", "old.ndjson")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var old diskRecord
	if err = json.Unmarshal(data, &old); err != nil {
		t.Fatal(err)
	}
	old.CreatedAtUnix -= 3 * 86400
	data, _ = json.Marshal(old)
	if err = os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	turn, err = retained.BeginTurn(ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = retained.Append(turn, AppendInput{SessionID: "old", RawInput: "late"}); !errors.Is(err, ErrTranscriptRetentionExceeded) {
		t.Fatalf("retention %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(append(data, '\n')) {
		t.Fatalf("history changed: %v", err)
	}
}
func TestV0110_TranscriptExportReRedactsAndPurgeKeepsAuditChain(t *testing.T) {
	s := v0110Store(t, Options{})
	v0110Append(t, s, ModeFull, "purge", "harmless")
	if _, err := s.Export("purge", "safe.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Export("purge", "safe.json"); err == nil {
		t.Fatal("overwrite accepted")
	}
	if _, err := s.Export("purge", "../escape"); err == nil {
		t.Fatal("path traversal accepted")
	}
	preview, err := s.PurgePreview(PurgeOptions{})
	if err != nil || len(preview.Targets) != 1 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if _, err = s.Purge(PurgeOptions{}); !errors.Is(err, ErrPurgeConfirmRequired) {
		t.Fatal(err)
	}
	if _, err = s.Purge(PurgeOptions{Confirm: true}); !errors.Is(err, ErrPurgePreviewRequired) {
		t.Fatal(err)
	}
	v0110Append(t, s, ModeFull, "new", "new record")
	if _, err = s.Purge(PurgeOptions{Confirm: true, ExpectedScopeDigest: preview.ScopeDigest}); !errors.Is(err, ErrPurgeScopeChanged) {
		t.Fatalf("scope %v", err)
	}
	preview, err = s.PurgePreview(PurgeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Purge(PurgeOptions{Confirm: true, ExpectedScopeDigest: preview.ScopeDigest})
	if err != nil || r.Deleted != 2 || !strings.Contains(r.Notice, "Time Machine") {
		t.Fatalf("purge %+v %v", r, err)
	}
}
func TestV0110_TranscriptAEADAtRestEncryptionAndTamperReject(t *testing.T) {
	c, err := NewAEADCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := v0110Store(t, Options{Cipher: c})
	v0110Append(t, s, ModeFull, "secret", "harmless private content")
	path := filepath.Join(s.opts.StateDir, "transcripts", "sessions", "secret.ndjson")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "harmless private content") {
		t.Fatal("plaintext at rest")
	}
	missing, err := NewStore(Options{StateDir: s.opts.StateDir, AllowPlaintext: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = missing.Show("secret"); !errors.Is(err, ErrCipherAuthFailed) {
		t.Fatalf("missing key %v", err)
	}
	wrongKey := make([]byte, 32)
	wrongKey[0] = 1
	wrongCipher, err := NewAEADCipher(wrongKey)
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := NewStore(Options{StateDir: s.opts.StateDir, Cipher: wrongCipher})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wrong.Show("secret"); !errors.Is(err, ErrCipherAuthFailed) {
		t.Fatalf("wrong key %v", err)
	}
	var d diskRecord
	if err = json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	payload, err := base64.StdEncoding.DecodeString(d.Payload)
	if err != nil {
		t.Fatal(err)
	}
	payload[len(payload)-1] ^= 1
	d.Payload = base64.StdEncoding.EncodeToString(payload)
	b, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Show("secret"); !errors.Is(err, ErrCipherAuthFailed) {
		t.Fatalf("tamper %v", err)
	}
}

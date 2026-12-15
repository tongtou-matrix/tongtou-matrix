package transcript

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	DefaultMaxSessionBytes   int64 = 4 << 20
	DefaultMaxWorkspaceBytes int64 = 32 << 20
	DefaultRetentionDays           = 30
)

var (
	ErrGitWorktreeForbidden, ErrUnsupportedPlatformIsolation               = errors.New("transcript state inside Git worktree"), errors.New("transcript write isolation unsupported on this platform")
	ErrCorruptTranscriptConfig, ErrCorruptTranscriptRecord                 = errors.New("corrupt transcript configuration"), errors.New("corrupt transcript record")
	ErrTranscriptCapExceeded, ErrTranscriptRetentionExceeded               = errors.New("transcript capacity exceeded; export or purge"), errors.New("transcript retention exceeded; export or purge")
	ErrPurgeConfirmRequired, ErrPurgePreviewRequired, ErrPurgeScopeChanged = errors.New("purge requires explicit confirmation"), errors.New("purge requires preview scope digest"), errors.New("purge preview scope changed")
)

func openTranscriptDir(root string, create bool) (int, error) {
	return openStoreDir(filepath.Join(root, "transcripts"), create)
}

func (s *Store) openDir(create bool) (int, error) {
	return openStoreDir(filepath.Join(s.opts.StateDir, s.opts.Subdir), create)
}

func NewStore(opts Options) (*Store, error) {
	opts.Subdir = cmp.Or(opts.Subdir, "transcripts")
	if opts.Subdir != "transcripts" && opts.Subdir != "transcript" {
		return nil, errors.New("invalid transcript layout")
	}
	if !filepath.IsAbs(opts.StateDir) || filepath.Clean(opts.StateDir) != opts.StateDir {
		return nil, fmt.Errorf("state directory must be clean and absolute")
	}
	if opts.MaxSessionBytes < 0 || opts.MaxWorkspaceBytes < 0 || opts.RetentionDays < 0 {
		return nil, fmt.Errorf("negative transcript limit")
	}
	opts.MaxSessionBytes = cmp.Or(opts.MaxSessionBytes, DefaultMaxSessionBytes)
	opts.MaxWorkspaceBytes = cmp.Or(opts.MaxWorkspaceBytes, DefaultMaxWorkspaceBytes)
	opts.RetentionDays = cmp.Or(opts.RetentionDays, DefaultRetentionDays)
	if opts.Cipher == nil {
		if !opts.AllowPlaintext {
			return nil, fmt.Errorf("transcript cipher required; set AllowPlaintext explicitly to store unencrypted records")
		}
		opts.Cipher = NoopCipher{}
	} else if !opts.Cipher.Encrypted() && !opts.AllowPlaintext {
		return nil, fmt.Errorf("unencrypted transcript cipher requires AllowPlaintext")
	}
	return &Store{opts: opts}, nil
}
func (s *Store) readConfig(fd int) (configJSON, error) {
	b, err := readAt(fd, "config.json")
	if errors.Is(err, os.ErrNotExist) {
		return configJSON{Mode: ModeSummary}, nil
	}
	if err != nil {
		return configJSON{}, err
	}
	var cfg configJSON
	if json.Unmarshal(b, &cfg) != nil || !validMode(cfg.Mode) {
		return configJSON{}, ErrCorruptTranscriptConfig
	}
	return cfg, nil
}
func (s *Store) configReadOnly() (configJSON, error) {
	fd, err := s.openDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return configJSON{Mode: ModeSummary}, nil
	}
	if err != nil {
		return configJSON{}, err
	}
	defer closeDir(fd)
	return s.readConfig(fd)
}
func (s *Store) GetMode() (Mode, error) { cfg, err := s.configReadOnly(); return cfg.Mode, err }

func (s *Store) recordSensitiveDrop(mode Mode, unit AppendInput) error {
	if mode == ModeNone || forceNone(configJSON{}, unit) {
		return nil
	}
	fd, err := s.openDir(true)
	if err != nil {
		return err
	}
	defer closeDir(fd)
	return withLock(fd, func() error {
		cfg, err := s.readConfig(fd)
		if err != nil {
			return err
		}
		if forceNone(cfg, unit) {
			return nil
		}
		cfg.LastDropNotice = "sensitive classification omitted"
		b, _ := json.Marshal(cfg)
		return writeAtomicAt(fd, "config.json", append(b, '\n'))
	})
}
func (s *Store) SetMode(mode Mode) error {
	if !validMode(mode) {
		return fmt.Errorf("invalid transcript mode")
	}
	fd, err := s.openDir(true)
	if err != nil {
		return err
	}
	defer closeDir(fd)
	return withLock(fd, func() error {
		cfg, err := s.readConfig(fd)
		if err != nil {
			return err
		}
		cfg.Mode = mode
		b, _ := json.Marshal(cfg) // Fixed scalar fields cannot fail marshaling.
		return writeAtomicAt(fd, "config.json", append(b, '\n'))
	})
}
func (s *Store) BeginTurn(override Mode) (TurnHandle, error) {
	if override != "" && !validMode(override) {
		return TurnHandle{}, fmt.Errorf("invalid transcript mode override")
	}
	fd, err := s.openDir(true)
	if err != nil {
		return TurnHandle{}, err
	}
	defer closeDir(fd)
	var turn TurnHandle
	err = withLock(fd, func() error {
		cfg, err := s.readConfig(fd)
		if err != nil {
			return err
		}
		turn.UserModeSnapshot = cmp.Or(override, cfg.Mode)
		return nil
	})
	return turn, err
}
func forceNone(cfg configJSON, unit AppendInput) bool {
	return cfg.ForceNone || unit.WorkspaceForceNone || os.Getenv("TONGTOU_TRANSCRIPT_FORCE_NONE") == "1"
}
func (s *Store) Append(turn TurnHandle, unit AppendInput) (AppendResult, error) {
	if !validID(unit.SessionID) || !validMode(turn.UserModeSnapshot) {
		return AppendResult{}, fmt.Errorf("invalid transcript session or turn")
	}
	mode := turn.UserModeSnapshot
	cfg, err := s.configReadOnly()
	if err != nil {
		return AppendResult{}, err
	}
	if forceNone(cfg, unit) {
		mode = ModeNone
	}
	if mode == ModeNone {
		return AppendResult{EffectiveMode: ModeNone}, nil
	}
	classification := redact.ClassifyFragments([]string{unit.RawInput, unit.RawOutput}, []protocol.DataClass{unit.DeclaredDataClass})
	if classification == protocol.DataClassP3 {
		return AppendResult{EffectiveMode: ModeNone}, s.recordSensitiveDrop(mode, unit)
	}
	fd, err := s.openDir(true)
	if err != nil {
		return AppendResult{}, err
	}
	defer closeDir(fd)
	var result AppendResult
	err = withLock(fd, func() error {
		cfg, err := s.readConfig(fd)
		if err != nil {
			return err
		}
		if forceNone(cfg, unit) {
			result.EffectiveMode = ModeNone
			return nil
		}
		result.EffectiveMode = mode
		return s.appendLocked(fd, mode, unit, &result)
	})
	return result, err
}
func (s *Store) appendLocked(fd int, mode Mode, unit AppendInput, result *AppendResult) error {
	sessions, err := openChildDir(fd, "sessions", true)
	if err != nil {
		return err
	}
	defer closeDir(sessions)
	name := unit.SessionID + ".ndjson"
	old, err := readAt(sessions, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	all, err := parseDisk(old)
	if err != nil {
		return err
	}
	seq := uint64(len(all) + 1)
	if len(all) > 0 && time.Now().Unix()-all[0].CreatedAtUnix > int64(s.opts.RetentionDays)*86400 {
		return ErrTranscriptRetentionExceeded
	}
	created := nextRecordTime(all)
	content := unit.RawInput + "\n" + unit.RawOutput
	preview := redact.ExtractDeterministicSummary(content)
	if mode == ModeSummary {
		content = preview
	}
	plain := Record{SessionID: unit.SessionID, Seq: seq, CreatedAtUnix: created, Mode: mode, Preview: preview, Content: content, Incomplete: unit.Incomplete, Encrypted: s.opts.Cipher.Encrypted()}
	b, _ := json.Marshal(plain) // Fixed scalar fields cannot fail marshaling.
	b, err = redact.RedactFinalBytes(b)
	if err != nil {
		return err
	}
	if err = redact.VerifyCleanFinalBytes(b); err != nil {
		return err
	}
	if err = json.Unmarshal(b, &plain); err != nil {
		return redact.ErrRedactionFailed
	}
	preview = plain.Preview
	payload, err := s.opts.Cipher.Encrypt(unit.SessionID, seq, b)
	if err != nil {
		return err
	}
	if s.opts.Cipher.Encrypted() {
		preview = ""
	}
	disk := diskRecord{SessionID: unit.SessionID, Seq: seq, CreatedAtUnix: created, Mode: mode, Preview: preview, Incomplete: unit.Incomplete, Encrypted: s.opts.Cipher.Encrypted(), Payload: base64.StdEncoding.EncodeToString(payload)}
	line, _ := json.Marshal(disk) // Fixed scalar fields cannot fail marshaling.
	line = append(line, '\n')
	total, err := s.workspaceBytes(sessions)
	if err != nil {
		return err
	}
	if int64(len(old)+len(line)) > s.opts.MaxSessionBytes || total+int64(len(line)) > s.opts.MaxWorkspaceBytes {
		return ErrTranscriptCapExceeded
	}
	if err = writeAtomicAt(sessions, name, append(old, line...)); err != nil {
		return err
	}
	result.Persisted = true
	result.Seq = seq
	return nil
}
func (s *Store) SnapshotSummary() (Summary, error) {
	cfg, err := s.configReadOnly()
	if err != nil {
		return Summary{}, err
	}
	out := Summary{ConfiguredMode: cfg.Mode, EffectiveMode: cfg.Mode, CapBytes: s.opts.MaxWorkspaceBytes, Encrypted: s.opts.Cipher.Encrypted(), StatusNotice: cfg.LastDropNotice}
	if cfg.ForceNone || os.Getenv("TONGTOU_TRANSCRIPT_FORCE_NONE") == "1" {
		out.EffectiveMode = ModeNone
		out.ForcedNoneReason = "workspace policy"
	}
	records, total, quarantined, err := s.readSessions("", true)
	if err != nil {
		return Summary{}, err
	}
	out.QuarantinedCount = quarantined
	if len(records) == 0 && quarantined == 0 {
		return out, nil
	}
	seen := map[string]bool{}
	for _, r := range records {
		seen[r.SessionID] = true
		out.RecentEntries = append(out.RecentEntries, EntrySummary{SessionID: r.SessionID, Seq: r.Seq, Preview: r.Preview, Incomplete: r.Incomplete, CreatedAtUnix: r.CreatedAtUnix})
		if time.Now().Unix()-r.CreatedAtUnix > int64(s.opts.RetentionDays)*86400 {
			out.RetentionBlocked = true
		}
	}
	out.HistoryPresent = true
	out.SessionCount = len(seen)
	sortRecentEntries(out.RecentEntries)
	if len(out.RecentEntries) > 10 {
		out.RecentEntries = out.RecentEntries[len(out.RecentEntries)-10:]
	}
	out.TotalBytes = total
	out.CapReached = out.TotalBytes >= s.opts.MaxWorkspaceBytes
	if out.CapReached {
		out.StatusNotice = "capacity reached; export or purge"
	} else if out.RetentionBlocked {
		out.StatusNotice = "retention limit reached; export or purge"
	} else if quarantined > 0 {
		out.StatusNotice = fmt.Sprintf("%d historical record(s) quarantined by redaction policy", quarantined)
	}
	return out, nil
}
func (s *Store) Export(session, out string) (string, error) {
	if session != "" && !validID(session) {
		return "", fmt.Errorf("invalid session ID")
	}
	if (filepath.IsAbs(out) && filepath.Dir(out) != filepath.Join(s.opts.StateDir, s.opts.Subdir, "exports")) || (!filepath.IsAbs(out) && filepath.Base(out) != out) {
		return "", fmt.Errorf("export path outside transcript exports")
	}
	name := filepath.Base(out)
	if !validFilename(name) {
		return "", fmt.Errorf("invalid export filename")
	}
	fd, err := s.openDir(true)
	if err != nil {
		return "", err
	}
	defer closeDir(fd)
	var path string
	err = withLock(fd, func() error {
		records, err := s.Show(session)
		if err != nil {
			return err
		}
		var output []byte
		for _, r := range records {
			b, _ := json.Marshal(r) // Fixed scalar fields cannot fail marshaling.
			output = append(output, b...)
			output = append(output, '\n')
		}
		output, err = redact.RedactFinalBytes(output)
		if err != nil {
			return err
		}
		if err = redact.VerifyCleanFinalBytes(output); err != nil {
			return err
		}
		exports, err := openChildDir(fd, "exports", true)
		if err != nil {
			return err
		}
		defer closeDir(exports)
		if err = writeAtomicWithMode(exports, name, output, true); err != nil {
			return err
		}
		path = filepath.Join(s.opts.StateDir, s.opts.Subdir, "exports", name)
		return nil
	})
	return path, err
}
func (s *Store) PurgePreview(opts PurgeOptions) (PurgePreviewResult, error) {
	if opts.SessionID != "" && !validID(opts.SessionID) {
		return PurgePreviewResult{}, fmt.Errorf("invalid session ID")
	}
	fd, err := s.openDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return PurgePreviewResult{ScopeDigest: hex.EncodeToString(sha256.New().Sum(nil))}, nil
	}
	if err != nil {
		return PurgePreviewResult{}, err
	}
	defer closeDir(fd)
	sessions, err := openChildDir(fd, "sessions", false)
	if errors.Is(err, os.ErrNotExist) {
		return PurgePreviewResult{ScopeDigest: hex.EncodeToString(sha256.New().Sum(nil))}, nil
	}
	if err != nil {
		return PurgePreviewResult{}, err
	}
	defer closeDir(sessions)
	return previewAt(sessions, opts.SessionID)
}
func previewAt(fd int, session string) (PurgePreviewResult, error) {
	names, err := listNamesAt(fd)
	if err != nil {
		return PurgePreviewResult{}, err
	}
	sort.Strings(names)
	h := sha256.New()
	var result PurgePreviewResult
	for _, name := range names {
		if !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		id := strings.TrimSuffix(name, ".ndjson")
		if !validID(id) {
			return PurgePreviewResult{}, ErrCorruptTranscriptRecord
		}
		if session != "" && session != id {
			continue
		}
		data, err := readAt(fd, name)
		if err != nil {
			return PurgePreviewResult{}, err
		}
		rows, err := parseDisk(data)
		if err != nil {
			return PurgePreviewResult{}, err
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(h, "%s|%d|%x\n", name, len(data), sum)
		result.Targets = append(result.Targets, PurgeTarget{SessionID: id, Count: len(rows), Bytes: int64(len(data))})
	}
	result.ScopeDigest = hex.EncodeToString(h.Sum(nil))
	return result, nil
}
func (s *Store) Purge(opts PurgeOptions) (PurgeResult, error) {
	if !opts.Confirm {
		return PurgeResult{}, ErrPurgeConfirmRequired
	}
	if opts.ExpectedScopeDigest == "" {
		return PurgeResult{}, ErrPurgePreviewRequired
	}
	if opts.SessionID != "" && !validID(opts.SessionID) {
		return PurgeResult{}, fmt.Errorf("invalid session ID")
	}
	fd, err := s.openDir(false)
	if err != nil {
		return PurgeResult{}, err
	}
	defer closeDir(fd)
	var result PurgeResult
	err = withLock(fd, func() error {
		sessions, err := openChildDir(fd, "sessions", false)
		if err != nil {
			return err
		}
		defer closeDir(sessions)
		preview, err := previewAt(sessions, opts.SessionID)
		if err != nil {
			return err
		}
		if preview.ScopeDigest != opts.ExpectedScopeDigest {
			return ErrPurgeScopeChanged
		}
		for _, target := range preview.Targets {
			if err := unlinkAt(sessions, target.SessionID+".ndjson"); err != nil {
				return err
			}
			result.Deleted++
		}
		result.Notice = "Time Machine / OS snapshots cannot be guaranteed physically erased"
		return nil
	})
	return result, err
}

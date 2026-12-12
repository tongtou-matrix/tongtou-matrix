package observe

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"unicode/utf8"
)

// FileStore holds no cached authority. Every operation replays the entire
// journal under the same exclusive lock that protects its optional append.
// The hash chain checks internal consistency. Detecting rollback to a valid
// prefix requires a separately retained chain head.
type FileStore struct{ dir string }

var _ ObserveStore = (*FileStore)(nil)

const maxAuditLine = 1 << 20

type auditLine struct {
	Task  TaskRecord      `json:"task"`
	Event EventRecord     `json:"event"`
	Entry AuditChainEntry `json:"entry"`
}

// NewFileStore takes an existing private state directory. Create the journal
// only here, so losing the file during use never silently resets a live store.
func NewFileStore(stateDir string) (*FileStore, error) {
	if !filepath.IsAbs(stateDir) || filepath.Clean(stateDir) != stateDir {
		return nil, errors.New("clean absolute audit directory required")
	}
	f, err := openLockedAudit(stateDir, true)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return &FileStore{dir: stateDir}, nil
}

// The inline task is the event body. Its digest binds every task field into
// hashAuditEntry without changing the V1 hash domain.
func taskDigest(task TaskRecord) string {
	b, _ := json.Marshal(task)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (line auditLine) valid(raw []byte, seq int64, previous string) bool {
	event, entry := line.Event, line.Entry
	if line.Task.TaskID == "" || event.TaskID != line.Task.TaskID || event.BodySHA != taskDigest(line.Task) {
		return false
	}
	if event.Seq != seq || entry.EventSeq != seq || entry.ChainSeq != seq || entry.PrevHash != previous {
		return false
	}
	// Require the exact wire representation including delimiters and key
	// spelling. JSON decoding alone tolerates aliases, whitespace and extras.
	canonical, err := json.Marshal(line)
	return err == nil && bytes.Equal(raw, canonical) && entry.EntryHash == hashAuditEntry(entry, event)
}

func auditSplit(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

func replayAudit(r io.Reader) (*MemoryObserveStore, error) {
	view := NewMemoryObserveStore()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxAuditLine)
	scanner.Split(auditSplit)
	prev := ""
	for scanner.Scan() {
		var line auditLine
		raw := scanner.Bytes()
		seq := int64(len(view.events)) + 1
		if json.Unmarshal(raw, &line) != nil || !line.valid(raw, seq, prev) {
			return view, fmt.Errorf("audit chain mismatch at %d", seq)
		}
		view.tasks[line.Task.TaskID] = line.Task
		view.events = append(view.events, line.Event)
		view.chain = append(view.chain, line.Entry)
		prev = line.Entry.EntryHash
	}
	if err := scanner.Err(); err != nil {
		return view, fmt.Errorf("read audit line %d: %w", len(view.events)+1, err)
	}
	return view, nil
}

// Append stores one task update, event and chain entry as one synced line.
// The caller supplies metadata only, never raw prompts or credentials.
func (s *FileStore) Append(task TaskRecord, kind, actor, payload string) (EventRecord, error) {
	if task.TaskID == "" || kind == "" {
		return EventRecord{}, errors.New("audit task and event kind required")
	}
	for _, field := range []string{task.TaskID, task.LeadSeat, task.State, task.StageID, kind, actor, payload} {
		if len(field) > maxAuditLine || !utf8.ValidString(field) {
			return EventRecord{}, errors.New("invalid audit field")
		}
	}
	f, err := openLockedAudit(s.dir, false)
	if err != nil {
		return EventRecord{}, err
	}
	defer f.Close()
	view, err := replayAudit(f)
	if err != nil {
		return EventRecord{}, err
	}
	view.PutTask(task)
	event, err := view.AppendEventAndAudit(task.TaskID, kind, actor, payload, "task", taskDigest(task))
	if err != nil {
		return EventRecord{}, err
	}
	line := auditLine{Task: task, Event: event, Entry: view.chain[len(view.chain)-1]}
	b, err := json.Marshal(line)
	if err != nil || len(b) >= maxAuditLine {
		return EventRecord{}, errors.New("invalid or oversized audit line")
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return EventRecord{}, err
	}
	if err := f.Sync(); err != nil {
		return EventRecord{}, err
	}
	return event, nil
}

// Snapshot gives callers a consistent, detached view for multi-query reads.
func (s *FileStore) Snapshot() (*MemoryObserveStore, error) {
	view, err := s.read()
	if err != nil {
		return nil, err
	}
	return view, nil
}

func (s *FileStore) read() (*MemoryObserveStore, error) {
	f, err := openLockedAudit(s.dir, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return replayAudit(f)
}

func (s *FileStore) VerifiedAuditSnapshot() ([]AuditChainEntry, int, error) {
	view, err := s.read()
	if view == nil {
		return nil, 0, err
	}
	// Only the verified prefix may be returned on a broken chain.
	return view.chain, len(view.chain), err
}

func (s *FileStore) VerifyAuditChain() (int, error) {
	_, n, err := s.VerifiedAuditSnapshot()
	return n, err
}

func (s *FileStore) GetTask(id string) (TaskRecord, error) {
	view, err := s.Snapshot()
	if err != nil {
		return TaskRecord{}, err
	}
	return view.GetTask(id)
}

func (s *FileStore) ListTasks() ([]TaskRecord, error) {
	view, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	return view.ListTasks()
}

func (s *FileStore) ListEvents(id string, limit int) ([]EventRecord, error) {
	view, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	return view.ListEvents(id, limit)
}

// No writers for these record types exist in the local journal.
func (s *FileStore) ListLeasesByTask(string) ([]LeaseRecord, error) {
	return s.ListLeases()
}

func (s *FileStore) ListLeases() ([]LeaseRecord, error) {
	_, err := s.VerifyAuditChain()
	return []LeaseRecord{}, err
}

func (s *FileStore) ListApprovals(string) ([]ApprovalRecord, error) {
	_, err := s.VerifyAuditChain()
	return []ApprovalRecord{}, err
}

func (s *FileStore) ListFileLocks(string) ([]FileLock, error) {
	_, err := s.VerifyAuditChain()
	return []FileLock{}, err
}

func (s *FileStore) ListCouncilVerdicts(string) ([]CouncilVerdictRecord, error) {
	_, err := s.VerifyAuditChain()
	return []CouncilVerdictRecord{}, err
}

func (s *FileStore) ListExternalActions(string) ([]ExternalActionRecord, error) {
	_, err := s.VerifyAuditChain()
	return []ExternalActionRecord{}, err
}

// EventLog returns the ordered event metadata for a detached journal snapshot.
func (s *MemoryObserveStore) EventLog() []EventRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]EventRecord{}, s.events...)
}

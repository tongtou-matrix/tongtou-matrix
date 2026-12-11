package observe

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// These records contain only fields consumed by observation and diagnostics.
type ApprovalRecord struct{ ApprovalID, TaskID, Status string }
type AuditChainEntry struct {
	ChainSeq, EventSeq  int64
	PrevHash, EntryHash string
}
type CouncilVerdictRecord struct{ TaskID, Verdict string }
type EventRecord struct {
	Seq                                     int64
	TaskID, Kind, Actor, PayloadSummaryJSON string
	BodyRef, BodySHA                        string
}
type FileLock struct{ TaskID, RepoRoot, RelPath, OwnerSeat, WorktreePath string }
type LeaseRecord struct {
	TaskID, PaneID, SessionName, Holder, UIState string
	PanePID, PIDStartUS, LeaseEpoch, UpdatedAt   int64
}
type TaskRecord struct {
	TaskID, State, StageID, LeadSeat string
	SpentMicroUSD, BudgetCapMicroUSD int64
	UnknownCostLocked                bool
}
type ExternalActionRecord struct{ TaskID, ActionID, Phase string }

// ObserveStore is the read-only boundary used by Collector.
type ObserveStore interface {
	GetTask(string) (TaskRecord, error)
	ListTasks() ([]TaskRecord, error)
	ListLeasesByTask(string) ([]LeaseRecord, error)
	ListLeases() ([]LeaseRecord, error)
	ListApprovals(string) ([]ApprovalRecord, error)
	ListFileLocks(string) ([]FileLock, error)
	ListCouncilVerdicts(string) ([]CouncilVerdictRecord, error)
	ListEvents(string, int) ([]EventRecord, error)
	ListExternalActions(string) ([]ExternalActionRecord, error)
	VerifiedAuditSnapshot() ([]AuditChainEntry, int, error)
	VerifyAuditChain() (int, error)
}

type MemoryObserveStore struct {
	mu        sync.RWMutex
	tasks     map[string]TaskRecord
	leases    map[string]LeaseRecord
	approvals map[string]ApprovalRecord
	locks     map[string]FileLock
	verdicts  []CouncilVerdictRecord
	actions   map[string]ExternalActionRecord
	events    []EventRecord
	chain     []AuditChainEntry
}

func NewMemoryObserveStore() *MemoryObserveStore {
	return &MemoryObserveStore{tasks: map[string]TaskRecord{}, leases: map[string]LeaseRecord{}, approvals: map[string]ApprovalRecord{}, locks: map[string]FileLock{}, actions: map[string]ExternalActionRecord{}}
}

func (s *MemoryObserveStore) PutTask(rec TaskRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[rec.TaskID] = rec
}
func (s *MemoryObserveStore) PutLease(rec LeaseRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = time.Now().UnixNano()
	}
	s.leases[rec.PaneID] = rec
}
func (s *MemoryObserveStore) PutApproval(rec ApprovalRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.approvals[rec.ApprovalID] = rec
}
func (s *MemoryObserveStore) PutFileLock(rec FileLock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locks[rec.RepoRoot+"\x00"+rec.RelPath] = rec
}
func (s *MemoryObserveStore) PutCouncilVerdict(rec CouncilVerdictRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verdicts = append(s.verdicts, rec)
}
func (s *MemoryObserveStore) PutExternalAction(rec ExternalActionRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions[rec.ActionID] = rec
}

// AppendEventAndAudit atomically commits an event and its SHA-256 chain entry.
func (s *MemoryObserveStore) AppendEventAndAudit(taskID, kind, actor, payload, bodyRef, bodySHA string) (EventRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[taskID]; !ok {
		return EventRecord{}, fmt.Errorf("task %q not found", taskID)
	}
	event := EventRecord{Seq: int64(len(s.events) + 1), TaskID: taskID, Kind: kind, Actor: actor, PayloadSummaryJSON: payload, BodyRef: bodyRef, BodySHA: bodySHA}
	entry := AuditChainEntry{ChainSeq: int64(len(s.chain) + 1), EventSeq: event.Seq}
	if len(s.chain) > 0 {
		entry.PrevHash = s.chain[len(s.chain)-1].EntryHash
	}
	entry.EntryHash = hashAuditEntry(entry, event)
	s.events, s.chain = append(s.events, event), append(s.chain, entry)
	return event, nil
}

func hashAuditEntry(entry AuditChainEntry, event EventRecord) string {
	raw, _ := json.Marshal(struct {
		Domain        string
		Seq, EventSeq int64
		PrevHash      string
		Event         EventRecord
	}{
		Domain: "TONGTOU_AUDIT_CHAIN_V1", Seq: entry.ChainSeq, EventSeq: entry.EventSeq, PrevHash: entry.PrevHash, Event: event,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *MemoryObserveStore) GetTask(id string) (TaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	task, ok := s.tasks[id]
	if !ok {
		return TaskRecord{}, fmt.Errorf("task %q not found", id)
	}
	return task, nil
}
func (s *MemoryObserveStore) ListTasks() ([]TaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]TaskRecord, 0, len(s.tasks))
	for _, task := range s.tasks {
		out = append(out, task)
	}
	return out, nil
}
func (s *MemoryObserveStore) ListLeasesByTask(id string) ([]LeaseRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []LeaseRecord
	for _, rec := range s.leases {
		if rec.TaskID == id {
			out = append(out, rec)
		}
	}
	return out, nil
}
func (s *MemoryObserveStore) ListLeases() ([]LeaseRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]LeaseRecord, 0, len(s.leases))
	for _, rec := range s.leases {
		out = append(out, rec)
	}
	return out, nil
}
func (s *MemoryObserveStore) ListApprovals(id string) ([]ApprovalRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ApprovalRecord
	for _, rec := range s.approvals {
		if rec.TaskID == id {
			out = append(out, rec)
		}
	}
	return out, nil
}
func (s *MemoryObserveStore) ListFileLocks(id string) ([]FileLock, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []FileLock
	for _, rec := range s.locks {
		if rec.TaskID == id {
			out = append(out, rec)
		}
	}
	return out, nil
}
func (s *MemoryObserveStore) ListCouncilVerdicts(id string) ([]CouncilVerdictRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []CouncilVerdictRecord
	for _, rec := range s.verdicts {
		if rec.TaskID == id {
			out = append(out, rec)
		}
	}
	return out, nil
}
func (s *MemoryObserveStore) ListExternalActions(id string) ([]ExternalActionRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ExternalActionRecord
	for _, rec := range s.actions {
		if rec.TaskID == id {
			out = append(out, rec)
		}
	}
	return out, nil
}
func (s *MemoryObserveStore) ListEvents(id string, limit int) ([]EventRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []EventRecord
	for _, rec := range s.events {
		if rec.TaskID == id {
			out = append(out, rec)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (s *MemoryObserveStore) ListAuditChain(limit int) ([]AuditChainEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.chain) {
		limit = len(s.chain)
	}
	return append([]AuditChainEntry(nil), s.chain[:limit]...), nil
}

// VerifiedAuditSnapshot returns copied entries and their verification result
// from one lock acquisition, so a concurrent append cannot split the report.
func (s *MemoryObserveStore) VerifiedAuditSnapshot() ([]AuditChainEntry, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := append([]AuditChainEntry(nil), s.chain...)
	count, err := s.verifyAuditChainLocked()
	return entries, count, err
}
func (s *MemoryObserveStore) VerifyAuditChain() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.verifyAuditChainLocked()
}
func (s *MemoryObserveStore) verifyAuditChainLocked() (int, error) {
	if len(s.chain) != len(s.events) {
		return 0, errors.New("audit event count mismatch")
	}
	prev := ""
	for i, entry := range s.chain {
		if entry.ChainSeq != int64(i+1) || entry.EventSeq != s.events[i].Seq || entry.PrevHash != prev || entry.EntryHash != hashAuditEntry(entry, s.events[i]) {
			return i, fmt.Errorf("audit chain mismatch at %d", i+1)
		}
		prev = entry.EntryHash
	}
	return len(s.chain), nil
}

var _ ObserveStore = (*MemoryObserveStore)(nil)

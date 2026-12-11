package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"sync"
)

var (
	ErrQuotaWindowExceeded   = errors.New("quota window exceeded")
	ErrRelaySharedCredential = errors.New("relay credential belongs to another seat")
	ErrRelayACKReplayed      = errors.New("relay ACK already consumed")
	ErrStageConflict         = errors.New("external action stage conflict")
	ErrDispatchNotFound      = errors.New("dispatch record not found")
)

type DispatchTask struct {
	ID                string
	State             string
	BudgetMicroUSD    int64
	ReservedMicroUSD  int64
	SpentMicroUSD     int64
	UnknownCostLocked bool
}
type EgressGrant struct {
	GrantID, TaskID, Destination, Protocol, MaxDataClass string
	ExpiresAtUnix                                        int64
	Revoked                                              bool
}
type DispatchEvent struct {
	TaskID, Kind, Actor, Detail string
	Hash                        [32]byte
}
type ExternalAction struct {
	ID, TaskID, Seat, Kind, IdempotencyKey, Phase string
	ReservedMicroUSD                              int64
	DispatchCount                                 int
	Grant                                         DispatchGrant
}

// QuotaOverride is created only after Dispatcher verifies the Owner ACK.
type QuotaOverride struct {
	approvalID string
	validated  bool
}

func (o QuotaOverride) ApprovalID() string {
	if o.validated {
		return o.approvalID
	}
	return ""
}

// DispatchStore is the dispatcher's complete persistence boundary. An embedding
// application may implement it with durable storage without importing it here.
type DispatchStore interface {
	GetTask(string) (DispatchTask, error)
	AppendEventAndAudit(string, string, string, string, string, string) (DispatchEvent, error)
	RevokeEgressGrantContext(context.Context, string, string, int64) error
	GetActiveEgressGrant(string, int64) (EgressGrant, error)
	PrepareExternalActionStrictTx(string, string, string, string, string, int64, ...DispatchGrant) error
	PrepareExternalActionWithRelayCredTx(string, string, string, string, string, int64, string, bool, ...DispatchGrant) error
	PrepareExternalActionWithQuotaTx(string, string, string, string, string, int64, string, int64, int64, int, int64, int64, QuotaOverride, ...DispatchGrant) (ExternalAction, error)
	AbortPreparedActionTx(string) error
	MarkExternalDispatchedStrict(string, string, bool) error
	MarkExternalIndeterminate(string, string) error
	SettleSubscriptionQuotaTx(string, string) error
	SettleBudgetTx(string, int64, bool) error
	ConsumeRelayACKTx(string, string, string, string) error
	CheckRelayCredSeat(string, string, string, bool) error
}

type quotaUsage struct {
	start         int64
	calls, tokens int64
}

// MemoryDispatchStore keeps all action and quota transitions under one mutex.
// Its lifetime is that of the instance; callers needing restart durability supply
// a durable DispatchStore implementation.
type MemoryDispatchStore struct {
	mu          sync.Mutex
	tasks       map[string]DispatchTask
	grants      map[string]EgressGrant
	actions     map[string]ExternalAction
	idempotency map[string]string
	acks        map[string]bool
	credentials map[string]string
	quotas      map[string]quotaUsage
	overrides   map[string]bool
	events      []DispatchEvent
}

func NewMemoryDispatchStore() *MemoryDispatchStore {
	return &MemoryDispatchStore{tasks: map[string]DispatchTask{}, grants: map[string]EgressGrant{}, actions: map[string]ExternalAction{}, idempotency: map[string]string{}, acks: map[string]bool{}, credentials: map[string]string{}, quotas: map[string]quotaUsage{}, overrides: map[string]bool{}}
}
func (m *MemoryDispatchStore) CreateTask(id, _, _, _ string, budget int64, _, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == "" || budget < 0 || m.tasks[id].ID != "" {
		return ErrStageConflict
	}
	m.tasks[id] = DispatchTask{ID: id, State: "ACTIVE", BudgetMicroUSD: budget}
	return nil
}
func (m *MemoryDispatchStore) GetTask(id string) (DispatchTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return t, ErrDispatchNotFound
	}
	return t, nil
}
func (m *MemoryDispatchStore) AppendEventAndAudit(task, kind, actor, detail, _, _ string) (DispatchEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[task]; !ok {
		return DispatchEvent{}, ErrDispatchNotFound
	}
	e := m.appendEvent(DispatchEvent{TaskID: task, Kind: kind, Actor: actor, Detail: detail})
	return e, nil
}
func (m *MemoryDispatchStore) ListEvents(task string, _ int64) ([]DispatchEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DispatchEvent
	for _, e := range m.events {
		if e.TaskID == task {
			out = append(out, e)
		}
	}
	return out, nil
}
func (m *MemoryDispatchStore) reserve(id, task, seat, kind, key string, cost int64, grants []DispatchGrant) error {
	t, ok := m.tasks[task]
	if !ok || t.State != "ACTIVE" || t.UnknownCostLocked || id == "" || key == "" || cost < 0 {
		return ErrStageConflict
	}
	if _, ok := m.actions[id]; ok {
		return ErrStageConflict
	}
	if _, ok := m.idempotency[task+"\x00"+key]; ok {
		return ErrStageConflict
	}
	if t.SpentMicroUSD < 0 || t.SpentMicroUSD > t.BudgetMicroUSD || t.ReservedMicroUSD < 0 || t.ReservedMicroUSD > t.BudgetMicroUSD-t.SpentMicroUSD || cost > t.BudgetMicroUSD-t.SpentMicroUSD-t.ReservedMicroUSD {
		return ErrStageConflict
	}
	grant, err := m.boundGrant(task, grants)
	if err != nil {
		return err
	}
	t.ReservedMicroUSD += cost
	m.tasks[task] = t
	m.actions[id] = ExternalAction{ID: id, TaskID: task, Seat: seat, Kind: kind, IdempotencyKey: key, Phase: "prepared", ReservedMicroUSD: cost, Grant: grant}
	m.idempotency[task+"\x00"+key] = id
	return nil
}
func (m *MemoryDispatchStore) PrepareExternalActionStrictTx(id, task, seat, kind, key string, cost int64, grant ...DispatchGrant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reserve(id, task, seat, kind, key, cost, grant)
}
func (m *MemoryDispatchStore) PrepareExternalActionWithQuotaTx(id, task, seat, kind, key string, cost int64, route string, tokens, window int64, maxCalls int, maxTokens, now int64, override QuotaOverride, grant ...DispatchGrant) (ExternalAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if window <= 0 || maxCalls <= 0 || maxTokens <= 0 || tokens < 0 {
		return ExternalAction{}, ErrQuotaWindowExceeded
	}
	qkey := task + "\x00" + seat + "\x00" + route
	q := m.quotas[qkey]
	if q.start == 0 || now-q.start >= window {
		q = quotaUsage{start: now}
	}
	if q.calls == math.MaxInt64 || q.tokens > math.MaxInt64-tokens {
		return ExternalAction{}, ErrQuotaWindowExceeded
	}
	approvalID := override.ApprovalID()
	if approvalID == "" && (q.calls >= int64(maxCalls) || q.tokens > maxTokens || tokens > maxTokens-q.tokens) {
		return ExternalAction{}, ErrQuotaWindowExceeded
	}
	if approvalID != "" && m.overrides[approvalID] {
		return ExternalAction{}, ErrQuotaWindowExceeded
	}
	if err := m.reserve(id, task, seat, kind, key, cost, grant); err != nil {
		return ExternalAction{}, err
	}
	q.calls++
	q.tokens += tokens
	m.quotas[qkey] = q
	if approvalID != "" {
		m.overrides[approvalID] = true
	}
	return m.actions[id], nil
}
func (m *MemoryDispatchStore) AbortPreparedActionTx(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actions[id]
	if !ok {
		return ErrDispatchNotFound
	}
	if a.Phase != "prepared" {
		return ErrStageConflict
	}
	t := m.tasks[a.TaskID]
	t.ReservedMicroUSD -= a.ReservedMicroUSD
	m.tasks[a.TaskID] = t
	a.ReservedMicroUSD = 0
	a.Phase = "aborted"
	m.actions[id] = a
	return nil
}
func (m *MemoryDispatchStore) MarkExternalDispatchedStrict(id, _ string, network bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actions[id]
	if !ok {
		return ErrDispatchNotFound
	}
	if a.Phase != "prepared" {
		return ErrStageConflict
	}
	t := m.tasks[a.TaskID]
	if t.State != "ACTIVE" || t.UnknownCostLocked {
		return ErrStageConflict
	}
	if network && a.Grant.ID == "" {
		return ErrNetworkGrantRequired
	}
	if a.Grant.ID != "" {
		if err := m.checkBoundGrant(a.TaskID, a.Grant); err != nil {
			return err
		}
	}
	a.Phase = "dispatched"
	a.DispatchCount++
	m.actions[id] = a
	return nil
}
func (m *MemoryDispatchStore) MarkExternalIndeterminate(id, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actions[id]
	if !ok {
		return ErrDispatchNotFound
	}
	if a.Phase != "dispatched" {
		return ErrStageConflict
	}
	a.Phase = "indeterminate"
	m.actions[id] = a
	t := m.tasks[a.TaskID]
	t.UnknownCostLocked = true
	m.tasks[a.TaskID] = t
	return nil
}
func (m *MemoryDispatchStore) SettleSubscriptionQuotaTx(id, _ string) error {
	return m.SettleBudgetTx(id, 0, true)
}
func (m *MemoryDispatchStore) SettleBudgetTx(id string, actual int64, known bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actions[id]
	if !ok {
		return ErrDispatchNotFound
	}
	if a.Phase != "dispatched" && a.Phase != "prepared" {
		return ErrStageConflict
	}
	t := m.tasks[a.TaskID]
	t.ReservedMicroUSD -= a.ReservedMicroUSD
	if known {
		if actual < 0 || t.SpentMicroUSD < 0 || t.SpentMicroUSD > t.BudgetMicroUSD || t.ReservedMicroUSD < 0 || t.ReservedMicroUSD > t.BudgetMicroUSD-t.SpentMicroUSD || actual > t.BudgetMicroUSD-t.SpentMicroUSD-t.ReservedMicroUSD {
			return ErrStageConflict
		}
		t.SpentMicroUSD += actual
		a.Phase = "receipt"
	} else {
		t.UnknownCostLocked = true
		a.Phase = "indeterminate"
	}
	a.ReservedMicroUSD = 0
	m.tasks[a.TaskID] = t
	m.actions[id] = a
	return nil
}
func (m *MemoryDispatchStore) ReserveBudgetTx(task, id, seat, kind, key string, cost int64) error {
	return m.PrepareExternalActionStrictTx(id, task, seat, kind, key, cost)
}
func (m *MemoryDispatchStore) GetExternalAction(id string) (ExternalAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.actions[id]
	if !ok {
		return a, ErrDispatchNotFound
	}
	return a, nil
}
func (m *MemoryDispatchStore) ListExternalActions(task string) ([]ExternalAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ExternalAction
	for _, a := range m.actions {
		if a.TaskID == task {
			out = append(out, a)
		}
	}
	return out, nil
}

var _ DispatchStore = (*MemoryDispatchStore)(nil)

func (m *MemoryDispatchStore) appendEvent(e DispatchEvent) DispatchEvent {
	var previous [32]byte
	if len(m.events) != 0 {
		previous = m.events[len(m.events)-1].Hash
	}
	payload, _ := json.Marshal([]string{e.TaskID, e.Kind, e.Actor, e.Detail})
	e.Hash = sha256.Sum256(append(previous[:], payload...))
	m.events = append(m.events, e)
	return e
}

func (m *MemoryDispatchStore) VerifyAuditChain() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var previous [32]byte
	for i, e := range m.events {
		payload, _ := json.Marshal([]string{e.TaskID, e.Kind, e.Actor, e.Detail})
		if sha256.Sum256(append(previous[:], payload...)) != e.Hash {
			return i, ErrStageConflict
		}
		previous = e.Hash
	}
	return len(m.events), nil
}

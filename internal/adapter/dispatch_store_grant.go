package adapter

import (
	"context"
	"strings"
	"time"
)

// DispatchGrant binds an action to the exact network authorization checked by
// Dispatcher. The memory ledger checks it again while marking the action sent.
type DispatchGrant struct {
	ID, Destination, DataClass string
}

func (m *MemoryDispatchStore) boundGrant(task string, grants []DispatchGrant) (DispatchGrant, error) {
	if len(grants) > 1 {
		return DispatchGrant{}, ErrStageConflict
	}
	if len(grants) == 0 {
		return DispatchGrant{}, nil
	}
	g := grants[0]
	if g.ID == "" {
		if g.Destination != "" || g.DataClass != "" {
			return DispatchGrant{}, ErrNetworkGrantRequired
		}
		return g, nil
	}
	if err := m.checkBoundGrant(task, g); err != nil {
		return DispatchGrant{}, err
	}
	return g, nil
}

// The caller holds m.mu. Grant revocation and action send marking share this lock.
func (m *MemoryDispatchStore) checkBoundGrant(task string, binding DispatchGrant) error {
	g, ok := m.grants[binding.ID]
	if !ok || g.Revoked || g.ExpiresAtUnix <= time.Now().Unix() || g.TaskID != task ||
		g.Destination != binding.Destination || !strings.HasPrefix(g.Destination, g.Protocol+"://") {
		return ErrNetworkGrantRequired
	}
	rank := map[string]int{"P0": 0, "P1": 1, "P2": 2}
	allowed, validGrant := rank[g.MaxDataClass]
	actual, validClass := rank[binding.DataClass]
	if !validGrant || !validClass || actual > allowed {
		return ErrNetworkGrantRequired
	}
	return nil
}

func (m *MemoryDispatchStore) AddEgressGrant(g EgressGrant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g.GrantID == "" || g.TaskID == "" || m.grants[g.GrantID].GrantID != "" {
		return ErrStageConflict
	}
	m.grants[g.GrantID] = g
	return nil
}
func (m *MemoryDispatchStore) GetActiveEgressGrant(id string, now int64) (EgressGrant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[id]
	if !ok || g.Revoked || g.ExpiresAtUnix <= now {
		return EgressGrant{}, ErrDispatchNotFound
	}
	return g, nil
}
func (m *MemoryDispatchStore) RevokeEgressGrantContext(ctx context.Context, id, _ string, _ int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[id]
	if !ok {
		return ErrDispatchNotFound
	}
	g.Revoked = true
	m.grants[id] = g
	return nil
}

func (m *MemoryDispatchStore) bindCredential(task, fp, seat string, shared bool) error {
	if fp == "" || shared {
		return ErrRelaySharedCredential
	}
	k := task + "\x00" + fp
	old := m.credentials[k]
	if old != "" && old != seat {
		return ErrRelaySharedCredential
	}
	if old == "" {
		m.credentials[k] = seat
	}
	return nil
}
func (m *MemoryDispatchStore) BindRelayCredSeatTx(task, fp, seat string, shared bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bindCredential(task, fp, seat, shared)
}
func (m *MemoryDispatchStore) CheckRelayCredSeat(task, fp, seat string, shared bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.credentials[task+"\x00"+fp]
	if shared || old != "" && old != seat {
		return ErrRelaySharedCredential
	}
	return nil
}
func (m *MemoryDispatchStore) PrepareExternalActionWithRelayCredTx(id, task, seat, kind, key string, cost int64, fp string, shared bool, grant ...DispatchGrant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkCredentialUnlocked(task, fp, seat, shared); err != nil {
		return err
	}
	if err := m.reserve(id, task, seat, kind, key, cost, grant); err != nil {
		return err
	}
	return m.bindCredential(task, fp, seat, shared)
}
func (m *MemoryDispatchStore) checkCredentialUnlocked(task, fp, seat string, shared bool) error {
	if fp == "" || shared {
		return ErrRelaySharedCredential
	}
	old := m.credentials[task+"\x00"+fp]
	if old != "" && old != seat {
		return ErrRelaySharedCredential
	}
	return nil
}
func (m *MemoryDispatchStore) ConsumeRelayACKTx(approval, task, seat, digest string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if approval == "" || task == "" || seat == "" || digest == "" {
		return ErrStageConflict
	}
	key := approval
	if m.acks[key] {
		return ErrRelayACKReplayed
	}
	m.acks[key] = true
	m.appendEvent(DispatchEvent{TaskID: task, Kind: "relay.ack.consumed", Actor: seat, Detail: digest})
	return nil
}
func (m *MemoryDispatchStore) CountRelayCredBindings(task string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for key := range m.credentials {
		if len(key) > len(task) && key[:len(task)+1] == task+"\x00" {
			n++
		}
	}
	return n, nil
}

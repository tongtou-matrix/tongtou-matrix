package ipc

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var ErrTreeQuarantined = errors.New("process tree quarantined: exit unconfirmed")

// TreeScope uses canonical workspace paths. A missing seat never matches
// another missing seat. Ancestors and descendants share a write boundary.
type TreeScope struct {
	Workspace string
	Seat      string
	// LogicalSeat binds an owner, thread and role. Legacy launches lack
	// this identity and conservatively overlap every seat of the same CLI.
	LogicalSeat [32]byte
}

func (s TreeScope) overlaps(other TreeScope) bool {
	if s.Seat != "" && s.Seat == other.Seat && (s.LogicalSeat == other.LogicalSeat ||
		s.LogicalSeat == [32]byte{} || other.LogicalSeat == [32]byte{}) {
		return true
	}
	a, b := s.Workspace, other.Workspace
	if a == "" || b == "" {
		return false
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(a+sep, strings.TrimSuffix(b, sep)+sep) ||
		strings.HasPrefix(b+sep, strings.TrimSuffix(a, sep)+sep)
}

// The channel is the unique, stable reference to one runtime's leader
// observation. Neither PID reuse nor a replay of a completed lease suffices.
type TreeIdentity struct {
	PID        int
	Birth      int64
	Handle     <-chan struct{}
	Generation uint64
}

type TreeRegistry struct {
	mu         sync.Mutex
	next       uint64
	active     map[uint64]*TreeLease
	quarantine map[TreeScope]TreeIdentity
}

type TreeLease struct {
	registry   *TreeRegistry
	scope      TreeScope
	generation uint64
	id         TreeIdentity
	draining   chan struct{}
}

// Reserve checks for quarantine before spawning. New work waits for overlapping
// shutdowns, without serializing healthy concurrent readers or disjoint jobs.
func (r *TreeRegistry) Reserve(ctx context.Context, scope TreeScope) (*TreeLease, error) {
	for {
		r.mu.Lock()
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		if r.blocked(scope) {
			r.mu.Unlock()
			return nil, ErrTreeQuarantined
		}
		wait := r.draining(scope)
		if wait == nil {
			if r.active == nil {
				r.active = make(map[uint64]*TreeLease)
			}
			r.next++
			l := &TreeLease{registry: r, scope: scope, generation: r.next}
			r.active[l.generation] = l
			r.mu.Unlock()
			return l, nil
		}
		r.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (r *TreeRegistry) draining(scope TreeScope) <-chan struct{} {
	for _, l := range r.active {
		if l.draining != nil && l.scope.overlaps(scope) {
			return l.draining
		}
	}
	return nil
}

func (r *TreeRegistry) blocked(scope TreeScope) bool {
	for q := range r.quarantine {
		if q.overlaps(scope) {
			return true
		}
	}
	return false
}

func (r *TreeRegistry) Quarantined(scope TreeScope) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blocked(scope)
}

func (l *TreeLease) Bind(pid int, birth int64, handle <-chan struct{}) TreeIdentity {
	r := l.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[l.generation] != l || l.id.Generation != 0 || l.draining != nil {
		return TreeIdentity{}
	}
	l.id = TreeIdentity{pid, birth, handle, l.generation}
	return l.id
}

func (l *TreeLease) Matches(id TreeIdentity) bool {
	r := l.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[l.generation] == l && id == l.id && id.Generation == l.generation &&
		id.PID > 1 && id.Birth != 0 && id.Handle != nil
}

// CanReuse admits a warm turn only for its original scope, without waiting
// on a draining lease while the caller holds its connection lock.
func (l *TreeLease) CanReuse(scope TreeScope) bool {
	r := l.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[l.generation] == l && l.scope == scope && l.draining == nil &&
		!r.blocked(scope) && r.draining(scope) == nil
}

// BeginDrain blocks overlapping launches before any signal. The caller passes the same
// absolute deadline to graceful stop, force, reap and pipe joins.
func (l *TreeLease) BeginDrain(grace time.Duration) time.Time {
	deadline := time.Now().Add(min(grace, 3*time.Second))
	r := l.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[l.generation] == l && l.draining == nil {
		l.draining = make(chan struct{})
	}
	return deadline
}

// Finish publishes quarantine before waking waiters. A late success for any
// generation cannot clear another generation's quarantine in this instance.
func (l *TreeLease) Finish(clean bool) {
	r := l.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[l.generation] != l {
		return
	}
	delete(r.active, l.generation)
	if !clean {
		if r.quarantine == nil {
			r.quarantine = make(map[TreeScope]TreeIdentity)
		}
		r.quarantine[l.scope] = l.id
	}
	if l.draining != nil {
		close(l.draining)
	}
}

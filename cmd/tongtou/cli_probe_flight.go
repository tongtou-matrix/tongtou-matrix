package main

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
)

type cliProbeKey struct {
	name, dir, target, identity string
	seat                        [32]byte
}

type cliProbeFlight[T any] struct {
	done   chan struct{}
	result T
}

type cliProbeGroup[T any] struct{ calls sync.Map }

var statusProbes cliProbeGroup[string]
var agyProbes cliProbeGroup[agyObservation]

// Coalesce only simultaneous checks. An execution must never reuse a
// completed probe as a subscription grant. A cancelled waiter leaves alone.
func (g *cliProbeGroup[T]) do(ctx context.Context, key cliProbeKey, fallback T, check func() T) T {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return fallback
	}
	// A status launch can be quarantined for just one logical seat.
	// Never share its outcome with a different seat or a global rescan.
	if key.name == "agy" || key.name == "claude" {
		key.identity = cliIdentity(key.name, key.dir)
	}
	key.seat, _ = ctx.Value(logicalSeatKey{}).([32]byte)
	if key.dir != "" {
		dir, err := filepath.Abs(key.dir)
		if err != nil {
			return fallback
		}
		key.dir = dir
	}
	call := &cliProbeFlight[T]{done: make(chan struct{}), result: fallback}
	if existing, loaded := g.calls.LoadOrStore(key, call); loaded {
		call = existing.(*cliProbeFlight[T])
		select {
		case <-ctx.Done():
			return fallback
		case <-call.done:
			if ctx.Err() != nil {
				return fallback
			}
			return call.result
		}
	}
	defer close(call.done)
	defer g.calls.Delete(key)
	if status := check(); ctx.Err() == nil {
		call.result = status
	}
	return call.result
}

func refreshClaudeStatus(ctx context.Context, worktree string) string {
	key := cliProbeKey{name: "claude", dir: worktree}
	return statusProbes.do(ctx, key, "unverified", func() string {
		return probeClaudeSnapshot(ctx, worktree)
	})
}

// Share the login and model list across targets. Each target still has to
// pass its own exact model and effort check on that very same observation.
type agyProbeDomain struct{}

func sharedAGYStatus(ctx context.Context, workdir, model string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, agyProbeDomain{}, &agyProbes)
	target := strings.ToLower(strings.TrimSpace(model))
	key := cliProbeKey{name: "agy", dir: workdir, target: target}
	return statusProbes.do(ctx, key, "unverified", func() string {
		return refreshAGYStatus(ctx, workdir, target)
	})
}

func refreshOfficialCLISnapshots(ctx context.Context, targetModel string) {
	refreshOfficialCLIFor(ctx, "", targetModel)
}

func refreshOfficialCLIFor(ctx context.Context, dir, targetModel string) {
	// Keep overlapping user rescans together even if one CLI finishes early.
	statusProbes.do(ctx, cliProbeKey{name: "rescan", dir: dir, target: targetModel}, "", func() string {
		var wg sync.WaitGroup
		wg.Go(func() { refreshClaudeStatus(ctx, dir) })
		wg.Go(func() { sharedAGYStatus(ctx, dir, targetModel) })
		wg.Wait()
		return ""
	})
}

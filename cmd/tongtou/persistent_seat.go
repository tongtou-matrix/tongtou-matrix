package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
)

// Only host configuration may opt in. A bridge, MCP binding or delegated
// write lease belongs to one call and must never survive in a warm process.
func persistentEnabled(s seatExecSpec) bool {
	name, ok := strings.CutPrefix(s.Route, "cli:")
	return ok && adapter.PersistentSupported(name) && s.ThreadID != "" && s.Role != "" &&
		s.peer == nil && s.peerRound == nil && s.rootBridge == nil && s.writeLease == nil &&
		!s.PeerChild && s.PeerTool == nil && len(s.ExtraEnv) == 0 &&
		os.Getenv("TONGTOU_"+strings.ToUpper(name)+"_TRANSPORT") == "persistent"
}

func persistentCommand(cli adapter.CLIExecutable, s seatExecSpec, model, effort string, env []string) *exec.Cmd {
	args := []string{"app-server", "--listen", "stdio://", "-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`}
	if cli.Name == "claude" {
		args, _ = buildCLIInvocationArgs(cli.Name, s, "", "", model, effort)
		for i, arg := range args {
			if arg == "--input-format" {
				args[i+1] = "stream-json"
				break
			}
		}
		env = adapter.MergeCLIEnv(env, "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1")
	} else if s.Permission == "workspace" {
		args = append(args, "-c", "sandbox_workspace_write.network_access=true")
	}
	if cli.Name == "codex" {
		args = append(args, adapter.PureCollabArgs(cli.Name, s.PureCollab)...)
	}
	cmd := cli.CommandContext(context.Background(), args...)
	cmd.Dir, cmd.Env = s.WorkDir, adapter.MergeCLIEnv(env)
	return cmd
}

const persistentGrace = 5 * time.Minute

type persistentKey struct {
	owner        [32]byte
	thread, role string
}

type persistentSeats struct {
	mu     sync.Mutex
	closed bool
	seats  map[persistentKey]*persistentSeat
	after  func(time.Duration, func()) func()
	now    func() time.Time
}

type persistentSeat struct {
	mu         sync.Mutex  // serializes dispatch, expiry, shutdown and EOF for this seat only
	claimed    atomic.Bool // only another caller, never an EOF observer, means busy
	state      atomic.Pointer[observe.SeatLifecycle]
	conn       *persistentConn
	generation sessionGeneration
	config     string
	root       os.FileInfo
	epoch      uint64
	expires    time.Time
	stopTimer  func()
}

func (s *persistentSeat) publish(state observe.SeatLifecycle) { s.state.Store(&state) }

func (p *persistentSeats) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *persistentSeats) claim(key persistentKey) (*persistentSeat, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, context.Canceled
	}
	if p.seats == nil {
		p.seats = make(map[persistentKey]*persistentSeat)
	}
	s := p.seats[key]
	if s == nil {
		// Bound dormant metadata without evicting a live or quarantined seat.
		if len(p.seats) >= 256 {
			for k, old := range p.seats {
				if !old.claimed.Load() && old.state.Load().State == observe.Dormant {
					delete(p.seats, k)
					break
				}
			}
			if len(p.seats) >= 256 {
				return nil, errors.New("persistent seat limit reached")
			}
		}
		s = &persistentSeat{}
		s.publish(observe.Lifecycle(false, false, false, true))
		p.seats[key] = s
	}
	if !s.claimed.CompareAndSwap(false, true) {
		return nil, errors.New("persistent seat busy")
	}
	return s, nil
}

func (p *persistentSeats) acquire(key persistentKey) (*persistentSeat, error) {
	s, err := p.claim(key)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		s.release()
		return nil, context.Canceled
	}
	if st := s.state.Load(); st.PendingApproval || (st.TransportBroken && !st.ExitConfirmed) {
		s.release()
		return nil, errGroupUnconfirmed
	}
	return s, nil
}

func (s *persistentSeat) release() {
	s.mu.Unlock()
	s.claimed.Store(false)
}

func (p *persistentSeats) observations(owner [32]byte) []observe.SeatObserveInput {
	p.mu.Lock()
	defer p.mu.Unlock()
	var inputs []observe.SeatObserveInput
	for k, s := range p.seats {
		if k.owner == owner {
			inputs = append(inputs, observe.SeatObserveInput{Seat: k.thread + "/" + k.role, Lifecycle: s.state.Load()})
		}
	}
	return inputs
}

func (p *persistentSeats) drain(shutdown bool) bool {
	p.mu.Lock()
	p.closed = p.closed || shutdown
	seats := make([]*persistentSeat, 0, len(p.seats))
	for _, s := range p.seats {
		seats = append(seats, s)
	}
	p.mu.Unlock()
	var wg sync.WaitGroup
	var failed atomic.Bool
	for _, s := range seats {
		wg.Go(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.stop(false) != nil || !s.state.Load().ExitConfirmed {
				failed.Store(true)
			}
		})
	}
	wg.Wait()
	return !failed.Load()
}

func (s *persistentSeat) disarm() {
	s.epoch++
	if s.stopTimer != nil {
		s.stopTimer()
		s.stopTimer = nil
	}
}

func (s *persistentSeat) warm(p *persistentSeats) {
	s.disarm()
	if s.state.Load().PendingApproval {
		return
	}
	s.publish(observe.Lifecycle(false, false, false, false))
	s.expires = p.clock().Add(persistentGrace)
	epoch := s.epoch
	expire := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		st := s.state.Load()
		if epoch == s.epoch && !st.InFlight && !st.PendingApproval && st.State == observe.IdleWarm {
			s.stop(false)
		}
	}
	if p.after != nil {
		s.stopTimer = p.after(persistentGrace, expire)
		return
	}
	timer := time.AfterFunc(persistentGrace, expire)
	s.stopTimer = func() { timer.Stop() }
}

// Caller holds mu. A queued callback for an old connection cannot tear
// down its successor. Incomplete exit is sticky both here and in B-03.
func (s *persistentSeat) stop(broken bool) error {
	if s.conn == nil {
		return nil
	}
	s.disarm()
	pending := s.state.Load().PendingApproval
	s.publish(observe.SeatLifecycle{PendingApproval: pending, TransportBroken: broken})
	app, _ := s.conn.tree.Shutdown()
	s.conn = nil
	s.root = nil
	s.config = ""
	clean := app.ZeroOrphansInScope
	s.publish(observe.Lifecycle(false, pending, broken || !clean, clean))
	if !clean {
		return errGroupUnconfirmed
	}
	return nil
}

func (s *persistentSeat) watch(c *persistentConn) {
	<-c.dead
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == c {
		s.stop(true)
	}
}

func (p *persistentSeats) dispatch(ctx context.Context, cli adapter.CLIExecutable, spec seatExecSpec, model string, env []string, prompt string, emit deltaFunc) error {
	key := persistentKey{webIdentityFrom(ctx).session, spec.ThreadID, spec.Role}
	s, err := p.acquire(key)
	if err != nil {
		return err
	}
	defer s.release()
	effort := streamEffort(spec.Route, model, spec.Effort).EffectiveEffort
	cmd := persistentCommand(cli, spec, model, effort, env)
	effect := b02StreamEffect(ctx, spec, cli.Name)
	called := false
	err = b02Stream(ctx, effect, emit, func(out deltaFunc) error {
		called = true
		if !cli.Current(spec.WorkDir) {
			return errors.Join(adapter.ErrAdapterUnavailable, s.stop(true))
		}
		if err := s.open(ctx, p, cmd, spec, cli.Name, model, effort, cli.Identity); err != nil {
			return err
		}
		pending := func(wait bool) { s.publish(observe.Lifecycle(true, wait, false, false)) }
		return s.conn.turn(ctx, spec, prompt, out, pending)
	})
	if !called || s.conn == nil {
		return err
	}
	if err != nil || !s.conn.alive() || s.state.Load().PendingApproval {
		return errors.Join(err, s.stop(true))
	}
	s.warm(p)
	return nil
}

func (s *persistentSeat) open(ctx context.Context, p *persistentSeats, cmd *exec.Cmd, spec seatExecSpec, name, model, effort, installationID string) error {
	ctx = withTreeSeat(ctx, spec)
	dir := cmd.Dir
	if dir == "" {
		dir = "."
	}
	root, err := os.Stat(dir)
	if err != nil {
		return err
	}
	// Fingerprint only. Never retain plaintext credentials in the registry.
	config := digestHex([]byte(strings.Join([]string{cmd.Path, installationID, spec.Route, model, effort, cmd.Dir, spec.Permission,
		spec.System, strconv.FormatBool(spec.PureCollab), strings.Join(cmd.Env, "\x00")}, "\x00")))
	if s.conn != nil && (s.generation != spec.generation || s.config != config ||
		!os.SameFile(root, s.root) || !p.clock().Before(s.expires)) {
		if err := s.stop(false); err != nil {
			return err
		}
	}
	s.disarm()
	s.publish(observe.Lifecycle(true, false, false, false))
	if s.conn != nil {
		tree := s.conn.tree
		if !s.conn.alive() || !tree.matches() || !tree.lease.CanReuse(managedScope(ctx, cmd.Dir, name)) {
			return errPersistentBroken
		}
		return ctx.Err()
	}
	proto := adapter.NewPersistentProtocol(name, cmd.Dir, model, effort, spec.Permission == "workspace")
	c, err := startPersistent(ctx, cmd, name, proto)
	if err != nil {
		s.publish(observe.Lifecycle(false, false, true, !errors.Is(err, errGroupUnconfirmed)))
		return err
	}
	s.conn, s.config, s.root, s.generation = c, config, root, spec.generation
	go s.watch(c)
	return nil
}

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

var processTrees ipc.TreeRegistry

type logicalSeatKey struct{}

// The browser session owns all tabs. In CLI mode the local B-02 session
// owns the seat. Provider IDs, commands and process generations rotate and
// must never partition quarantine. Only the digest reaches the registry.
func withTreeSeat(ctx context.Context, spec seatExecSpec) context.Context {
	owner := webIdentityFrom(ctx).session
	var session string
	if owner == [32]byte{} {
		session = strings.TrimSpace(b02ScopeOf(ctx).session)
	}
	thread := strings.TrimSpace(spec.ThreadID)
	role := strings.ToLower(strings.TrimSpace(spec.Role))
	var key [32]byte
	if (owner != [32]byte{} || session != "") && thread != "" && role != "" {
		raw, _ := json.Marshal([]any{owner, session, thread, role})
		key = sha256.Sum256(raw)
	}
	return context.WithValue(ctx, logicalSeatKey{}, key)
}

func managedScope(ctx context.Context, dir, seat string) ipc.TreeScope {
	scope := treeScope(dir, seat)
	if scope.Seat != "" {
		scope.LogicalSeat, _ = ctx.Value(logicalSeatKey{}).([32]byte)
	}
	return scope
}

func treeScope(dir, seat string) ipc.TreeScope {
	scope := ipc.TreeScope{Seat: strings.ToLower(strings.TrimSpace(seat))}
	// A helper can inherit the current directory without owning its workspace.
	if strings.TrimSpace(dir) == "" {
		return scope
	}
	if path, err := filepath.Abs(dir); err == nil {
		dir = path
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	scope.Workspace = normalizeWorktreeLockKey(dir)
	return scope
}

// LaunchManagedTree reserves the workspace and seat before opening a process.
// Only a confirmed exit releases a draining generation for reuse.
func LaunchManagedTree(name string, args []string, opt TreeOptions) (*ManagedProcessTree, error) {
	ctx := opt.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	scope := managedScope(ctx, opt.Dir, opt.Seat)
	lease, err := processTrees.Reserve(ctx, scope)
	if err != nil {
		return nil, err
	}
	// A preceding generation may have held this launch in the queue.
	if scope != managedScope(ctx, opt.Dir, opt.Seat) {
		lease.Finish(true)
		return nil, errWTChanged
	}
	if opt.preStart != nil {
		if err := opt.preStart(); err != nil {
			lease.Finish(true)
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		lease.Finish(true)
		return nil, err
	}
	tree, err := launchPlatformTree(name, args, opt)
	if err != nil {
		lease.Finish(!errors.Is(err, errGroupUnconfirmed))
		return nil, err
	}
	tree.lease = lease
	id := tree.Direct()
	tree.identity = lease.Bind(id.PID, id.CreateTimeUnixNano, tree.rt.Done())
	if !tree.matches() {
		tree.Shutdown()
		return nil, errGroupUnconfirmed
	}
	return tree, nil
}

func (t *ManagedProcessTree) matches() bool {
	id := t.rt.Direct()
	return t.lease.Matches(ipc.TreeIdentity{PID: id.PID, Birth: id.CreateTimeUnixNano, Handle: t.rt.Done(), Generation: t.identity.Generation})
}

// All Cmd callers hand off cancellation to this owner. os/exec must never
// concurrently kill only the leader or reap it before group termination.
func startOwned(ctx context.Context, cmd *exec.Cmd) (*ownedGroup, error) {
	return startSeat(ctx, cmd, "")
}

func startSeat(ctx context.Context, cmd *exec.Cmd, seat string) (*ownedGroup, error) {
	return startChecked(ctx, cmd, seat, nil)
}

func startChecked(ctx context.Context, cmd *exec.Cmd, seat string, check func() error) (*ownedGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	if cmd.Process != nil || len(cmd.Args) == 0 || cmd.Path == "" {
		return nil, errors.New("invalid process launch")
	}
	src := cmd.Stdin
	cmd.Cancel = nil
	cmd.WaitDelay = 0
	g := &ownedGroup{input: make(chan error, 1)}
	opt := TreeOptions{Dir: cmd.Dir, Env: cmd.Env, Seat: seat, command: cmd, ctx: ctx, preStart: check}
	opt.Stdout, opt.Stderr = g.output.wrap(cmd.Stdout), g.output.wrap(cmd.Stderr)
	if cmd.Stdout != nil && reflect.ValueOf(cmd.Stdout).Comparable() && cmd.Stdout == cmd.Stderr {
		opt.Stderr = opt.Stdout
	}
	tree, err := LaunchManagedTree(cmd.Path, cmd.Args[1:], opt)
	if err != nil {
		return nil, err
	}
	g.tree, g.pid = tree, tree.Direct().PID
	g.connect()
	if src == nil {
		g.input <- tree.rt.CloseStdin()
	} else {
		dst := tree.rt.Input()
		go func() {
			_, err := io.Copy(dst, src)
			_ = dst.Close()
			g.input <- err
		}()
	}
	return g, nil
}

func runOwned(ctx context.Context, cmd *exec.Cmd, seat string) error {
	g, err := startSeat(ctx, cmd, seat)
	if err != nil {
		return err
	}
	err, _ = g.wait(ctx, cmd)
	return err
}

type ownedGroup struct {
	groupSignals
	tree   *ManagedProcessTree
	pid    int
	input  chan error
	output commandOutput
}

// Identical destinations already share one OS pipe. Distinct streams must
// drain independently, even if one writer stalls until the deadline.
type commandOutput struct {
	mu     sync.RWMutex
	first  sync.Once
	pipe   *io.PipeWriter
	closed bool
	err    error
}

type commandWriter struct {
	dst  io.Writer
	gate *commandOutput
}

func (o *commandOutput) wrap(dst io.Writer) io.Writer {
	if dst == nil {
		return nil
	}
	if pipe, ok := dst.(*io.PipeWriter); ok {
		o.pipe = pipe
	}
	return &commandWriter{dst, o}
}

func (w *commandWriter) Write(p []byte) (int, error) {
	o := w.gate
	o.mu.RLock()
	defer o.mu.RUnlock()
	if o.closed {
		return 0, io.ErrClosedPipe
	}
	n, err := w.dst.Write(p)
	if n < len(p) && err == nil {
		err = io.ErrShortWrite
	}
	if err != nil {
		o.first.Do(func() { o.err = err })
	}
	return n, err
}

func (g *ownedGroup) wait(ctx context.Context, _ *exec.Cmd) (error, bool) {
	t := g.tree
	select {
	case <-ctx.Done():
	case <-t.rt.Done():
	}
	app, _ := t.Shutdown()
	// Unblock a stalled stream copy before joining any in-flight writes.
	if g.output.pipe != nil {
		_ = g.output.pipe.Close()
	}
	g.output.mu.Lock()
	g.output.closed = true
	err := g.output.err
	g.output.mu.Unlock()
	if !app.ZeroOrphansInScope {
		return errGroupUnconfirmed, false
	}
	if ctx.Err() != nil {
		return ctx.Err(), true
	}
	if err != nil {
		return err, true
	}
	if t.rt.OutputIncomplete() {
		return errors.New("incomplete command output"), true
	}
	if err := t.ExitError(); err != nil {
		return err, true
	}
	select {
	case err := <-g.input:
		return err, true
	case <-time.After(time.Until(t.deadline)):
		return errors.New("incomplete command input"), true
	}
}

func (g *ownedGroup) exitCode() int {
	err := g.tree.ExitError()
	if err == nil {
		return 0
	}
	var status interface{ ExitCode() int }
	if errors.As(err, &status) {
		return status.ExitCode()
	}
	return -1
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

var errPersistentBroken = errors.New("persistent transport broken; result unknown")

// The child can close stdout while the leader and its stdin remain alive.
// Propagate the pump's EOF independently of the B-03 process observer.
func copyTreeOutput(dst io.Writer, src io.Reader) error {
	if p, ok := dst.(*persistentOutput); ok {
		defer close(p.eof)
	}
	_, err := io.Copy(dst, src)
	return err
}

type turnInbox struct {
	frames chan []byte
	done   chan struct{}
}

type persistentOutput struct {
	inbox   atomic.Pointer[turnInbox]
	eof     chan struct{}
	partial []byte // owned only by the B-03 stdout pump
	origin  *turnInbox
}

func (p *persistentOutput) Write(b []byte) (int, error) {
	n := len(b)
	// All frames in this OS read arrived before the next turn can start.
	current := p.inbox.Load()
	for len(b) > 0 {
		if len(p.partial) == 0 {
			p.origin = current
		}
		line, rest, complete := bytes.Cut(b, []byte{'\n'})
		if len(p.partial)+len(line) > 4<<20 {
			return 0, errPersistentBroken
		}
		p.partial = append(p.partial, line...)
		if !complete {
			break
		}
		raw := bytes.TrimSpace(p.partial)
		p.partial = nil
		b = rest
		origin := p.origin
		p.origin = nil
		if len(raw) > 0 && !p.deliver(raw, origin) {
			return 0, errPersistentBroken
		}
	}
	return n, nil
}

func (p *persistentOutput) deliver(raw []byte, inbox *turnInbox) bool {
	if inbox != nil && inbox == p.inbox.Load() {
		select {
		case inbox.frames <- raw:
			return true
		case <-inbox.done:
		}
	}
	// Never queue late replies for the next turn. Only passive status
	// notifications can cross a turn boundary without poisoning the pipe.
	var f struct {
		Method, Type string
		ID           json.RawMessage
	}
	if json.Unmarshal(raw, &f) != nil || f.ID != nil {
		return false
	}
	switch f.Method {
	case "thread/status/changed", "thread/name/updated", "thread/tokenUsage/updated", "account/rateLimits/updated":
		return true
	}
	return f.Type == "rate_limit_event"
}

type persistentConn struct {
	tree   *ManagedProcessTree
	proto  *adapter.PersistentProtocol
	output *persistentOutput
	dead   chan struct{}
}

func startPersistent(ctx context.Context, cmd *exec.Cmd, name string, proto *adapter.PersistentProtocol) (*persistentConn, error) {
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	output := &persistentOutput{eof: make(chan struct{})}
	tree, err := LaunchManagedTree(cmd.Path, cmd.Args[1:], TreeOptions{
		ctx: ctx, Dir: cmd.Dir, Env: cmd.Env, Seat: name, Grace: directChildShutdown, Stdout: output,
	})
	if err != nil {
		return nil, err
	}
	if tree.rt.Mode() == modeFallback {
		app, _ := tree.Shutdown()
		if !app.ZeroOrphansInScope {
			return nil, errGroupUnconfirmed
		}
		return nil, errors.New("persistent transport requires managed process group or Job")
	}
	c := &persistentConn{tree: tree, proto: proto, output: output, dead: make(chan struct{})}
	go func() {
		select {
		case <-tree.rt.Done():
		case <-output.eof:
		}
		close(c.dead)
	}()
	return c, nil
}

func (c *persistentConn) alive() bool {
	select {
	case <-c.output.eof:
		return false
	case <-c.tree.rt.Done():
		return false
	default:
		return true
	}
}

// Do not wait for a response to prove a write succeeded. Concurrent EOF,
// partial writes and cancellation all end the exchange without replay.
func (c *persistentConn) send(ctx context.Context, frame any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !c.alive() {
		return errPersistentBroken
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dst := c.tree.rt.Input()
	written := make(chan error, 1)
	go func() {
		n, err := dst.Write(raw)
		if err != nil || n != len(raw) {
			err = errPersistentBroken
		}
		written <- err
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.dead:
		return errPersistentBroken
	case err := <-written:
		return err
	}
}

func (c *persistentConn) turn(ctx context.Context, spec seatExecSpec, prompt string, emit deltaFunc, pending func(bool)) error {
	idle := cliIdleTimeout
	if spec.Role == "lead" {
		idle = cliLeadIdleTimeout
	}
	run, touch, timedOut, cancel := newActivityIdleContext(ctx, idle)
	defer cancel()
	box := &turnInbox{frames: make(chan []byte), done: make(chan struct{})}
	c.output.inbox.Store(box)
	defer func() { c.output.inbox.Store(nil); close(box.done) }()
	send := func(v any) error { return c.send(run, v) }
	recv := func() ([]byte, error) {
		select {
		case <-run.Done():
			return nil, run.Err()
		case <-c.dead:
			return nil, errPersistentBroken
		case raw := <-box.frames:
			touch()
			tracker(ctx).touch(time.Now())
			return raw, nil
		}
	}
	session := func(id string) {
		if spec.OnSession != nil && cliSessionIDRe.MatchString(id) {
			spec.OnSession(id)
		}
	}
	usage := func(in, out int64) {
		if spec.OnUsage != nil {
			spec.OnUsage(seatUsage{InputTokens: int(in), OutputTokens: int(out), IsAggregate: strings.EqualFold(spec.Route, "cli:claude")})
		}
	}
	if spec.Process != nil {
		c.proto.SetProcessObserver(func(kind string, data []byte) {
			if run.Err() == nil {
				spec.Process.persistentFrame(kind, data)
			}
		})
		defer c.proto.SetProcessObserver(nil)
	}
	err := c.proto.Turn(prompt, send, recv, progressEmit(run, emit), session, usage, pending)
	if timedOut() {
		return context.DeadlineExceeded
	}
	if run.Err() != nil {
		return run.Err()
	}
	return err
}

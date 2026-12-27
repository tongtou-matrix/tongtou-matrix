package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
)

var errGroupUnconfirmed = errors.New("process tree exit unconfirmed: quarantine")

func drainOwned(ctx context.Context, cmd *exec.Cmd, root *peerBridgeSession, touch func(), consume func(io.Reader) error) (string, error, error) {
	return drainSeat(ctx, cmd, root, touch, consume, "", 8192)
}

type diagnosticWriter struct {
	io.Writer
	touch func()
}

func (w diagnosticWriter) Write(p []byte) (int, error) {
	if w.touch != nil && len(p) > 0 {
		w.touch()
	}
	return w.Writer.Write(p)
}

// The leader observer never waits on a pipe. Both output pumps start at
// launch and share the shutdown deadline, even when a descendant owns a writer.
func drainSeat(ctx context.Context, cmd *exec.Cmd, root *peerBridgeSession, touch func(), consume func(io.Reader) error, seat string, limit int) (string, error, error) {
	r, w := io.Pipe()
	defer r.Close()
	var stderr bytes.Buffer
	cmd.Stdout = w
	cmd.Stderr = diagnosticWriter{&limitedWriter{buf: &stderr, max: limit}, touch}
	g, err := startSeat(ctx, cmd, seat)
	if err != nil {
		_ = w.Close()
		return "", nil, err
	}
	if root != nil {
		root.setRootGroup(g)
		defer root.setRootGroup(nil)
	}
	result := make(chan error, 1)
	go func() {
		err, _ := g.wait(ctx, cmd)
		result <- err
	}()
	stdout := &activityReader{r: r, touch: touch}
	readErr := consume(stdout)
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := <-result
	return stderr.String(), readErr, waitErr
}

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

var errGroupUnconfirmed = errors.New("process group exit unconfirmed")

// The parent owns both pipe readers. Exit observation and group cleanup
// continue even when a descendant has inherited a writer.
func drainOwned(ctx context.Context, cmd *exec.Cmd, root *peerBridgeSession, touch func(), consume func(io.Reader) error) (stderr string, readErr, waitErr error) {
	out, ow, err := os.Pipe()
	if err != nil {
		return "", err, nil
	}
	defer out.Close()
	defer ow.Close()
	er, ew, err := os.Pipe()
	if err != nil {
		return "", err, nil
	}
	defer er.Close()
	defer ew.Close()
	cmd.Stdout, cmd.Stderr = ow, ew
	g, err := startOwned(ctx, cmd)
	if err != nil {
		return "", nil, err
	}
	ow.Close()
	ew.Close()
	if root != nil {
		root.mu.Lock()
		root.rootGroup = g
		root.mu.Unlock()
		defer root.setRootPID(0)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		stdout := &activityReader{r: out, touch: touch}
		readErr = consume(stdout)
		_, _ = io.Copy(io.Discard, stdout)
	})
	var stderrErr error
	wg.Go(func() { stderr, stderrErr = drainBoundedPipe(&activityReader{r: er, touch: touch}, 8192) })
	waitErr, confirmed := g.wait(ctx, cmd)
	timeout := time.AfterFunc(2*time.Second, func() { out.Close(); er.Close() })
	wg.Wait()
	if !timeout.Stop() || stderrErr != nil {
		readErr = errors.New("incomplete command output")
	}
	if !confirmed {
		waitErr = errGroupUnconfirmed
	}
	return
}

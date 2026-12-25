package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var cliProbeMu sync.Mutex

// bladeExecStatus runs one official status command. Tests replace it.
// Production keeps command output only in memory and rejects a truncated stream.
var bladeExecStatus = runOfficialCLIStatus

var errCLIStatusTruncated = errors.New("status output truncated")

type cliProbeScope struct {
	ctx  context.Context
	dir  string
	tier string
}

var cliProbeScopeV atomic.Value

func init() {
	cliProbeScopeV.Store(cliProbeScope{ctx: context.Background()})
}

func currentCLIProbeScope() cliProbeScope {
	scope, _ := cliProbeScopeV.Load().(cliProbeScope)
	if scope.ctx == nil {
		scope.ctx = context.Background()
	}
	return scope
}

func withCLIProbeScope(ctx context.Context, dir, tier string, fn func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	cliProbeMu.Lock()
	defer cliProbeMu.Unlock()
	prev := currentCLIProbeScope()
	cliProbeScopeV.Store(cliProbeScope{ctx: ctx, dir: dir, tier: tier})
	defer cliProbeScopeV.Store(prev)
	fn()
}

func officialStatusEnv(bin string) []string {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(bin)), ".exe")
	if name != "agy" && name != "claude" {
		name = "claude"
	}
	return filteredCLIEnv(name)
}

func runOfficialCLIStatus(ctx context.Context, workdir string, argv ...string) (string, int, error) {
	if len(argv) == 0 || argv[0] == "" {
		return "", -1, errors.New("missing status command")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if workdir != "" {
		cmd.Dir = workdir
	}
	cmd.Env = officialStatusEnv(argv[0])
	cmd.WaitDelay = 200 * time.Millisecond
	cmd.Stdin = bytes.NewReader(nil)
	var buf bytes.Buffer
	capw := &capWriter{dst: &buf, lim: 64 << 10}
	cmd.Stdout = capw
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if capw.truncated {
		return "", -1, errCLIStatusTruncated
	}
	if err == nil {
		return buf.String(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ctx.Err() != nil || exitErr.ExitCode() < 0 {
			return "", exitErr.ExitCode(), err
		}
		return buf.String(), exitErr.ExitCode(), nil
	}
	return "", -1, err
}

type capWriter struct {
	dst       *bytes.Buffer
	n         int
	lim       int
	truncated bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.truncated || w.n+len(p) > w.lim {
		w.truncated = true
		if remain := w.lim - w.n; remain > 0 {
			_, _ = w.dst.Write(p[:remain])
			w.n += remain
		}
		return len(p), nil
	}
	_, _ = w.dst.Write(p)
	w.n += len(p)
	return len(p), nil
}

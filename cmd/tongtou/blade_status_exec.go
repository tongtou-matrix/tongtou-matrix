package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

// bladeExecStatus runs one official status command. Tests replace it.
// Production keeps command output only in memory and rejects a truncated stream.
var bladeExecStatus = runOfficialCLIStatus

var errCLIStatusTruncated = errors.New("status output truncated")

func officialStatusEnv(bin string) []string {
	base := filepath.Base(bin)
	name := strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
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
	cli, err := adapter.DiscoverCLI(argv[0], workdir).Executable()
	if err != nil {
		return "", -1, err
	}
	cmd := cli.CommandContext(ctx, argv[1:]...)
	if workdir != "" {
		cmd.Dir = workdir
	}
	cmd.Env = adapter.MergeCLIEnv(officialStatusEnv(cli.Name))
	cmd.Stdin = bytes.NewReader(nil)
	var buf bytes.Buffer
	capw := &capWriter{dst: &buf, lim: 64 << 10}
	cmd.Stdout = capw
	cmd.Stderr = io.Discard
	if !cli.Current(workdir) {
		return "", -1, adapter.ErrAdapterUnavailable
	}
	err = runOwned(ctx, cmd, cli.Name)
	if capw.truncated {
		return "", -1, errCLIStatusTruncated
	}
	if err == nil {
		return buf.String(), 0, nil
	}
	var exitErr interface{ ExitCode() int }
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

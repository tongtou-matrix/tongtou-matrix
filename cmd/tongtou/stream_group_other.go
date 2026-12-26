//go:build !linux && !darwin

package main

import (
	"context"
	"os/exec"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type ownedGroup struct{ pid int }

func newOwnedGroup(pid int) *ownedGroup { return &ownedGroup{pid} }
func startOwned(ctx context.Context, cmd *exec.Cmd) (*ownedGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd.Cancel = nil
	adapter.ConfigureBackground(cmd)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return newOwnedGroup(cmd.Process.Pid), nil
}
func (g *ownedGroup) suspend(bool) bool { return false }
func (g *ownedGroup) abort()            {}
func (g *ownedGroup) wait(ctx context.Context, cmd *exec.Cmd) (error, bool) {
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	stop()
	// Only the direct child can be confirmed on this platform.
	return err, cmd.ProcessState != nil
}

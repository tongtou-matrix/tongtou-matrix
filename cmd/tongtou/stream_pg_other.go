//go:build !unix

package main

import (
	"os/exec"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func configureSubprocessGroup(cmd *exec.Cmd) {
	adapter.ConfigureBackground(cmd)
	if cmd.Env != nil {
		cmd.Env = adapter.MergeCLIEnv(cmd.Env)
	}
	cmd.WaitDelay = 2 * time.Second
}

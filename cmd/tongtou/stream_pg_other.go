//go:build !unix

package main

import (
	"os/exec"
	"time"
)

func configureSubprocessGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = 2 * time.Second
}

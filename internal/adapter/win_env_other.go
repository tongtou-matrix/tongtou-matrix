//go:build !windows

package adapter

import "os/exec"

// ConfigureBackground leaves process options unchanged outside Windows.
func ConfigureBackground(cmd *exec.Cmd) {}

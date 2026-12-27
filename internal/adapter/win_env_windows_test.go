//go:build windows

package adapter

import (
	"os/exec"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWinExecConfigureBackground(t *testing.T) {
	cmd := &exec.Cmd{}
	ConfigureBackground(cmd)
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags != windows.CREATE_NO_WINDOW {
		t.Fatal("missing CREATE_NO_WINDOW on new command")
	}
	attr := &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED, HideWindow: true}
	cmd.SysProcAttr = attr
	ConfigureBackground(cmd)
	ConfigureBackground(cmd)
	want := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW)
	if cmd.SysProcAttr != attr || !attr.HideWindow || attr.CreationFlags != want {
		t.Fatal("lost existing process attributes or creation flags")
	}
}

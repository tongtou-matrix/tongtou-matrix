//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

func openBrowserURL(link string) error {
	var opener string
	switch runtime.GOOS {
	case "darwin":
		opener = "/usr/bin/open"
	case "linux":
		opener = "xdg-open"
	default:
		return nil
	}
	return exec.Command(opener, link).Run()
}

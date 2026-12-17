//go:build windows

package main

import "golang.org/x/sys/windows"

// openBrowserURL invokes the default OS browser via ShellExecuteW without
// passing the URL through a shell, preserving URL fragments (e.g. #token=...)
// and avoiding explorer.exe's spurious exit status 1.
func openBrowserURL(link string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}

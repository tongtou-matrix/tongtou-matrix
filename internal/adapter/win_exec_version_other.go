//go:build !windows

package adapter

func nativeVersion(string) string { return "unverified" }

func machineProgramFiles() string { return "" }

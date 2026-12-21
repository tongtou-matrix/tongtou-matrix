//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly)

package observe

func privateUnixState(string) bool { return false }

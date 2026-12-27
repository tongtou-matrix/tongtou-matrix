//go:build !windows && !darwin && !linux

package main

func observeLeader(int) error { return errGroupUnconfirmed }

func lookupProcessCreateTime(pid int) (int64, bool) {
	return 0, false
}

func enumerateChildren(parent int) ([]childProc, error) {
	return nil, nil
}

func processesInGroup(pgid int) []childProc {
	return nil
}

//go:build darwin

package main

import (
	"golang.org/x/sys/unix"
)

func lookupProcessCreateTime(pid int) (int64, bool) {
	if pid <= 1 {
		return 0, false
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(k.Proc.P_pid) != pid {
		return 0, false
	}
	tv := k.Proc.P_starttime
	return tv.Sec*1_000_000_000 + int64(tv.Usec)*1000, true
}

func enumerateChildren(parent int) ([]childProc, error) {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	var out []childProc
	for _, k := range ks {
		pid := int(k.Proc.P_pid)
		if pid <= 1 || int(k.Eproc.Ppid) != parent {
			continue
		}
		out = append(out, childProc{PID: pid, Image: cString(k.Proc.P_comm[:])})
	}
	return out, nil
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

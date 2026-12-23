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
	born := darwinStart(k.Proc.P_starttime)
	if born == 0 {
		return 0, false
	}
	return born, true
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
		born := darwinStart(k.Proc.P_starttime)
		out = append(out, childProc{
			PID:    pid,
			Image:  cString(k.Proc.P_comm[:]),
			Born:   born,
			BornOK: born != 0,
		})
	}
	return out, nil
}

func processesInGroup(pgid int) []childProc {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	var out []childProc
	for _, k := range ks {
		if int(k.Eproc.Pgid) != pgid {
			continue
		}
		pid := int(k.Proc.P_pid)
		born := darwinStart(k.Proc.P_starttime)
		out = append(out, childProc{
			PID: pid, PPID: int(k.Eproc.Ppid), Born: born, BornOK: born != 0,
		})
	}
	return out
}

func darwinStart(tv unix.Timeval) int64 {
	return tv.Sec*1_000_000_000 + int64(tv.Usec)*1000
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

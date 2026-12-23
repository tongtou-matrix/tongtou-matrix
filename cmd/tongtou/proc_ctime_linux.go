//go:build linux

package main

import (
	"os"
	"strconv"
	"strings"
)

func lookupProcessCreateTime(pid int) (int64, bool) {
	if pid <= 1 {
		return 0, false
	}
	fi, err := os.Lstat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return 0, false
	}
	return fi.ModTime().UnixNano(), true
}

func enumerateChildren(parent int) ([]childProc, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []childProc
	for _, ent := range entries {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 1 {
			continue
		}
		ppid, ok := linuxPPID(pid)
		if !ok || ppid != parent {
			continue
		}
		image := linuxComm(pid)
		out = append(out, childProc{PID: pid, Image: image})
	}
	return out, nil
}

func linuxPPID(pid int) (int, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	n := -1
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == ')' {
			n = i
			break
		}
	}
	if n < 0 || n+2 >= len(b) {
		return 0, false
	}
	fields := strings.Fields(string(b[n+2:]))
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
}

func linuxComm(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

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
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	return linuxStartTicks(b)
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
		out = append(out, childProc{PID: pid, Image: linuxComm(pid)})
	}
	return out, nil
}

func linuxPPID(pid int) (int, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	return linuxPPIDFromStat(b)
}

func linuxComm(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

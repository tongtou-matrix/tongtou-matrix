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
		ppid, _, ticks, ppidOK, ticksOK := linuxStatIdentity(pid)
		if !ppidOK || ppid != parent {
			continue
		}
		out = append(out, childProc{
			PID:    pid,
			Image:  linuxComm(pid),
			Born:   ticks,
			BornOK: ticksOK,
		})
	}
	return out, nil
}

func processesInGroup(pgid int) []childProc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []childProc
	for _, ent := range entries {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 1 {
			continue
		}
		ppid, group, ticks, _, ticksOK := linuxStatIdentity(pid)
		if group != pgid || !ticksOK {
			continue
		}
		out = append(out, childProc{PID: pid, PPID: ppid, Born: ticks, BornOK: true})
	}
	return out
}

func linuxStatIdentity(pid int) (ppid, pgrp int, ticks int64, ppidOK, ticksOK bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, 0, false, false
	}
	return linuxIDsFromStat(b)
}

func linuxComm(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

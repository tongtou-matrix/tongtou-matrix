package main

import (
	"strconv"
	"strings"
)

// linuxStatTail returns /proc/<pid>/stat fields after the final ')' of comm.
// fields[0] is state (field 3), fields[1] is ppid (field 4), fields[19] is starttime (field 22).
func linuxStatTail(stat []byte) []string {
	n := -1
	for i := len(stat) - 1; i >= 0; i-- {
		if stat[i] == ')' {
			n = i
			break
		}
	}
	if n < 0 || n+2 >= len(stat) {
		return nil
	}
	return strings.Fields(string(stat[n+2:]))
}

func linuxPPIDFromStat(stat []byte) (int, bool) {
	fields := linuxStatTail(stat)
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
}

// linuxStartTicks reads field 22 (starttime, ticks since boot). Zero is not an identity.
func linuxStartTicks(stat []byte) (int64, bool) {
	_, _, ticks, _, ok := linuxIDsFromStat(stat)
	if !ok {
		return 0, false
	}
	return ticks, true
}

// linuxIDsFromStat reads ppid (field 4), pgrp (field 5) and starttime (field 22) from one stat image.
func linuxIDsFromStat(stat []byte) (ppid, pgrp int, ticks int64, ppidOK, ticksOK bool) {
	fields := linuxStatTail(stat)
	if len(fields) < 3 {
		return 0, 0, 0, false, false
	}
	var err error
	ppid, err = strconv.Atoi(fields[1])
	if err != nil || ppid <= 0 {
		return 0, 0, 0, false, false
	}
	pgrp, err = strconv.Atoi(fields[2])
	if err != nil || pgrp <= 0 {
		return ppid, 0, 0, true, false
	}
	if len(fields) < 20 {
		return ppid, pgrp, 0, true, false
	}
	ticks, err = strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks <= 0 {
		return ppid, pgrp, 0, true, false
	}
	return ppid, pgrp, ticks, true, true
}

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
	fields := linuxStatTail(stat)
	if len(fields) < 20 {
		return 0, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks <= 0 {
		return 0, false
	}
	return ticks, true
}

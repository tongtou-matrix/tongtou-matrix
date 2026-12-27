//go:build linux

package ipc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ReadProcessIdentity reads Go-authoritative UID (/proc/<pid>/status) and starttime
// (/proc/<pid>/stat field 22) on Linux (T-O1-05).
func ReadProcessIdentity(pid int) (PeerIdentity, error) {
	if pid <= 0 {
		return PeerIdentity{}, errors.New("ipc: invalid pid")
	}
	uid, err := readLinuxProcUID(pid)
	if err != nil {
		return PeerIdentity{}, err
	}
	startTicks, err := readLinuxProcStartTicks(pid)
	if err != nil || startTicks <= 0 {
		return PeerIdentity{}, fmt.Errorf("ipc: invalid /proc/%d/stat starttime: %v", pid, err)
	}
	return PeerIdentity{
		PID:         pid,
		UID:         uid,
		StartTimeNS: startTicks,
	}, nil
}

func readLinuxProcUID(pid int) (uint32, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "Uid:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, perr := strconv.ParseUint(fields[1], 10, 32)
				if perr == nil {
					return uint32(v), nil
				}
			}
		}
	}
	return 0, fmt.Errorf("ipc: Uid line missing in /proc/%d/status", pid)
}

func readLinuxProcStartTicks(pid int) (int64, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	s := string(raw)
	closeParen := strings.LastIndexByte(s, ')')
	if closeParen < 0 || closeParen+2 >= len(s) {
		return 0, errors.New("malformed /proc/stat")
	}
	fields := strings.Fields(s[closeParen+2:])
	// Field 3 (state) is fields[0], so field 22 (starttime) is fields[19].
	if len(fields) < 20 {
		return 0, errors.New("truncated /proc/stat")
	}
	return strconv.ParseInt(fields[19], 10, 64)
}

// InspectConnPeerIdentity queries Linux SO_PEERCRED + /proc/<pid>/stat starttime BEFORE TLS (T-O1-05).
func InspectConnPeerIdentity(c net.Conn) (PeerIdentity, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return PeerIdentity{}, errors.New("ipc: expected *net.UnixConn on linux")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return PeerIdentity{}, err
	}
	var cred *unix.Ucred
	var sockErr error
	ctrlErr := rc.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if ctrlErr != nil {
		return PeerIdentity{}, ctrlErr
	}
	if sockErr != nil || cred == nil {
		return PeerIdentity{}, fmt.Errorf("SO_PEERCRED: %v", sockErr)
	}
	ident, err := ReadProcessIdentity(int(cred.Pid))
	if err != nil {
		return PeerIdentity{}, err
	}
	if ident.UID != cred.Uid {
		return PeerIdentity{}, fmt.Errorf("%w: SO_PEERCRED uid %d != proc uid %d", ErrPeerIdentityMismatch, cred.Uid, ident.UID)
	}
	return ident, nil
}

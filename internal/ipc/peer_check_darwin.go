//go:build darwin

package ipc

import (
	"errors"
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

const (
	darwinSOL_LOCAL      = 0
	darwinLOCAL_PEERPID  = 0x002
	darwinLOCAL_PEERCRED = 0x001
)

// ReadProcessIdentity reads Go-authoritative UID and process creation time from XNU kern.proc.pid.
func ReadProcessIdentity(pid int) (PeerIdentity, error) {
	if pid <= 0 {
		return PeerIdentity{}, errors.New("ipc: invalid pid")
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return PeerIdentity{}, fmt.Errorf("ipc: sysctl kern.proc.pid(%d): %w", pid, err)
	}
	startNS := int64(kp.Proc.P_starttime.Sec)*1_000_000_000 + int64(kp.Proc.P_starttime.Usec)*1_000
	if startNS <= 0 {
		return PeerIdentity{}, fmt.Errorf("ipc: invalid process start time for pid %d", pid)
	}
	return PeerIdentity{
		PID:         pid,
		UID:         kp.Eproc.Ucred.Uid,
		StartTimeNS: startNS,
	}, nil
}

// InspectConnPeerIdentity queries macOS LOCAL_PEERPID + LOCAL_PEERCRED + kern.proc.pid
// BEFORE TLS handshake (T-O1-05).
func InspectConnPeerIdentity(c net.Conn) (PeerIdentity, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return PeerIdentity{}, errors.New("ipc: expected *net.UnixConn on darwin")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return PeerIdentity{}, err
	}
	var peerPID int
	var peerUID uint32
	var sockErr error
	ctrlErr := rc.Control(func(fd uintptr) {
		pid, e1 := unix.GetsockoptInt(int(fd), darwinSOL_LOCAL, darwinLOCAL_PEERPID)
		if e1 != nil {
			sockErr = fmt.Errorf("LOCAL_PEERPID: %w", e1)
			return
		}
		xu, e2 := unix.GetsockoptXucred(int(fd), darwinSOL_LOCAL, darwinLOCAL_PEERCRED)
		if e2 != nil {
			sockErr = fmt.Errorf("LOCAL_PEERCRED: %w", e2)
			return
		}
		peerPID = pid
		peerUID = xu.Uid
	})
	if ctrlErr != nil {
		return PeerIdentity{}, ctrlErr
	}
	if sockErr != nil {
		return PeerIdentity{}, sockErr
	}
	ident, err := ReadProcessIdentity(peerPID)
	if err != nil {
		return PeerIdentity{}, err
	}
	if ident.UID != peerUID {
		return PeerIdentity{}, fmt.Errorf("%w: xucred uid %d != proc uid %d", ErrPeerIdentityMismatch, peerUID, ident.UID)
	}
	return ident, nil
}

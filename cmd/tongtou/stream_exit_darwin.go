//go:build darwin

package main

import "golang.org/x/sys/unix"

func observeLeader(pid int) error {
	fd, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	var event [1]unix.Kevent_t
	unix.SetKevent(&event[0], pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	event[0].Fflags = unix.NOTE_EXIT
	for {
		_, err = unix.Kevent(fd, event[:], nil, nil)
		if err == unix.EINTR {
			continue
		}
		// A short-lived, still unreaped child may already be a zombie.
		if err == unix.ESRCH {
			return nil
		}
		if err != nil {
			return err
		}
		break
	}
	for {
		n, err := unix.Kevent(fd, nil, event[:], nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n != 1 || event[0].Flags&unix.EV_ERROR != 0 || event[0].Fflags&unix.NOTE_EXIT == 0 {
			return unix.EIO
		}
		return nil
	}
}

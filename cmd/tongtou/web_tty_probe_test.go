package main

import (
	"os"
	"testing"
)

func TestWinPairHandles(t *testing.T) {
	for _, h := range []uintptr{0, ^uintptr(0), 42, 43} {
		called := false
		got := winConsole(h, func(handle uintptr, m *uint32) error {
			called = true
			if handle != h || m == nil {
				t.Fatal("wrong console probe")
			}
			if h == 43 {
				return os.ErrInvalid
			}
			return nil
		})
		if got != (h == 42) || called != (h == 42 || h == 43) {
			t.Errorf("console %v: %v", h, got)
		}
	}
	const pipe = 3
	for _, fd := range []int{-1, 0, 1, 2, 3, 4, 5} {
		called := false
		got := winPairPipe(fd, func(h uintptr) (uint32, error) {
			called = true
			if h != uintptr(fd) {
				t.Fatal("wrong pipe handle")
			}
			if h == 4 {
				return 1, nil
			}
			if h == 5 {
				return pipe, os.ErrInvalid
			}
			return pipe, nil
		}, pipe)
		if got != (fd == 3) || called != (fd >= 3) {
			t.Errorf("pipe %v: %v", fd, got)
		}
	}
}

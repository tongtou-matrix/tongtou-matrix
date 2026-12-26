//go:build !windows

package main

import "syscall"

type groupSignals struct {
	send func(int, syscall.Signal) error
}

func (g *ownedGroup) connect() {
	u := g.tree.rt.(*unixTree)
	g.send = syscall.Kill
	u.send = func(pid int, sig syscall.Signal) error { return g.send(pid, sig) }
}

func (g *ownedGroup) suspend(pause bool) bool {
	if !g.tree.matches() {
		return false
	}
	sig := syscall.SIGCONT
	if pause {
		sig = syscall.SIGSTOP
	}
	return g.tree.rt.(*unixTree).signal(sig, true) == nil
}

func (g *ownedGroup) abort() {
	if g.tree.matches() {
		_ = g.tree.rt.ForceGroup()
	}
}

func (g *ownedGroup) terminate() {
	if g.tree.matches() {
		_ = g.tree.rt.SignalGraceful()
	}
}

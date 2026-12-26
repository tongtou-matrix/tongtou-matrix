//go:build windows

package main

// Peer write delegation requires a verified pause of the whole group.
// A Windows Job is used for ownership and shutdown only.
type groupSignals struct{}

func (g *ownedGroup) connect()          {}
func (g *ownedGroup) suspend(bool) bool { return false }
func (g *ownedGroup) abort()            { g.tree.Shutdown() }

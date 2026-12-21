//go:build !unix

package main

// Never lend a lock on a platform without managed group suspension.
func (b *peerBridgeSession) pauseRoot() bool { return b.app.execSeatHook != nil }
func (b *peerBridgeSession) resumeRoot()     {}
func meshGroupExited(int) bool               { return false }

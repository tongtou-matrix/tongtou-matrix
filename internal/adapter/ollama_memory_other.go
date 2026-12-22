//go:build !darwin && !linux && !windows

package adapter

// No reliable local RAM measurement on this platform. Never infer a clue
// from the model's on-disk size or GPU allocation.
func physicalMemory() uint64 { return 0 }

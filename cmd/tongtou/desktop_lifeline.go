package main

import (
	"bufio"
	"context"
	"io"
	"sync"
	"time"
)

const (
	// DesktopDrainTimeout is the Plan V3.6 §4.3/§4.5 3-second graceful drain budget on stdin EOF.
	DesktopDrainTimeout = 3 * time.Second
)

// DesktopCoreState models the §4.5 4-state lifecycle on the Go core side.
type DesktopCoreState string

const (
	CoreStateRunning     DesktopCoreState = "Running"
	CoreStateDraining    DesktopCoreState = "Draining"
	CoreStateCoreStopped DesktopCoreState = "CoreStopped"
	CoreStateExit        DesktopCoreState = "Exit"
)

// WatchContractLLifeline monitors an already-open Contract L stdin reader after Frame 1
// has been parsed. It NEVER closes the reader itself; when the Electron main process dies
// or closes stdin, io.EOF (or any read error) immediately invokes onDrain exactly once.
// Physically separate from web --pair-fd (Contract P), whose EOF never triggers shutdown (§4.3).
func WatchContractLLifeline(ctx context.Context, r *bufio.Reader, onDrain func(reason string)) <-chan struct{} {
	done := make(chan struct{})
	var once sync.Once
	trigger := func(reason string) {
		once.Do(func() {
			if onDrain != nil {
				onDrain(reason)
			}
		})
	}
	go func() {
		defer close(done)
		buf := make([]byte, 256)
		for {
			_, err := r.Read(buf)
			if err != nil {
				if err == io.EOF {
					trigger("stdin_eof")
				} else {
					trigger("stdin_read_error")
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			default:
			}
		}
	}()
	return done
}

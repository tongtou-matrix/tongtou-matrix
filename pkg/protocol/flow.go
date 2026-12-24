package protocol

import (
	"errors"
	"sync"
)

const (
	// DesktopFlowHighWaterBytes is the C4 desktop stream high-water pause threshold (1 MiB).
	DesktopFlowHighWaterBytes int64 = 1 << 20
	// DesktopFlowLowWaterBytes is the C4 desktop stream low-water resume threshold (256 KiB).
	DesktopFlowLowWaterBytes int64 = 256 << 10
)

var (
	// ErrFlowInvalidWatermarks rejects invalid low/high watermark configuration.
	ErrFlowInvalidWatermarks = errors.New("protocol: invalid flow control watermarks")
	// ErrFlowAckOverflow rejects byte ACKs exceeding currently unacknowledged inflight bytes.
	ErrFlowAckOverflow = errors.New("protocol: flow ack exceeds inflight bytes")
)

// FlowAck represents a C4 byte-level consumer acknowledgement.
type FlowAck struct {
	StreamID   string `json:"stream_id"`
	AckedBytes int64  `json:"acked_bytes"`
}

// FlowWindow tracks unacknowledged inflight bytes with high/low watermark hysteresis (§3.2 C4).
type FlowWindow struct {
	mu        sync.Mutex
	highWater int64
	lowWater  int64
	inflight  int64
	paused    bool
}

// NewDesktopFlowWindow returns a FlowWindow configured with the frozen F6-Go desktop watermarks
// (1 MiB high-water / 256 KiB low-water).
func NewDesktopFlowWindow() *FlowWindow {
	w, _ := NewFlowWindow(DesktopFlowHighWaterBytes, DesktopFlowLowWaterBytes)
	return w
}

// NewFlowWindow creates a byte-level backpressure window with strict high > low > 0 bounds.
func NewFlowWindow(highWater, lowWater int64) (*FlowWindow, error) {
	if lowWater <= 0 || highWater <= lowWater {
		return nil, ErrFlowInvalidWatermarks
	}
	return &FlowWindow{highWater: highWater, lowWater: lowWater}, nil
}

// RecordSent adds n bytes to inflight and reports whether the producer must pause (>= highWater).
func (w *FlowWindow) RecordSent(n int64) bool {
	if n < 0 {
		n = 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inflight += n
	if w.inflight >= w.highWater {
		w.paused = true
	}
	return w.paused
}

// RecordAck subtracts acked bytes and clears paused once inflight drops to or below lowWater.
func (w *FlowWindow) RecordAck(acked int64) (paused bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if acked < 0 || acked > w.inflight {
		return w.paused, ErrFlowAckOverflow
	}
	w.inflight -= acked
	if w.paused && w.inflight <= w.lowWater {
		w.paused = false
	}
	return w.paused, nil
}

// Snapshot returns current inflight bytes, paused state, and configured thresholds.
func (w *FlowWindow) Snapshot() (inflight int64, paused bool, highWater int64, lowWater int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inflight, w.paused, w.highWater, w.lowWater
}

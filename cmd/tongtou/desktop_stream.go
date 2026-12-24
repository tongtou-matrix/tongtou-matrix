package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const maxRecordedDesktopEvents = 128

// desktopEventRecord stores genuine published server events so Last-Event-ID replays
// only real historical events (never fabricates synthetic history — F6G-01).
type desktopEventRecord struct {
	ID    uint64 `json:"id"`
	Event string `json:"event"`
	Data  string `json:"data"`
}

// desktopSSEStream tracks an independent per-stream C4 FlowWindow + consumer ACK wake channel.
type desktopSSEStream struct {
	id     string
	window *protocol.FlowWindow
	wakeCh chan struct{}
	closed atomic.Bool
}

func newDesktopSSEStream(id string, highWater, lowWater int64) *desktopSSEStream {
	fw, err := protocol.NewFlowWindow(highWater, lowWater)
	if err != nil {
		fw = protocol.NewDesktopFlowWindow()
	}
	return &desktopSSEStream{
		id:     id,
		window: fw,
		wakeCh: make(chan struct{}, 1),
	}
}

func (st *desktopSSEStream) signalWake() {
	select {
	case st.wakeCh <- struct{}{}:
	default:
	}
}

// desktopStreamHub manages real published event history and isolated per-stream flow windows.
type desktopStreamHub struct {
	mu           sync.Mutex
	nextSeq      uint64
	history      []desktopEventRecord
	streams      map[string]*desktopSSEStream
	highWater    int64
	lowWater     int64
	streamSeqGen atomic.Uint64
}

func newDesktopStreamHub(highWater, lowWater int64) *desktopStreamHub {
	if highWater <= 0 || lowWater <= 0 || highWater <= lowWater {
		highWater = protocol.DesktopFlowHighWaterBytes
		lowWater = protocol.DesktopFlowLowWaterBytes
	}
	return &desktopStreamHub{
		streams:   map[string]*desktopSSEStream{},
		highWater: highWater,
		lowWater:  lowWater,
	}
}

// Publish appends a genuine event into the bounded history ring buffer.
func (h *desktopStreamHub) Publish(eventType, dataJSON string) desktopEventRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextSeq++
	rec := desktopEventRecord{ID: h.nextSeq, Event: eventType, Data: dataJSON}
	h.history = append(h.history, rec)
	if len(h.history) > maxRecordedDesktopEvents {
		h.history = h.history[len(h.history)-maxRecordedDesktopEvents:]
	}
	for _, st := range h.streams {
		st.signalWake()
	}
	return rec
}

// HistoryAfter returns ONLY genuinely published events whose ID > afterID.
func (h *desktopStreamHub) HistoryAfter(afterID uint64) []desktopEventRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []desktopEventRecord
	for _, rec := range h.history {
		if rec.ID > afterID {
			out = append(out, rec)
		}
	}
	return out
}

func (h *desktopStreamHub) OpenStream(streamID string) *desktopSSEStream {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(streamID) == "" {
		streamID = fmt.Sprintf("s-%d", h.streamSeqGen.Add(1))
	}
	st := newDesktopSSEStream(streamID, h.highWater, h.lowWater)
	h.streams[streamID] = st
	return st
}

func (h *desktopStreamHub) CloseStream(streamID string) {
	h.mu.Lock()
	st, ok := h.streams[streamID]
	delete(h.streams, streamID)
	h.mu.Unlock()
	if ok {
		st.closed.Store(true)
		st.signalWake()
	}
}

func (h *desktopStreamHub) ActiveStreamCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams)
}

func (h *desktopStreamHub) AckStream(streamID string, ackedBytes int64) (paused bool, err error) {
	h.mu.Lock()
	st, ok := h.streams[strings.TrimSpace(streamID)]
	h.mu.Unlock()
	if !ok {
		return false, errors.New("unknown or closed stream_id")
	}
	paused, err = st.window.RecordAck(ackedBytes)
	if err == nil && !paused {
		st.signalWake()
	}
	return paused, err
}

func (h *desktopStreamHub) StreamSnapshot(streamID string) (inflight int64, paused bool, ok bool) {
	h.mu.Lock()
	st, exists := h.streams[strings.TrimSpace(streamID)]
	h.mu.Unlock()
	if !exists {
		return 0, false, false
	}
	inflight, paused, _, _ = st.window.Snapshot()
	return inflight, paused, true
}

func (s *desktopCoreServer) handleFlowAck(w http.ResponseWriter, r *http.Request) {
	var ack protocol.FlowAck
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ack); err != nil {
		http.Error(w, "invalid flow ack", http.StatusBadRequest)
		return
	}
	paused, err := s.streams.AckStream(ack.StreamID, ack.AckedBytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "stream_id": ack.StreamID, "paused": paused})
}

func (s *desktopCoreServer) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	var afterID uint64
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			afterID = v
		}
	}
	streamID := strings.TrimSpace(r.URL.Query().Get("stream_id"))
	st := s.streams.OpenStream(streamID)
	defer s.streams.CloseStream(st.id)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Tongtou-Stream-ID", st.id)
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	records := s.streams.HistoryAfter(afterID)
	for _, rec := range records {
		for {
			_, paused, _, _ := st.window.Snapshot()
			if !paused {
				break
			}
			select {
			case <-r.Context().Done():
				return
			case <-st.wakeCh:
			}
		}
		frame := fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", rec.ID, rec.Event, rec.Data)
		if _, err := io.WriteString(w, frame); err != nil {
			return
		}
		flusher.Flush()
		st.window.RecordSent(int64(len(frame)))
	}
}

// buildDesktopSubprocessCommand creates a child command with §4.5 sanitized environment
// (strict allowlist + safe no-login-shell PATH + both-case NO_PROXY/no_proxy — F6G-05).
func (s *desktopCoreServer) buildDesktopSubprocessCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append([]string(nil), s.childEnv...)
	return cmd
}

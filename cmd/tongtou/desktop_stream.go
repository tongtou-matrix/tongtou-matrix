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
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const maxRecordedDesktopEvents = 128

var (
	// ErrStreamIDConflict refuses duplicate live stream_id collisions (F6G-01).
	ErrStreamIDConflict = errors.New("stream_id already active")
)

type desktopEventRecord struct {
	ID    uint64 `json:"id"`
	Event string `json:"event"`
	Data  string `json:"data"`
}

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

// Publish appends a genuine event into the bounded history ring buffer and wakes all live streams.
func (h *desktopStreamHub) Publish(eventType, dataJSON string) desktopEventRecord {
	h.mu.Lock()
	h.nextSeq++
	rec := desktopEventRecord{ID: h.nextSeq, Event: eventType, Data: dataJSON}
	h.history = append(h.history, rec)
	if len(h.history) > maxRecordedDesktopEvents {
		h.history = h.history[len(h.history)-maxRecordedDesktopEvents:]
	}
	live := make([]*desktopSSEStream, 0, len(h.streams))
	for _, st := range h.streams {
		live = append(live, st)
	}
	h.mu.Unlock()
	for _, st := range live {
		st.signalWake()
	}
	return rec
}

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

// OpenStream registers a new stream instance; refuses duplicate active stream_id so a new
// stream cannot clobber an active one and an old stream cannot delete a replacement (F6G-01).
func (h *desktopStreamHub) OpenStream(streamID string) (*desktopSSEStream, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := strings.TrimSpace(streamID)
	if id == "" {
		id = fmt.Sprintf("s-%d", h.streamSeqGen.Add(1))
	}
	if _, exists := h.streams[id]; exists {
		return nil, ErrStreamIDConflict
	}
	st := newDesktopSSEStream(id, h.highWater, h.lowWater)
	h.streams[id] = st
	return st, nil
}

// CloseStreamInstance removes ONLY this exact stream instance (pointer equality).
func (h *desktopStreamHub) CloseStreamInstance(st *desktopSSEStream) {
	if st == nil {
		return
	}
	h.mu.Lock()
	if cur, ok := h.streams[st.id]; ok && cur == st {
		delete(h.streams, st.id)
	}
	h.mu.Unlock()
	st.closed.Store(true)
	st.signalWake()
}

func (h *desktopStreamHub) CloseAllStreams() {
	h.mu.Lock()
	all := make([]*desktopSSEStream, 0, len(h.streams))
	for _, st := range h.streams {
		all = append(all, st)
	}
	h.streams = map[string]*desktopSSEStream{}
	h.mu.Unlock()
	for _, st := range all {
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

func parseFlowAck(r io.Reader) (protocol.FlowAck, error) {
	data, err := io.ReadAll(io.LimitReader(r, 4097))
	if err != nil || len(data) == 0 || len(data) > 4096 {
		if err == nil {
			err = errors.New("flow ack length")
		}
		return protocol.FlowAck{}, err
	}
	var raw struct {
		StreamID   string          `json:"stream_id"`
		AckedBytes json.RawMessage `json:"acked_bytes"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return protocol.FlowAck{}, err
	}
	token := strings.TrimSpace(string(raw.AckedBytes))
	if token == "" || token == "null" || token[0] < '1' || token[0] > '9' {
		return protocol.FlowAck{}, errors.New("acked_bytes not positive")
	}
	for _, c := range token {
		if c < '0' || c > '9' {
			return protocol.FlowAck{}, errors.New("acked_bytes not integer")
		}
	}
	n, err := strconv.ParseInt(token, 10, 64)
	if err != nil || n <= 0 {
		return protocol.FlowAck{}, err
	}
	return protocol.FlowAck{StreamID: raw.StreamID, AckedBytes: n}, nil
}

func (s *desktopCoreServer) handleFlowAck(w http.ResponseWriter, r *http.Request) {
	ack, err := parseFlowAck(r.Body)
	if err != nil {
		http.Error(w, "invalid flow ack", http.StatusBadRequest)
		return
	}
	paused, err := s.streams.AckStream(ack.StreamID, ack.AckedBytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true, "stream_id": ack.StreamID, "paused": paused, "acked_bytes": ack.AckedBytes,
	})
}

func (s *desktopCoreServer) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	var lastSentID uint64
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			lastSentID = v
		}
	}
	st, err := s.streams.OpenStream(r.URL.Query().Get("stream_id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer s.streams.CloseStreamInstance(st)

	oneshot := r.URL.Query().Get("oneshot") == "1"
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Tongtou-Stream-ID", st.id)
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	for {
		records := s.streams.HistoryAfter(lastSentID)
		for _, rec := range records {
			for {
				_, paused, _, _ := st.window.Snapshot()
				if !paused {
					break
				}
				if st.closed.Load() {
					return
				}
				select {
				case <-r.Context().Done():
					return
				case <-st.wakeCh:
				}
			}
			frame := fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", rec.ID, rec.Event, rec.Data)
			// F6G-01: Account bytes BEFORE flushing to client so immediate ACK never outruns RecordSent!
			st.window.RecordSent(int64(len(frame)))
			if _, werr := io.WriteString(w, frame); werr != nil {
				_, _ = st.window.RecordAck(int64(len(frame)))
				return
			}
			flusher.Flush()
			lastSentID = rec.ID
		}
		if oneshot || st.closed.Load() {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-st.wakeCh:
		}
	}
}

type desktopProbeSpec struct {
	Name    string
	Args    []string
	Timeout time.Duration
}

type limitedOutputWriter struct {
	max       int
	buf       strings.Builder
	truncated bool
}

func (w *limitedOutputWriter) Write(p []byte) (int, error) {
	rem := w.max - w.buf.Len()
	if rem <= 0 {
		w.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = w.buf.Write(p[:rem])
		w.truncated = true
		return len(p), nil
	}
	_, _ = w.buf.Write(p)
	return len(p), nil
}

// buildDesktopSubprocessCommand resolves executable names/approved absolute paths strictly
// within the sanitized desktop PATH (never parent PATH) and attaches the sanitized env (F6G-05).
func (s *desktopCoreServer) buildDesktopSubprocessCommand(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	safePath := envValue(s.childEnv, "PATH")
	resolved, err := ResolveDesktopSubprocessBinary(name, safePath)
	if err != nil {
		return nil, fmt.Errorf("desktop-core: executable %q not in approved PATH: %w", name, err)
	}
	cmd := exec.CommandContext(ctx, resolved, args...)
	adapter.ConfigureBackground(cmd)
	cmd.Env = adapter.MergeCLIEnv(s.childEnv)
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd, nil
}

// runDesktopSubprocess executes a fixed allowlisted subprocess via buildDesktopSubprocessCommand
// with bounded streaming output (never buffering unbounded RAM) and bounded timeout reap (F6G-05).
func (s *desktopCoreServer) runDesktopSubprocess(ctx context.Context, spec desktopProbeSpec) (string, string, bool, error) {
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := s.buildDesktopSubprocessCommand(runCtx, spec.Name, spec.Args...)
	if err != nil {
		return "", "", false, err
	}
	out := &limitedOutputWriter{max: 64 << 10}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return cmd.Path, out.buf.String(), out.truncated, runCtx.Err()
		}
		return cmd.Path, out.buf.String(), out.truncated, err
	}
	return cmd.Path, out.buf.String(), out.truncated, nil
}

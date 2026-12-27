//go:build !windows

package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDesktopFlowAckBoundedSingleValue(t *testing.T) {
	var srv *desktopCoreServer
	ready, mkClient, _, closeStdin, doneCh := startTestDesktopCore(t, func(o *desktopCoreRuntimeOpts) {
		o.FlowHighWater = 80
		o.FlowLowWater = 30
		o.OnServerReady = func(s *desktopCoreServer) {
			srv = s
			s.streams.Publish("task", `{"step":1,"msg":"first-real-event-payload"}`)
			s.streams.Publish("task", `{"step":2,"msg":"second-real-event-payload"}`)
			s.streams.Publish("task", `{"step":3,"msg":"third-real-event-payload"}`)
		}
	})
	t.Cleanup(closeStdin)

	liveCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(liveCtx, http.MethodGet, "https://"+ready.ServerName+"/events/stream?stream_id=slow-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Last-Event-ID", "1")
	resp, err := mkClient().Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE open failed: resp=%v err=%v", resp, err)
	}
	defer resp.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	var inflight int64
	var paused bool
	var ok bool
	for time.Now().Before(deadline) {
		inflight, paused, ok = srv.streams.StreamSnapshot("slow-1")
		if ok && paused && inflight >= 80 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ok || !paused || inflight < 80 {
		t.Fatalf("slow-1 not paused: inflight=%d paused=%t ok=%t", inflight, paused, ok)
	}

	valid := `{"stream_id":"slow-1","acked_bytes":1}`
	if len(valid) > 4096 {
		t.Fatalf("valid ack is %d bytes", len(valid))
	}
	padded := valid + strings.Repeat(" ", 4096-len(valid))
	if len(padded) != 4096 {
		t.Fatalf("padded ack is %d bytes", len(padded))
	}
	over := padded + "{}"
	bads := []string{
		`{"stream_id":"slow-1"}`,
		`{"stream_id":"slow-1","acked_bytes":null}`,
		`{"stream_id":"slow-1","acked_bytes":0}`,
		`{"stream_id":"slow-1","acked_bytes":-1}`,
		`{"stream_id":"slow-1","acked_bytes":1.5}`,
		`{"stream_id":"slow-1","acked_bytes":"10"}`,
		`{"stream_id":"slow-1","acked_bytes":1}}`,
		`{"stream_id":"slow-1","acked_bytes":1}]`,
		`{"stream_id":"slow-1","acked_bytes":1}{}`,
		over,
	}
	host := ready.ServerName
	for _, body := range bads {
		beforeIn, beforePaused, beforeOK := srv.streams.StreamSnapshot("slow-1")
		if !beforeOK {
			t.Fatal("stream disappeared before bad ack")
		}
		code, _ := postDesktopAck(t, mkClient(), host, body)
		if code != http.StatusBadRequest {
			t.Fatalf("bad ack status %d body %q", code, body)
		}
		gotIn, gotPaused, gotOK := srv.streams.StreamSnapshot("slow-1")
		if !gotOK || gotIn != beforeIn || gotPaused != beforePaused {
			t.Fatalf("bad ack changed stream inflight %d->%d paused %t->%t ok=%t body %q", beforeIn, gotIn, beforePaused, gotPaused, gotOK, body)
		}
	}

	beforeIn, beforePaused, beforeOK := srv.streams.StreamSnapshot("slow-1")
	if !beforeOK || !beforePaused {
		t.Fatalf("stream before exact ack inflight=%d paused=%t ok=%t", beforeIn, beforePaused, beforeOK)
	}
	code, ackBody := postDesktopAck(t, mkClient(), host, padded)
	if code != http.StatusOK || ackBody["ok"] != true || ackBody["stream_id"] != "slow-1" || ackBody["acked_bytes"] != float64(1) {
		t.Fatalf("exact 4096 ack %#v %d", ackBody, code)
	}
	gotIn, gotPaused, gotOK := srv.streams.StreamSnapshot("slow-1")
	if !gotOK || gotIn != beforeIn-1 || gotPaused != beforePaused {
		t.Fatalf("exact 4096 delta inflight %d->%d paused %t->%t ok=%t", beforeIn, gotIn, beforePaused, gotPaused, gotOK)
	}

	cancel()
	closeStdin()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("desktop core did not drain")
	}
}

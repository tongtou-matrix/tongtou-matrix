package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type testEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func mustCallLine(t *testing.T, s *Server, line string) (testEnvelope, []byte) {
	t.Helper()
	resp, ok := s.HandleLine(context.Background(), []byte(line))
	if !ok {
		t.Fatalf("expected response for %s", line)
	}
	if len(resp) > MaxMCPFrameBytes {
		t.Fatalf("response exceeded cap: %d", len(resp))
	}
	if err := redact.VerifyCleanFinalBytes(resp); err != nil {
		t.Fatalf("response failed redaction verification: %v (%s)", err, resp)
	}
	var env testEnvelope
	if err := json.Unmarshal(resp, &env); err != nil {
		t.Fatalf("invalid json response: %v (%s)", err, resp)
	}
	return env, resp
}

func decodeToolResult(t *testing.T, env testEnvelope) (mcpToolResult, map[string]any) {
	t.Helper()
	if env.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", env.Error)
	}
	var tr mcpToolResult
	if err := json.Unmarshal(env.Result, &tr); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if len(tr.Content) != 1 || tr.Content[0].Type != "text" {
		t.Fatalf("unexpected tool content: %+v", tr.Content)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(tr.Content[0].Text), &payload); err != nil {
		t.Fatalf("decode tool text json: %v (%s)", err, tr.Content[0].Text)
	}
	return tr, payload
}

func TestMCPInitializeNotificationPingAndToolsList(t *testing.T) {
	srv, err := NewServer(ToolProviders{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	cases := []struct{ reqVer, wantVer string }{
		{"2025-03-26", "2025-03-26"},
		{"2025-06-18", "2025-06-18"},
		{"2024-11-05", "2024-11-05"},
		{"2099-01-01", DefaultMCPProtocolVersion},
		{"", DefaultMCPProtocolVersion},
	}
	for _, tc := range cases {
		env, _ := mustCallLine(t, srv, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":%q,"clientInfo":{"name":"test"}}}`, tc.reqVer))
		if env.Error != nil {
			t.Fatalf("initialize(%q) error: %+v", tc.reqVer, env.Error)
		}
		var initRes struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools struct {
					ListChanged bool `json:"listChanged"`
				} `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		}
		if err := json.Unmarshal(env.Result, &initRes); err != nil {
			t.Fatal(err)
		}
		if initRes.ProtocolVersion != tc.wantVer || initRes.ServerInfo.Name != "tongtou-mcp" || initRes.ServerInfo.Version != brand.DefaultEngineVersion || initRes.Capabilities.Tools.ListChanged {
			t.Fatalf("initialize(%q) mismatch: %+v", tc.reqVer, initRes)
		}
	}

	if resp, ok := srv.HandleLine(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); ok || resp != nil {
		t.Fatalf("notifications/initialized must not reply: ok=%v resp=%s", ok, resp)
	}

	pingEnv, _ := mustCallLine(t, srv, `{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	if string(pingEnv.Result) != "{}" || string(pingEnv.ID) != `"p1"` {
		t.Fatalf("unexpected ping response: id=%s result=%s", pingEnv.ID, pingEnv.Result)
	}

	listEnv, _ := mustCallLine(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var listed struct {
		Tools []toolDescriptor `json:"tools"`
	}
	if err := json.Unmarshal(listEnv.Result, &listed); err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"tongtou_status", "tongtou_seats", "tongtou_redact", "tongtou_verify", "tongtou_observe", "tongtou_evidence_list", "tongtou_evidence_verify", "tongtou_diff_page"}
	if len(listed.Tools) != len(wantNames) {
		t.Fatalf("want %d tools, got %d", len(wantNames), len(listed.Tools))
	}
	for i, want := range wantNames {
		if listed.Tools[i].Name != want || !listed.Tools[i].Annotations.ReadOnlyHint || listed.Tools[i].InputSchema["type"] != "object" {
			t.Fatalf("tool[%d] mismatch: %+v", i, listed.Tools[i])
		}
	}
}

func TestMCPStatelessToolCallsAndErrors(t *testing.T) {
	var gotQuery DiffQuery
	srv, err := NewServer(ToolProviders{
		Status: func(context.Context) (any, error) {
			return map[string]any{"state": "ready", "mode": "read-only"}, nil
		},
		EvidenceList: func(context.Context) (any, error) {
			return map[string]any{"packs": []string{"pack-01"}}, nil
		},
		EvidenceVerify: func(_ context.Context, packID string) (any, error) {
			if packID == "bad-param" {
				return nil, fmt.Errorf("%w: unknown format", ErrInvalidParams)
			}
			return map[string]any{"pack_id": packID, "verified": true}, nil
		},
		DiffPage: func(_ context.Context, q DiffQuery) (any, error) {
			gotQuery = q
			switch q.SnapshotID {
			case "stale":
				return nil, fmt.Errorf("%w: expired", ErrSnapshotStale)
			case "locked":
				return nil, fmt.Errorf("%w: busy", ErrLockTimeout)
			case "huge-diff":
				return map[string]any{"blob": strings.Repeat("d", MaxMCPDiffPageBytes+512)}, nil
			default:
				return map[string]any{"snapshot_id": q.SnapshotID, "limit": q.Limit, "items": []string{"a"}}, nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Stateless calls without prior initialize.
	for _, tc := range []struct {
		req, key string
		want     any
	}{
		{`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"tongtou_status"}}`, "state", "ready"},
		{`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"tongtou_evidence_list","arguments":{}}}`, "packs", nil},
		{`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"tongtou_evidence_verify","arguments":{"pack_id":"pack-01"}}}`, "verified", true},
		{`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"snap-1","cursor":"c1"}}}`, "snapshot_id", "snap-1"},
	} {
		env, _ := mustCallLine(t, srv, tc.req)
		tr, payload := decodeToolResult(t, env)
		if tr.IsError {
			t.Fatalf("unexpected tool error for %s: %+v", tc.req, payload)
		}
		if tc.want != nil && payload[tc.key] != tc.want {
			t.Fatalf("key %s: want %v got %v", tc.key, tc.want, payload[tc.key])
		}
	}
	if gotQuery.Limit != 20 || gotQuery.Cursor != "c1" {
		t.Fatalf("default diff limit/cursor mismatch: %+v", gotQuery)
	}

	// Tool error shapes (isError:true, structured ERR_*, never HTTP 409).
	for _, tc := range []struct{ req, code string }{
		{`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"stale"}}}`, "ERR_SNAPSHOT_STALE"},
		{`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"locked"}}}`, "ERR_LOCK_TIMEOUT"},
		{`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"snap-1","limit":0}}}`, "ERR_DIFF_LIMIT_EXCEEDED"},
		{`{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"snap-1","limit":51}}}`, "ERR_DIFF_LIMIT_EXCEEDED"},
		{`{"jsonrpc":"2.0","id":24,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"huge-diff","limit":5}}}`, "ERR_DIFF_LIMIT_EXCEEDED"},
	} {
		env, raw := mustCallLine(t, srv, tc.req)
		tr, payload := decodeToolResult(t, env)
		if !tr.IsError || payload["code"] != tc.code || strings.Contains(string(raw), "409") {
			t.Fatalf("tool error mismatch for %s: isError=%v payload=%+v", tc.code, tr.IsError, payload)
		}
	}

	// Protocol-level JSON-RPC errors.
	for _, tc := range []struct {
		req  string
		code int
	}{
		{`{not-json`, -32700},
		{`{"jsonrpc":"1.0","id":30,"method":"ping"}`, -32600},
		{`{"jsonrpc":"2.0","id":31,"method":"write/exec"}`, -32601},
		{`{"jsonrpc":"2.0","id":32,"method":"tools/call","params":{"name":"tongtou_unknown"}}`, -32602},
		{`{"jsonrpc":"2.0","id":33,"method":"tools/call","params":{"name":"tongtou_evidence_verify","arguments":{"pack_id":"../escape"}}}`, -32602},
		{`{"jsonrpc":"2.0","id":34,"method":"tools/call","params":{"name":"tongtou_evidence_verify","arguments":{"pack_id":"dir/pack"}}}`, -32602},
		{`{"jsonrpc":"2.0","id":35,"method":"tools/call","params":{"name":"tongtou_evidence_verify","arguments":{"pack_id":""}}}`, -32602},
		{`{"jsonrpc":"2.0","id":36,"method":"tools/call","params":{"name":"tongtou_evidence_verify","arguments":{"pack_id":"bad-param"}}}`, -32602},
	} {
		env, _ := mustCallLine(t, srv, tc.req)
		if env.Error == nil || env.Error.Code != tc.code {
			t.Fatalf("req %s: want rpc error %d, got %+v", tc.req, tc.code, env.Error)
		}
	}

	// Nil provider fails cleanly without panic.
	emptySrv, _ := NewServer(ToolProviders{})
	env, _ := mustCallLine(t, emptySrv, `{"jsonrpc":"2.0","id":37,"method":"tools/call","params":{"name":"tongtou_status"}}`)
	if tr, _ := decodeToolResult(t, env); !tr.IsError {
		t.Fatalf("expected tool error for nil provider")
	}
}

func TestMCPFrameCapsRedactionAndServeDrain(t *testing.T) {
	secret := "sk-" + "test0123456789abcdef0123"
	unixPath := "/Users/" + "alice/secret"
	winPath := "C:" + `\` + "Users" + `\` + "Alice" + `\` + "secret.txt"

	srv, err := NewServer(ToolProviders{
		Status: func(context.Context) (any, error) {
			return map[string]any{
				"detail": "leaked " + secret + " at " + unixPath + " and " + winPath,
				"token":  "plain-secret-val",
			}, nil
		},
		EvidenceList: func(context.Context) (any, error) {
			return map[string]any{"huge": strings.Repeat("x", MaxMCPFrameBytes+1024)}, nil
		},
		EvidenceVerify: func(context.Context, string) (any, error) {
			return nil, fmt.Errorf("%w: failed reading %s with %s and %s", ErrSnapshotStale, unixPath, secret, winPath)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Output redaction.
	_, rawOut := mustCallLine(t, srv, `{"jsonrpc":"2.0","id":40,"method":"tools/call","params":{"name":"tongtou_status"}}`)
	for _, bad := range []string{secret, unixPath, winPath, "plain-secret-val"} {
		if strings.Contains(string(rawOut), bad) {
			t.Fatalf("sensitive material %q leaked in output: %s", bad, rawOut)
		}
	}

	// Error message redaction.
	errEnv, rawErr := mustCallLine(t, srv, `{"jsonrpc":"2.0","id":41,"method":"tools/call","params":{"name":"tongtou_evidence_verify","arguments":{"pack_id":"p1"}}}`)
	if tr, payload := decodeToolResult(t, errEnv); !tr.IsError || payload["code"] != "ERR_SNAPSHOT_STALE" {
		t.Fatalf("expected sanitized stale error: %+v", payload)
	}
	for _, bad := range []string{secret, unixPath, winPath} {
		if strings.Contains(string(rawErr), bad) {
			t.Fatalf("sensitive material %q leaked in error: %s", bad, rawErr)
		}
	}

	// Oversized response > 256 KiB blocked with -32603.
	bigRespEnv, bigRespRaw := mustCallLine(t, srv, `{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"tongtou_evidence_list"}}`)
	if bigRespEnv.Error == nil || bigRespEnv.Error.Code != -32603 || len(bigRespRaw) > MaxMCPFrameBytes {
		t.Fatalf("oversized response not blocked cleanly: len=%d err=%+v", len(bigRespRaw), bigRespEnv.Error)
	}

	// Oversized request > 256 KiB rejected in HandleLine and drained cleanly in Serve.
	oversized := `{"jsonrpc":"2.0","id":43,"method":"ping","params":{"pad":"` + strings.Repeat("a", MaxMCPFrameBytes+128) + `"}}`
	overEnv, _ := mustCallLine(t, srv, oversized)
	if overEnv.Error == nil || overEnv.Error.Code != -32600 {
		t.Fatalf("HandleLine oversized request want -32600, got %+v", overEnv.Error)
	}

	var out bytes.Buffer
	stream := strings.NewReader(oversized + "\n" + `{"jsonrpc":"2.0","id":44,"method":"ping"}` + "\n")
	if err := srv.Serve(context.Background(), stream, &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("Serve want 2 response lines, got %d: %q", len(lines), out.String())
	}
	var first, second testEnvelope
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || first.Error == nil || first.Error.Code != -32600 {
		t.Fatalf("Serve oversized line want -32600, got %s", lines[0])
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil || second.Error != nil || string(second.Result) != "{}" {
		t.Fatalf("Serve follow-up ping failed: %s", lines[1])
	}
}

func TestMCPConcurrentHandleLineRace(t *testing.T) {
	srv, err := NewServer(ToolProviders{
		Status: func(context.Context) (any, error) { return map[string]any{"ok": true}, nil },
		DiffPage: func(_ context.Context, q DiffQuery) (any, error) {
			return map[string]any{"snapshot_id": q.SnapshotID, "limit": q.Limit}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			reqs := []string{
				fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"ping"}`, id),
				fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`, id),
				fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"tongtou_status"}}`, id),
				fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"tongtou_diff_page","arguments":{"snapshot_id":"s-%d","limit":5}}}`, id, id),
			}
			for _, req := range reqs {
				resp, ok := srv.HandleLine(context.Background(), []byte(req))
				if !ok || !json.Valid(resp) || redact.VerifyCleanFinalBytes(resp) != nil {
					errCh <- errors.New("invalid concurrent response: " + string(resp))
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestMCPServePromptCancelOnIdleStdinAndVersionInjection(t *testing.T) {
	srv, err := NewServer(ToolProviders{})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetVersion("0.2.3-test")
	env, _ := mustCallLine(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if !strings.Contains(string(env.Result), `"0.2.3-test"`) {
		t.Fatalf("injected version missing: %s", env.Result)
	}
	pr, pw := io.Pipe()
	defer pw.Close()
	defer pr.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, pr, io.Discard)
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on idle stdin cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve blocked on idle stdin after context cancellation")
	}
}

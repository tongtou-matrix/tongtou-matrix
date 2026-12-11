package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func TestMCPWaveBReadOnlyTools(t *testing.T) {
	root := t.TempDir()
	var observedPath string
	srv, err := NewServer(ToolProviders{
		Status: func(context.Context) (any, error) { return map[string]any{"state": "local"}, nil },
		Seats: func(context.Context) (any, error) {
			return map[string]any{"auth": "unverified"}, nil
		},
		Redact: func(_ context.Context, text string) (any, error) {
			clean, err := redact.RedactPlainText(text)
			return map[string]any{"text": clean}, err
		},
		Verify: func(_ context.Context, path string) (any, error) {
			observedPath = path
			return map[string]any{"verified": true}, nil
		},
		Observe: func(context.Context) (any, error) {
			return map[string]any{"audit_chain_valid": true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "pack")
	requests := []struct {
		name, args, key string
		want            any
	}{
		{"tongtou_status", `{}`, "state", "local"},
		{"tongtou_seats", `{}`, "auth", "unverified"},
		{"tongtou_redact", `{"text":"sk-abcdefgh1234"}`, "text", "[REDACTED]"},
		{"tongtou_verify", fmt.Sprintf(`{"path":%q}`, path), "verified", true},
		{"tongtou_observe", `{}`, "audit_chain_valid", true},
	}
	for _, tc := range requests {
		t.Run(tc.name, func(t *testing.T) {
			request := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tc.name, tc.args)
			env, _ := mustCallLine(t, srv, request)
			result, payload := decodeToolResult(t, env)
			if result.IsError || payload[tc.key] != tc.want {
				t.Fatalf("unexpected result: %+v %+v", result, payload)
			}
		})
	}
	if observedPath != path {
		t.Fatalf("verify callback path mismatch: %q", observedPath)
	}

	bad := []string{
		`{"name":"tongtou_verify","arguments":{"path":"../pack"}}`,
		`{"name":"tongtou_verify","arguments":{"path":"/tmp/../pack"}}`,
		`{"name":"tongtou_redact","arguments":{"unknown":"text"}}`,
		`{"name":"tongtou_seats","arguments":{"unexpected":true}}`,
	}
	for _, params := range bad {
		request := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":%s}`, params)
		env, _ := mustCallLine(t, srv, request)
		if env.Error == nil || env.Error.Code != rpcErrInvalidParams {
			t.Fatalf("invalid params accepted: %s, %+v", params, env)
		}
	}
	tooLong, _ := json.Marshal(map[string]any{"name": "tongtou_redact", "arguments": map[string]any{"text": strings.Repeat("a", 64*1024+1)}})
	request := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":%s}`, tooLong)
	env, _ := mustCallLine(t, srv, request)
	if env.Error == nil || env.Error.Code != rpcErrInvalidParams {
		t.Fatalf("oversized redact text accepted: %+v", env)
	}
}

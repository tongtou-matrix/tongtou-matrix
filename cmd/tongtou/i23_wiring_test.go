package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestI23MainCommandWiringSessionAndPreflight(t *testing.T) {
	if code := run([]string{"session", "--help"}); code != 0 {
		t.Fatalf("tongtou session --help exited %d", code)
	}
	if code := run([]string{"help", "session"}); code != 0 {
		t.Fatalf("tongtou help session exited %d", code)
	}
	if code := run([]string{"session", "recover", "--key", "deadbeef"}); code == 0 {
		t.Fatal("tongtou session recover --key on argv must be rejected")
	}

	var buf bytes.Buffer
	origOut := preflightOut
	preflightOut = &buf
	defer func() { preflightOut = origOut }()

	if code := run([]string{"preflight", "--help"}); code != 0 {
		t.Fatalf("tongtou preflight --help exited %d", code)
	}
	if code := run([]string{"help", "preflight"}); code != 0 {
		t.Fatalf("tongtou help preflight exited %d", code)
	}

	buf.Reset()
	if code := run([]string{"preflight", "--json"}); code != 0 {
		t.Fatalf("tongtou preflight --json exited %d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
		t.Fatalf("preflight --json returned invalid JSON: %v", err)
	}
	if _, ok := payload["headline_zh"]; !ok {
		t.Fatalf("preflight --json missing headline_zh: %v", payload)
	}

	// Must fail closed without --user-confirm.
	if code := run([]string{"preflight", "--check-route=cli:codex"}); code == 0 {
		t.Fatal("preflight --check-route without --user-confirm must exit non-zero")
	}
}

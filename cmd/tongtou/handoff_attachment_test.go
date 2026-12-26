package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHandoffEarlyExitsNeverStage(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	const input = `{"thread_id":"th-held-seat","from_role":"lead","to_role":"deputy_a","to_route":"cli:grok","content":"review this"}`
	check := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		var w http.ResponseWriter = rec
		if want == http.StatusInternalServerError {
			w = struct{ http.ResponseWriter }{rec}
		}
		app.serveHandoff(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(input)))
		if rec.Code != want {
			t.Fatalf("status=%d want %d", rec.Code, want)
		}
		if files, err := filepath.Glob(filepath.Join(dir, "lossless", "delivery-*")); err != nil || len(files) != 0 {
			t.Fatalf("unexpected staged records %v, %v", files, err)
		}
	}
	if !app.studio.tryAcquireSeatRun("th-held-seat", "deputy_a", "owner") {
		t.Fatal("seat not acquired")
	}
	check(http.StatusConflict)
	app.studio.releaseSeatRun("th-held-seat", "deputy_a", "owner")
	check(http.StatusInternalServerError)
	app.studio.streamSem = make(chan struct{}, 1)
	app.studio.streamSem <- struct{}{}
	check(http.StatusTooManyRequests)
}

func TestHandoffSettlementRequiresStagedRoot(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := admitHandoff(app, handoffRequest{
		ThreadID: "th-r5-handoff", ToRole: "deputy_a", ToRoute: "cli:grok", FromRole: "lead", Content: "review this",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.root.Close()
	if err := h.preflight("review this"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lossless")
	if err := os.Rename(path, path+"-old"); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// Windows may prevent a move while the handle is held.
		if err := h.settle(false); err != nil || !h.Delivery.Failed {
			t.Fatalf("settle failed: %v", err)
		}
		return
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := h.preflight("review this"); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("changed root preflight: %v", err)
	}
	for _, delivered := range []bool{true, false} {
		if err := h.settle(delivered); !errors.Is(err, errEvidenceGap) || !strings.Contains(err.Error(), h.Delivery.InstanceID) {
			t.Fatalf("changed root settlement: %v", err)
		}
	}
	name := "delivery-" + h.Delivery.InstanceID + ".json"
	if _, err := os.Stat(filepath.Join(path, name)); !os.IsNotExist(err) {
		t.Fatalf("settlement wrote to replacement: %v", err)
	}
	raw, err := readSpillFile(h.root, name)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := decodeDeliveryRecord(raw)
	if err != nil || !rec.Staged || rec.Delivered || rec.Failed {
		t.Fatalf("original record not recoverable: %+v %v", rec, err)
	}
}

func TestStreamCLIExcessPromptUsesVerifiedAttachment(t *testing.T) {
	dir := testStateDir(t)
	spec := seatExecSpec{stateDir: dir, Prompt: "small", Permission: "read_only"}
	if arg, finish, err := prepareCLIPrompt(spec); err != nil || finish != nil || arg != buildCLIFullPrompt(spec) {
		t.Fatalf("short CLI prompt changed: %v", err)
	}
	if cliPromptLimit("windows") >= 16<<10 || cliPromptLimit("linux") > 64<<10 {
		t.Fatal("unsafe command line limit")
	}
	// Combine a legal-length field with wrapper/history bytes across a
	// multi-byte boundary. The limit must apply to the entire invocation.
	spec.System = strings.Repeat("文", 100)
	spec.Prompt = strings.Repeat("甲", maxLosslessTransportBytes/3)
	full := buildCLIFullPrompt(spec)
	ref, finish, err := prepareCLIPrompt(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := finish(); err != nil {
			t.Error(err)
		}
	}()
	if len(ref) > cliPromptLimit(runtime.GOOS) || strings.Contains(ref, spec.Prompt) || !strings.Contains(ref, digestHex([]byte(full))) {
		t.Fatal("missing whole digest or invalid short reference")
	}
	for _, cli := range []string{"agy", "claude", "grok", "codex", "gemini", "qwen", "kimi"} {
		args, _ := buildCLIInvocationArgs(cli, spec, ref, "", "", "")
		if !strings.Contains(strings.Join(args, " "), ref) {
			t.Fatalf("missing reference for %s", cli)
		}
	}
	var recovered strings.Builder
	for _, line := range strings.Split(ref, "\n") {
		if !strings.HasPrefix(line, "file=") {
			continue
		}
		var path, hash string
		var size int
		if _, err := fmt.Sscanf(line, "file=%q bytes=%d sha256=%s", &path, &size, &hash); err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(path) != filepath.Join(dir, "lossless") {
			t.Fatal("non-private attachment path")
		}
		b, err := readSpilledBytes(dir, filepath.Base(path), hash)
		if err != nil || !utf8.Valid(b) || len(b) != size {
			t.Fatalf("attachment readback error: %v", err)
		}
		recovered.Write(b)
	}
	if recovered.String() != full {
		t.Fatal("incomplete attachment")
	}
}

func TestStreamCLIAttachmentFailsClosed(t *testing.T) {
	spec := seatExecSpec{Prompt: strings.Repeat("text ", 15000)}
	if ref, _, err := prepareCLIPrompt(spec); ref != "" || !errors.Is(err, errEvidenceGap) {
		t.Fatalf("missing state directory: %v", err)
	}
	spec.stateDir = testStateDir(t)
	spec.Prompt += "core_p3 secret"
	if ref, _, err := prepareCLIPrompt(spec); ref != "" || !errors.Is(err, errEvidenceGap) {
		t.Fatalf("forbidden payload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(spec.stateDir, "lossless")); !os.IsNotExist(err) {
		t.Fatal("forbidden payload staged")
	}
}

package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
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
	spec := seatExecSpec{stateDir: testStateDir(t), Prompt: strings.Repeat("甲", maxLosslessTransportBytes/3), System: strings.Repeat("文", 100)}
	full := buildCLIFullPrompt(spec)
	for _, version := range []string{"1.0.13", "unverified", "1.0.90", "1.0.91", "2.0.1"} {
		plan, err := prepareCLIInput(adapter.CLIExecutable{Name: "grok", Version: version}, spec)
		if err != nil {
			t.Fatal(err)
		}
		if version == "1.0.91" || version == "2.0.1" {
			if plan.file != "" || plan.finish != nil || string(plan.stdin) != full {
				t.Fatalf("unexpected stdin for %s", version)
			}
			continue
		}
		if plan.finish == nil {
			t.Fatal("missing file cleanup")
		}
		defer plan.finish()
		b, err := os.ReadFile(plan.file)
		if err != nil || string(b) != full || plan.stdin != nil {
			t.Fatalf("incomplete native file %v", err)
		}
		if err := plan.finish(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(plan.file); !os.IsNotExist(err) {
			t.Fatal("attachment survived")
		}
	}
}

func TestStreamCLIAttachmentFailsClosed(t *testing.T) {
	spec := seatExecSpec{Prompt: strings.Repeat("text ", 15000)}
	if plan, err := prepareCLIInput(adapter.CLIExecutable{Name: "grok"}, spec); plan.file != "" || !errors.Is(err, errEvidenceGap) {
		t.Fatalf("missing state directory: %v", err)
	}
	spec.stateDir = testStateDir(t)
	spec.Prompt += "core_p3 secret"
	if plan, err := prepareCLIInput(adapter.CLIExecutable{Name: "grok"}, spec); plan.file != "" || !errors.Is(err, errEvidenceGap) {
		t.Fatalf("forbidden payload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(spec.stateDir, "lossless")); !os.IsNotExist(err) {
		t.Fatal("forbidden payload staged")
	}
}

func TestHandoffOverTransportCapStopsBeforeStaging(t *testing.T) {
	state := testStateDir(t)
	app := parityApp(t, state)
	in := handoffRequest{ThreadID: "th-w2-limit", ToRole: "deputy_a", ToRoute: "cli:grok", FromRole: "lead", Content: wireBody(maxLosslessTransportBytes + 1)}
	if _, code, err := admitHandoff(app, in); code != http.StatusRequestEntityTooLarge || !errors.Is(err, errEvidenceGap) {
		t.Fatal(code, err)
	}
	if _, err := os.Stat(filepath.Join(state, "lossless")); !os.IsNotExist(err) {
		t.Fatal("oversize input staged")
	}
}

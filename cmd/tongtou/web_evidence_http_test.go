package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/cryptotest"
)

func TestPackHTTPConflict(t *testing.T) {
	app := evidenceTestApp(t, "")
	request := func(name, data string) *http.Request {
		r := httptest.NewRequest("POST", "/api/v1/pack", strings.NewReader(data))
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-Filename", name)
		signTestRequest(app, r)
		return r
	}
	post := func(r *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		app.handler().ServeHTTP(w, r)
		return w
	}
	if w := post(request("bad.json", "{")); w.Code != 400 {
		t.Errorf("invalid JSON: %d %s", w.Code, w.Body)
	}
	if w := post(request("oversize.txt", strings.Repeat("x", maxPackArtifact+1))); w.Code != 413 {
		t.Errorf("oversize: %d %s", w.Code, w.Body)
	}
	// Sign both requests before repeating the pack ID so the session nonces stay distinct.
	first := request("note.txt", "original")
	second := request("note.txt", "replacement")
	cryptotest.SetGlobalRandom(t, 42)
	w := post(first)
	var pack webPackResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pack) != nil || pack.PackID == "" {
		t.Fatalf("initial pack: %d %s", w.Code, w.Body)
	}
	cryptotest.SetGlobalRandom(t, 42)
	if w := post(second); w.Code != 409 || w.Body.String() != "evidence pack already exists\n" {
		t.Errorf("duplicate: %d %s", w.Code, w.Body)
	}
	if string(packRead(t, filepath.Join(pack.Dir, "note.txt"))) != "original" ||
		digestHex(packRead(t, pack.Anchor)) != pack.AnchorSHA256 {
		t.Fatal("conflict changed original pack or anchor")
	}
	requireNoStage(t, app.state)
	if count, err := app.state.audit.VerifyAuditChain(); err != nil || count != 1 {
		t.Fatalf("expected one pack event, got %d, %v", count, err)
	}
}

func TestPackHTTPWorktreeLimit(t *testing.T) {
	app := evidenceTestApp(t, packTestRoot(t))
	path := filepath.Join(app.worktree, "large.txt")
	packWrite(t, path, nil)
	if err := os.Truncate(path, maxPackArtifact+1); err != nil {
		t.Fatal(err)
	}
	if w := evidencePost(app, "pack", `{"path":"large.txt"}`); w.Code != 413 {
		t.Errorf("oversize worktree: %d %s", w.Code, w.Body)
	}
}

func expectEvidenceFailure(t *testing.T, w *httptest.ResponseRecorder, message string) {
	t.Helper()
	if w.Code != 500 || w.Body.String() != message+"\n" {
		t.Errorf("want generic 500 %q, got %d %q", message, w.Code, w.Body)
	}
}

func TestRunSealHTTP(t *testing.T) {
	app := evidenceTestApp(t, "")
	const body = `{"run_id":"run-one"}`
	if w := evidencePost(app, "run/seal", body); w.Code != 409 {
		t.Fatalf("unknown run: %d %s", w.Code, w.Body)
	}
	app.recordStreamAuditAndSeal("run-one", "sample", "local", true, nil)
	w := evidencePost(app, "run/seal", body)
	var pack webPackResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pack) != nil || pack.PackID == "" {
		t.Fatalf("run seal: %d %s", w.Code, w.Body)
	}
	verify := `{"pack_id":"` + pack.PackID + `"}`
	assertLocalReport(t, evidencePost(app, "verify", verify), true)

	// Corrupt only the fixture journal, exercising VerifyAuditChain and ListEvents.
	packWrite(t, filepath.Join(app.state.dir, "audit.jsonl"), []byte("broken journal\n"))
	expectEvidenceFailure(t, evidencePost(app, "run/seal", body), "local seal unavailable")
	w = evidenceForm(t, app, "pack", "", map[string][]byte{"note.txt": []byte("sample")})
	expectEvidenceFailure(t, w, "local seal unavailable")
	expectEvidenceFailure(t, evidencePost(app, "verify", verify), "local verification unavailable")
}

func TestVerifyHTTPStageFailure(t *testing.T) {
	app := evidenceTestApp(t, "")
	pack := sealTestUpload(t, app)
	files := map[string][]byte{
		"trust-anchor.json": packRead(t, pack.Anchor),
		"manifest.json":     packRead(t, filepath.Join(pack.Dir, "manifest.json")),
	}
	app.state.dir = filepath.Join(app.state.dir, "missing")
	w := evidenceForm(t, app, "verify", pack.AnchorSHA256, files)
	expectEvidenceFailure(t, w, "local verification unavailable")
}

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

func TestWebB3AuthAndBounds(t *testing.T) {
	app := runApp(t, false)
	for _, path := range []string{"catalog", "snapshot", "history", "run/preview", "run/commit", "run/seal", "pack", "verify", "transcript/export", "transcript/purge-preview", "transcript/purge", "mcp/selfcheck"} {
		method := "POST"
		if path == "catalog" || path == "history" || path == "snapshot" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "http://localhost/api/v1/"+path, nil)
		r.Header.Set("X-Tongtou-Token", app.token)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		app.handler().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("cross site %s: %d", path, w.Code)
		}
		if w := workbenchRequest(app, method, path, "{}", "", "localhost", "http://localhost"); w.Code != 401 {
			t.Errorf("token %s: %d", path, w.Code)
		}
		if strings.HasPrefix(path, "run/") {
			w := evidencePost(app, path, "{}"+strings.Repeat(" ", 256<<10))
			if w.Code != 413 {
				t.Errorf("oversize %s: %d", path, w.Code)
			}
		}
	}
}

func TestWebB3HistoryAfterRestart(t *testing.T) {
	app := runApp(t, false)
	dir := app.state.dir
	secret := "sk-synthetic" + strings.Repeat("1", 12)
	in := runInput{Prompt: "Objective: ordinary text " + secret, Route: "sim:offline", Transcript: true}
	card := runCard(t, app, in)
	var result runResult
	body := runPost(t, app, "commit", commitRequest{in, card.ID, true}, 200)
	if json.Unmarshal([]byte(body), &result) != nil || !result.Persisted {
		t.Fatal("session missing")
	}
	disk := packRead(t, filepath.Join(dir, "transcript", "sessions", result.ID+".ndjson"))
	if bytes.Contains(disk, []byte("ordinary")) || bytes.Contains(disk, []byte(secret)) {
		t.Fatal("plaintext on disk")
	}
	pack := sealTestUpload(t, app)
	orphan := "pack-" + strings.Repeat("a", 32)
	if err := os.Mkdir(filepath.Join(dir, "evidence", orphan), 0700); err != nil {
		t.Fatal(err)
	}
	app, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w := webRequest(app, "/api/v1/snapshot", app.token, "localhost", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"count":2`) || !strings.Contains(w.Body.String(), `"history_present":true`) || strings.Contains(w.Body.String(), secret) {
			t.Fatalf("snapshot %d", w.Code)
		}
	}
	w := webRequest(app, "/api/v1/history", app.token, "localhost", "")
	var h struct {
		Audit struct {
			Count   int
			Valid   bool
			Entries []json.RawMessage
		}
		Sessions []sessionInfo
		Packs    []string
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &h) != nil || h.Audit.Count != 2 || len(h.Audit.Entries) != 2 || !h.Audit.Valid ||
		len(h.Sessions) != 1 || !h.Sessions[0].Encrypted || h.Sessions[0].ID != result.ID || len(h.Packs) != 1 || h.Packs[0] != pack.PackID ||
		strings.Contains(w.Body.String(), "ordinary") {
		t.Fatalf("history %s", w.Body)
	}
	testTranscriptActions(t, app, result.ID, secret)
}

func testTranscriptActions(t *testing.T, app *webApp, id, secret string) {
	t.Helper()
	scope := fmt.Sprintf(`{"session_id":%q}`, id)
	for _, action := range []string{"export", "purge-preview", "purge"} {
		if w := evidencePost(app, "transcript/"+action, "{}"); w.Code != 400 {
			t.Fatal("implicit global scope")
		}
	}
	exported := evidencePost(app, "transcript/export", scope)
	if exported.Code != 200 || strings.Contains(exported.Body.String(), secret) || !strings.Contains(exported.Body.String(), "[REDACTED]") {
		t.Fatal("redacted export unavailable")
	}
	for _, cmd := range []string{"status", "export", "purge-preview"} {
		args := []string{"transcript", cmd, "--state-dir", app.state.dir, "--json"}
		if cmd != "status" {
			args = append(args, "--session", id)
		}
		code, out, diag := captureRun(t, args...)
		if code != 0 || strings.Contains(out, secret) || !strings.Contains(out, id) {
			t.Fatalf("CLI %s: %d %s", cmd, code, diag)
		}
	}
	preview := evidencePost(app, "transcript/purge-preview", scope)
	var p transcript.PurgePreviewResult
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &p) != nil || len(p.Targets) != 1 {
		t.Fatal("preview")
	}
	purge := func(digest string, confirm bool, want int) {
		data := fmt.Sprintf(`{"session_id":%q,"confirm":%t,"scope_digest":%q}`, id, confirm, digest)
		if w := evidencePost(app, "transcript/purge", data); w.Code != want {
			t.Fatal("purge", w.Code)
		}
	}
	purge(p.ScopeDigest, false, 400)
	purge(strings.Repeat("0", 64), true, 409)
	purge(p.ScopeDigest, true, 200)
	purge(p.ScopeDigest, true, 409)
	if records, err := app.state.transcripts.Show(id); err != nil || len(records) != 0 {
		t.Fatal("session retained")
	}
	if n, err := app.state.audit.VerifyAuditChain(); err != nil || n != 2 {
		t.Fatal("purge affected chain")
	}
}

func TestWebB3AuditFailure(t *testing.T) {
	a := runApp(t, false)
	if err := a.state.record("original", "test", "{}"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a.state.dir, "audit.jsonl")
	data := packRead(t, path)
	data[len(data)-6] ^= 1
	packWrite(t, path, data)
	if code, out, _ := captureRun(t, "observe", "--state-dir", a.state.dir, "--json"); code != 1 || !strings.Contains(out, `"audit_chain_valid":false`) {
		t.Fatal("observe accepted tamper")
	}
	w := webRequest(a, "/api/v1/history", a.token, "localhost", "")
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"valid":false`) {
		t.Fatal("history accepted tamper")
	}
	in := runInput{Prompt: "example", Route: "sim:offline"}
	runPost(t, a, "commit", commitRequest{in, runCard(t, a, in).ID, true}, 500)
	if !bytes.Equal(data, packRead(t, path)) {
		t.Fatal("appended after tamper")
	}
}

func TestWebB3SuppressedTranscript(t *testing.T) {
	t.Setenv("TONGTOU_TRANSCRIPT_FORCE_NONE", "1")
	app := runApp(t, false)
	in := runInput{Prompt: "local test", Route: "sim:offline", Transcript: true}
	result := runPost(t, app, "commit", commitRequest{in, runCard(t, app, in).ID, true}, 200)
	var r runResult
	if json.Unmarshal([]byte(result), &r) != nil || !r.Complete || r.ID == "" || r.Warning == "" || r.Persisted {
		t.Fatal("did not report skipped save")
	}
}

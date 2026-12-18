package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

func evidenceTestApp(t *testing.T, root string) *webApp {
	t.Helper()
	app, err := newConfiguredWebApp("en", testStateDir(t), root, false)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func evidencePost(app *webApp, name, body string) *httptest.ResponseRecorder {
	return workbenchRequest(app, "POST", name, body, app.token, "localhost", "http://localhost")
}

func evidenceForm(t *testing.T, app *webApp, name, pin string, files map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()
	var buffer bytes.Buffer
	form := multipart.NewWriter(&buffer)
	if pin != "" {
		if err := form.WriteField("anchor_sha256", pin); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range files {
		part, err := form.CreateFormFile("file", key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(value); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/"+name, &buffer)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("X-Tongtou-Token", app.token)
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	return w
}

func sealTestUpload(t *testing.T, app *webApp) webPackResult {
	t.Helper()
	w := evidenceForm(t, app, "pack", "", map[string][]byte{"note.txt": []byte("objective: verified sample\n")})
	var result webPackResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.PackID == "" || result.OfficialPass ||
		result.Dir != filepath.Join(app.state.dir, "evidence", result.PackID) || result.AnchorSHA256 != digestHex(packRead(t, result.Anchor)) {
		t.Fatalf("pack: %d %s", w.Code, w.Body)
	}
	return result
}

func assertLocalReport(t *testing.T, w *httptest.ResponseRecorder, pass bool) {
	t.Helper()
	var report evidenceReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.OfficialPass || report.Freshness != "UNKNOWN" ||
		(report.Status == "LOCAL_PASS") != pass || report.SignatureOK != pass || pass && (!report.AnchorMatch || !report.IntegrityOK) {
		t.Fatalf("verify: %d %s", w.Code, w.Body)
	}
}

func TestWebB3SealVerifyCLI(t *testing.T) {
	app := evidenceTestApp(t, "")
	sealed := sealTestUpload(t, app)
	checkPackVerify(t, sealed.packResult, 0, "LOCAL_PASS")
	app, err := newConfiguredWebApp("en", app.state.dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(pin string) *httptest.ResponseRecorder {
		return evidencePost(app, "verify", fmt.Sprintf(`{"pack_id":%q,"anchor_sha256":%q}`, sealed.PackID, pin))
	}
	assertLocalReport(t, verify(sealed.AnchorSHA256), true)
	assertLocalReport(t, verify(strings.Repeat("0", 64)), false)
	if verify("").Code != 400 {
		t.Fatal("accepted invalid explicit pin")
	}
	idOnly := fmt.Sprintf(`{"pack_id":%q}`, sealed.PackID)
	assertLocalReport(t, evidencePost(app, "verify", idOnly), true)
	history := webRequest(app, "/api/v1/history", app.token, "localhost", "http://localhost")
	var h struct{ Packs []string }
	if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &h) != nil || len(h.Packs) != 1 || h.Packs[0] != sealed.PackID {
		t.Fatal("sealed pack missing from persistent history")
	}
	files := map[string][]byte{"trust-anchor.json": packRead(t, sealed.Anchor)}
	for _, name := range []string{"manifest.json", "summary.md", "rollback.json", "note.txt"} {
		files[name] = packRead(t, filepath.Join(sealed.Dir, name))
	}
	assertLocalReport(t, evidenceForm(t, app, "verify", sealed.AnchorSHA256, files), true)
	files["note.txt"][0] ^= 1
	assertLocalReport(t, evidenceForm(t, app, "verify", sealed.AnchorSHA256, files), false)
	packWrite(t, filepath.Join(sealed.Dir, "note.txt"), files["note.txt"])
	assertLocalReport(t, verify(sealed.AnchorSHA256), false)
	checkPackVerify(t, sealed.packResult, 1, "REJECT")
}

func TestWebB3Worktree(t *testing.T) {
	fixture := packFixture(t)
	app := evidenceTestApp(t, filepath.Dir(fixture.Anchor))
	body := fmt.Sprintf(`{"path":"evidence/release-1","anchor_sha256":%q}`, fixture.AnchorSHA256)
	assertLocalReport(t, evidencePost(app, "verify", body), true)
	if w := evidencePost(app, "pack", `{"path":"evidence/release-1/report.txt"}`); w.Code != 200 {
		t.Fatalf("pack worktree: %d %s", w.Code, w.Body)
	}
	if err := os.Symlink(fixture.Dir, filepath.Join(app.worktree, "alias")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink unavailable without Developer Mode: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(fixture.Dir, "report.txt"), filepath.Join(app.worktree, "hard")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"alias/report.txt", "hard", "../escape", ".git/config", "/outside", "evidence"} {
		if w := evidencePost(app, "pack", fmt.Sprintf(`{"path":%q}`, path)); w.Code != 400 {
			t.Errorf("accepted %q", path)
		}
	}
	app.worktree = filepath.Dir(app.state.dir)
	path := filepath.Base(app.state.dir) + "/audit.jsonl"
	if w := evidencePost(app, "pack", fmt.Sprintf(`{"path":%q}`, path)); w.Code != 400 {
		t.Fatal("read private state")
	}
	app.worktree = ""
	if w := evidencePost(app, "verify", body); w.Code != 400 {
		t.Fatal("accepted unconfigured worktree")
	}
}

func TestWebB3UploadBoundaries(t *testing.T) {
	app := evidenceTestApp(t, "")
	for _, files := range []map[string][]byte{
		{"bad.json": []byte("{")}, {"a.txt": []byte("password=synthetic-value")}, {"../x": nil}, {"a": nil, "b": nil},
	} {
		w := evidenceForm(t, app, "pack", "", files)
		if w.Code != 400 || strings.Contains(w.Body.String(), "synthetic-value") {
			t.Errorf("unsafe pack: %d", w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/pack", bytes.NewReader(make([]byte, maxPackArtifact+1)))
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set("X-Tongtou-Token", app.token)
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	if w.Code != 413 {
		t.Errorf("oversize: %d", w.Code)
	}
	if count, err := app.state.audit.VerifyAuditChain(); err != nil || count != 0 {
		t.Fatal("unwanted record")
	}
}

func TestWebB3MCPConfinement(t *testing.T) {
	app := evidenceTestApp(t, packTestRoot(t))
	sealed := sealTestUpload(t, app)
	inside, err := mcpVerify(app.state, "", sealed.Dir)
	if err != nil || inside.(evidenceReport).Status != "LOCAL_PASS" {
		t.Fatalf("stored: %v %v", inside, err)
	}
	external := packFixture(t)
	alias := filepath.Join(app.worktree, "alias")
	hasAlias := true
	if err := os.Symlink(external.Dir, alias); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		hasAlias = false
	}
	paths := []string{external.Dir, app.worktree + "-outside/pack", app.state.dir, sealed.Dir + "/../pack"}
	if hasAlias {
		paths = append(paths, alias, alias+"/pack")
	}
	for _, path := range paths {
		if v, err := mcpVerify(app.state, app.worktree, path); v != nil || !errors.Is(err, ipc.ErrInvalidParams) {
			t.Fatalf("expected refusal before verification: %v %v", v, err)
		}
	}
	if _, err := mcpVerify(app.state, filepath.Dir(external.Dir), external.Dir); err != nil {
		t.Fatal("authorized worktree denied")
	}
	w := evidencePost(app, "mcp/selfcheck", "{}")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "protocolVersion") || !strings.Contains(w.Body.String(), "tongtou_observe") {
		t.Fatalf("selfcheck: %d %s", w.Code, w.Body)
	}
	server, err := newMCPServer(app.state, app.worktree)
	if err != nil {
		t.Fatal(err)
	}
	response, ok := server.HandleLine(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tongtou_observe"}}`))
	if !ok || !bytes.Contains(response, []byte(`audit_chain_count\":1`)) {
		t.Fatalf("observation: %s", response)
	}
}

func TestWebB3ConcurrentEvidencePins(t *testing.T) {
	app := evidenceTestApp(t, "")
	const pairs = 4
	errs := make(chan error, pairs*2)
	for i := range pairs {
		go func() {
			result, err := sealArtifact(app.state, "note.txt", []byte(fmt.Sprintf("objective: sample %d", i)))
			if err == nil {
				var report evidenceReport
				report, err = verifyStoredEvidence(app.state, result.PackID, result.AnchorSHA256, nil)
				if err == nil && report.Status != "LOCAL_PASS" {
					err = errors.New("unexpected pin during concurrent verification")
				}
			}
			errs <- err
		}()
		go func() {
			_, err := runDemoExperiment(false)
			errs <- err
		}()
	}
	for range pairs * 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if n, err := app.state.audit.VerifyAuditChain(); err != nil || n != pairs {
		t.Errorf("audit count=%d err=%v", n, err)
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStudioModelsAndSessionKeys(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	// Verify Safari-safe Referrer-Policy on static root
	root := webRequest(app, "/", "", "127.0.0.1:5000", "")
	if root.Code != 200 || root.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("unexpected static headers: code=%d ref=%q", root.Code, root.Header().Get("Referrer-Policy"))
	}

	w := webRequest(app, "/api/v1/models", app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if w.Code != 200 {
		t.Fatalf("models: %d %s", w.Code, w.Body.String())
	}
	var payload struct {
		Models []studioModel `json:"models"`
	}
	// 8 CLIs (agy, agy-claude, grok, codex, claude, gemini, qwen, kimi) + 5 official subscriptions + 10 APIs/Ollama + 1 simulator = 24
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || len(payload.Models) != 24 {
		t.Fatalf("expected 24 models, got %d err=%v", len(payload.Models), err)
	}
	var sawAGYClaude, sawOfficialClaude, subCount int
	for _, m := range payload.Models {
		if m.Route == "cli:agy-claude" && strings.Contains(m.Label, "AGY") {
			sawAGYClaude = 1
		}
		if m.Route == "cli:claude" && strings.Contains(m.Label, "官方") {
			sawOfficialClaude = 1
		}
		if m.Group == "subscription" && strings.HasPrefix(m.Route, "sub:") {
			subCount++
		}
	}
	if sawAGYClaude == 0 || sawOfficialClaude == 0 || subCount != 5 {
		t.Fatalf("expected agy-claude=%d official-claude=%d subs=%d", sawAGYClaude, sawOfficialClaude, subCount)
	}

	// Verify setting a monthly subscription Coding Plan key in session RAM works independently of pay-as-you-go API
	subKeyBody := `{"provider":"glm-coding","api_key":"sk-sub-glm-coding-test-key","model":"glm-5"}`
	sw := workbenchRequest(app, "POST", "session/keys", subKeyBody, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), `"provider":"glm-coding"`) {
		t.Fatalf("subscription session key failed: %d %s", sw.Code, sw.Body.String())
	}

	// Set a session-scoped API key in RAM and confirm it is NEVER echoed back
	const secret = "sk-synthetic-session-only-998877"
	setResp := workbenchRequest(app, "POST", "session/keys",
		`{"provider":"deepseek","api_key":"`+secret+`","model":"deepseek-reasoner"}`,
		app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if setResp.Code != 200 || strings.Contains(setResp.Body.String(), secret) {
		t.Fatalf("set key failed or leaked: %d", setResp.Code)
	}
	var afterSet struct {
		Models []studioModel `json:"models"`
	}
	if err := json.Unmarshal(setResp.Body.Bytes(), &afterSet); err != nil {
		t.Fatal(err)
	}
	foundReady := false
	for _, m := range afterSet.Models {
		if m.Route == "api:deepseek" && m.Ready && m.KeySource == "session" && m.ActiveModel == "deepseek-reasoner" {
			foundReady = true
		}
	}
	if !foundReady {
		t.Fatal("deepseek not marked ready after session key config")
	}

	// Clear session key
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/session/keys?provider=deepseek", nil)
	delReq.Host = "127.0.0.1:5000"
	delReq.Header.Set("X-Tongtou-Token", app.token)
	delReq.Header.Set("Origin", "http://127.0.0.1:5000")
	delW := httptest.NewRecorder()
	app.handler().ServeHTTP(delW, delReq)
	if delW.Code != 200 {
		t.Fatalf("delete key: %d", delW.Code)
	}
}

func TestStudioStreamTrioAndSeal(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	body := `{
		"prompt":"Check release key sk-synthetic1234567890",
		"mode":"trio",
		"locale":"zh-CN",
		"seats":[
			{"role":"lead","route":"sim:offline"},
			{"role":"deputy_a","route":"sim:offline"},
			{"role":"deputy_b","route":"sim:offline"}
		]
	}`
	w := workbenchRequest(app, "POST", "stream", body, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if w.Code != 200 {
		t.Fatalf("stream status %d: %s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	if strings.Contains(raw, "synthetic1234567890") {
		t.Fatal("stream leaked unredacted secret")
	}
	for _, want := range []string{"event: meta", "event: delta", "event: seat_done", "event: done"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing SSE event %q in %s", want, raw[:min(400, len(raw))])
		}
	}

	// Thread saved & queryable
	thResp := webRequest(app, "/api/v1/threads", app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	var list struct {
		Threads []threadSummary `json:"threads"`
	}
	if thResp.Code != 200 || json.Unmarshal(thResp.Body.Bytes(), &list) != nil || len(list.Threads) != 1 {
		t.Fatalf("threads list failed: %d %s", thResp.Code, thResp.Body.String())
	}
	fullResp := webRequest(app, "/api/v1/threads/get?id="+list.Threads[0].ID, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	var th studioThread
	if fullResp.Code != 200 || json.Unmarshal(fullResp.Body.Bytes(), &th) != nil || len(th.Turns) != 1 || len(th.Turns[0].Seats) != 3 {
		t.Fatalf("thread get failed: %d %s", fullResp.Code, fullResp.Body.String())
	}

	// 1-click seal works directly on streamed run_id
	sealResp := workbenchRequest(app, "POST", "run/seal", `{"run_id":"`+th.Turns[0].RunID+`"}`, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if sealResp.Code != 200 || !strings.Contains(sealResp.Body.String(), `"anchor_sha256"`) {
		t.Fatalf("seal streamed run failed: %d %s", sealResp.Code, sealResp.Body.String())
	}

	// Workspace refuses private state dir
	wsResp := workbenchRequest(app, "POST", "workspace", `{"path":`+jsonQuote(app.state.dir)+`}`, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if wsResp.Code != 400 {
		t.Fatalf("workspace accepted private state dir: %d", wsResp.Code)
	}
}

func TestStudioConvergePersistenceAndFileConfinement(t *testing.T) {
	stateDir := testStateDir(t)
	workDir := t.TempDir()
	packWrite(t, workDir+"/main.go", []byte("package demo\n// token=sk-synthetic9988776655\n"))
	packWrite(t, workDir+"/.env", []byte("SECRET=never-expose\n"))

	app, err := newConfiguredWebApp("zh-CN", stateDir, workDir, false)
	if err != nil {
		t.Fatal(err)
	}
	filesResp := webRequest(app, "/api/v1/workspace/files", app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if filesResp.Code != 200 || strings.Contains(filesResp.Body.String(), ".env") || !strings.Contains(filesResp.Body.String(), "main.go") {
		t.Fatalf("workspace files filtering failed: %d %s", filesResp.Code, filesResp.Body.String())
	}
	if _, err := readSafeWorkspaceFile(workDir, stateDir, ".env"); err == nil {
		t.Fatal("accepted .env attachment")
	}
	if _, err := readSafeWorkspaceFile(workDir, stateDir, "../outside.txt"); err == nil {
		t.Fatal("accepted path traversal")
	}

	// Run full 3-phase Auto-Converge pipeline (draft -> cross_exam -> verdict)
	body := `{
		"prompt":"Audit architecture boundaries",
		"mode":"trio",
		"pipeline":"converge",
		"files":["main.go"],
		"locale":"zh-CN",
		"seats":[
			{"role":"lead","route":"sim:offline"},
			{"role":"deputy_a","route":"sim:offline"},
			{"role":"deputy_b","route":"sim:offline"}
		]
	}`
	w := workbenchRequest(app, "POST", "stream", body, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if w.Code != 200 {
		t.Fatalf("converge stream failed: %d %s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	for _, want := range []string{`"phase":"draft"`, `"phase":"cross_exam"`, `"phase":"verdict"`, "event: done"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing converge phase %q", want)
		}
	}

	// Re-open fresh webApp on same stateDir -> verify persistent threads.json restored cleanly!
	app2, err := newConfiguredWebApp("zh-CN", stateDir, workDir, false)
	if err != nil {
		t.Fatal(err)
	}
	list := app2.studio.listThreads()
	if len(list) != 1 || !list[0].Converged {
		t.Fatalf("expected persisted converged thread, got %+v", list)
	}
	th := app2.studio.getThread(list[0].ID)
	if th == nil || len(th.Turns) != 1 || len(th.Turns[0].Critiques) != 3 || th.Turns[0].Synthesis == "" {
		t.Fatalf("persisted thread incomplete: %+v", th)
	}
	turn := th.Turns[0]
	if len(turn.SynthesisSHA16) != 16 || len(turn.Votes) != 3 || len(turn.Envelopes) < 7 {
		t.Fatalf("expected Caliber-A sha256_16, 3 votes, and >=7 protocol envelopes: sha=%q votes=%d envs=%d",
			turn.SynthesisSHA16, len(turn.Votes), len(turn.Envelopes))
	}
	for _, v := range turn.Votes {
		if v.Verdict != "ACCEPT" || v.Blockers != 0 || v.SHA25616 != turn.SynthesisSHA16 {
			t.Fatalf("unexpected vote record: %+v", v)
		}
	}
	// Verify #17 encrypted transcript was persisted automatically
	trSum, err := app2.state.transcripts.SnapshotSummary()
	if err != nil || trSum.SessionCount < 1 {
		t.Fatalf("expected encrypted transcript saved: %+v err=%v", trSum, err)
	}

	// Verify point-to-point seat handoff (FromSeat -> ToSeat)
	ho := workbenchRequest(app2, "POST", "handoff", `{
		"thread_id":`+jsonQuote(th.ID)+`,
		"run_id":`+jsonQuote(turn.RunID)+`,
		"from_role":"deputy_b",
		"to_role":"lead",
		"to_route":"sim:offline",
		"content":"Verify boundary check"
	}`, app2.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if ho.Code != 200 || !strings.Contains(ho.Body.String(), `"kind":"handoff"`) {
		t.Fatalf("handoff failed: %d %s", ho.Code, ho.Body.String())
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type memKeyVault struct {
	items map[string]string
}

func (m *memKeyVault) Supported() bool { return true }
func (m *memKeyVault) Put(acct, sec string) error {
	m.items[acct] = sec
	return nil
}
func (m *memKeyVault) Get(acct string) (string, error) { return m.items[acct], nil }
func (m *memKeyVault) Delete(acct string) error {
	delete(m.items, acct)
	return nil
}

func TestKeyVaultDynamicScrubAndSelfCheck(t *testing.T) {
	stateDir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", stateDir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	vault := &memKeyVault{items: map[string]string{}}
	app.studio.EnableOSKeychain(vault)

	// Custom domestic UUID-style subscription key (no "sk-" prefix!)
	const customSubSecret = "ark-99887766-5544-3322-1100-customsubkey"
	res := workbenchRequest(app, "POST", "session/keys",
		`{"provider":"doubao-coding","api_key":"`+customSubSecret+`","model":"ark-code-latest","persist_keychain":true}`,
		app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if res.Code != 200 || vault.items["doubao-coding"] != customSubSecret {
		t.Fatalf("keychain save failed: %d %v", res.Code, vault.items)
	}

	// Simulate user accidentally pasting their custom subscription key into a chat turn
	app.studio.upsertTurn("th-scrubtest01", "solo", threadTurn{
		ID: "t1", RunID: "r1", Prompt: "My key is " + customSubSecret + " help me debug",
		Seats: []threadSeatTurn{{Role: "lead", Route: "sim:offline", Status: "done", Output: "Echo " + customSubSecret}},
	})
	th := app.studio.getThread("th-scrubtest01")
	if strings.Contains(th.Turns[0].Prompt, customSubSecret) || strings.Contains(th.Turns[0].Seats[0].Output, customSubSecret) {
		t.Fatal("dynamic secret scrubber failed to remove configured custom key from persisted thread")
	}

	// Run live zero-leakage disk self-check: must scan stateDir and find ZERO plaintext keys!
	sc := webRequest(app, "/api/v1/security/selfcheck", app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if sc.Code != 200 || strings.Contains(sc.Body.String(), customSubSecret) {
		t.Fatalf("selfcheck failed or leaked secret: %d %s", sc.Code, sc.Body.String())
	}
	var report struct {
		OK            bool `json:"ok"`
		PlaintextHits int  `json:"disk_plaintext_keys_found"`
		KeychainCount int  `json:"keychain_keys_count"`
		FilesScanned  int  `json:"files_scanned"`
	}
	if err := json.Unmarshal(sc.Body.Bytes(), &report); err != nil || !report.OK || report.PlaintextHits != 0 || report.KeychainCount != 1 || report.FilesScanned < 1 {
		t.Fatalf("unexpected selfcheck report: %+v err=%v", report, err)
	}

	// Reload a fresh app against the same stateDir + vault -> key reloads from OS Keychain with 0 disk plaintext
	appReload, err := newConfiguredWebApp("zh-CN", stateDir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	appReload.studio.EnableOSKeychain(vault)
	p, _ := lookupStudioHTTPPreset("doubao-coding")
	k, src, _ := appReload.studio.lookupKey(p)
	if k != customSubSecret || src != "keychain" {
		t.Fatalf("expected keychain reload, got src=%q", src)
	}

	// Panic wipe must clear both RAM and OS Keychain
	pw := workbenchRequest(appReload, "POST", "security/panic-wipe", `{}`, appReload.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if pw.Code != 200 || len(vault.items) != 0 {
		t.Fatalf("panic wipe failed: %d vault=%v", pw.Code, vault.items)
	}

	// Quotas endpoint must return read-only per-route quota metadata cleanly
	qr := webRequest(appReload, "/api/v1/quotas", appReload.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if qr.Code != 200 || !strings.Contains(qr.Body.String(), `"cli:grok"`) || !strings.Contains(qr.Body.String(), `"local:ollama"`) {
		t.Fatalf("quotas endpoint failed: %d %s", qr.Code, qr.Body.String())
	}
}

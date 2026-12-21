package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func makeBriefTestApp(t *testing.T) *webApp {
	t.Helper()
	t.Setenv("TONGTOU_DISABLE_BRIEF_BRIDGE", "0")
	return &webApp{
		state:        &localState{dir: briefTestDir(t)},
		studio:       newStudioState(briefTestDir(t), ""),
		token:        strings.Repeat("a", 64),
		listenAddr:   "127.0.0.1:17788",
		listenOrigin: "http://127.0.0.1:17788",
		execSeatHook: func(context.Context, seatExecSpec, deltaFunc) error {
			t.Error("archive invoked a seat")
			return errors.New("unexpected seat invocation")
		},
	}
}

func briefTestDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func briefRequest(app *webApp, method, path string, payload any) *http.Request {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	r := httptest.NewRequest(method, "/api/v1/briefs"+path, bytes.NewReader(raw))
	r.Host = app.listenAddr
	r.Header.Set("X-Tongtou-Token", app.token)
	if method == http.MethodPost {
		r.Header.Set("Origin", app.listenOrigin)
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func recordBrief(app *webApp, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, r)
	return w
}

func briefStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d: %s", w.Code, want, w.Body.String())
	}
}

func briefObject(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	briefStatus(t, w, http.StatusOK)
	var data map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	return data
}

func briefPreviewReq(app *webApp, direction, input string) *http.Request {
	return briefRequest(app, http.MethodPost, "/preview", map[string]string{"direction": direction, "text": input})
}

func briefPreviewID(t *testing.T, app *webApp, input string) string {
	t.Helper()
	id, _ := briefObject(t, recordBrief(app, briefPreviewReq(app, "inbound", input)))["preview_id"].(string)
	if id == "" {
		t.Fatal("inbound preview lacks an ID")
	}
	return id
}

func briefCommitReq(app *webApp, previewID, action, requestID string) *http.Request {
	return briefRequest(app, http.MethodPost, "/commit", map[string]string{"preview_id": previewID, "action": action, "request_id": requestID})
}

func TestBriefAllowlist(t *testing.T) {
	want := map[string]string{
		"gemini": "https://gemini.google.com/app", "chatgpt": "https://chatgpt.com/",
		"grok": "https://grok.com/", "claude": "https://claude.ai/",
		"kimi": "https://kimi.moonshot.cn/", "deepseek": "https://chat.deepseek.com/",
		"qwen": "https://chat.qwen.ai/", "doubao": "https://www.doubao.com/",
	}
	app := makeBriefTestApp(t)
	if asset := webRequest(app, "/brief_bridge.js", "", app.listenAddr, ""); asset.Code != 200 || asset.Body.Len() == 0 {
		t.Fatal("brief bridge drawer script is missing from embedded assets")
	}
	w := recordBrief(app, briefRequest(app, http.MethodGet, "/providers", nil))
	briefStatus(t, w, 200)
	var data struct {
		Providers []struct {
			ID      string `json:"id"`
			Label   string `json:"label"`
			URL     string `json:"url"`
			Primary bool   `json:"primary"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Providers) != len(want) {
		t.Fatalf("provider count = %d", len(data.Providers))
	}
	for _, p := range data.Providers {
		if p.URL != want[p.ID] || p.Label == "" ||
			p.Primary != (p.ID != "claude" && p.ID != "qwen" && p.ID != "doubao") {
			t.Errorf("unexpected provider %+v", p)
		}
		delete(want, p.ID)
		if _, ok := validateBriefHomepageURL(p.URL); !ok {
			t.Errorf("rejected %q", p.URL)
		}
		for _, url := range []string{p.URL + "?a=b", p.URL + "#x", p.URL + "sub",
			strings.Replace(p.URL, "https:", "http:", 1), " " + p.URL} {
			if _, ok := validateBriefHomepageURL(url); ok {
				t.Errorf("accepted %q", url)
			}
		}
	}
	if _, ok := validateBriefHomepageURL("https://unlisted.example/"); ok {
		t.Error("unlisted host accepted")
	}
	badProvider := briefRequest(app, http.MethodPost, "/preview", map[string]string{
		"direction": "outbound", "text": "test", "provider_id": "https://chatgpt.com/",
	})
	briefStatus(t, recordBrief(app, badProvider), 400)
}

func TestBriefWriteGuard(t *testing.T) {
	app := makeBriefTestApp(t)
	for _, tc := range []struct {
		name string
		edit func(*http.Request)
		code int
	}{
		{"cross-port origin", func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:9999") }, 403},
		{"different loopback alias", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:17788") }, 403},
		{"different scheme", func(r *http.Request) { r.Header.Set("Origin", "https://127.0.0.1:17788") }, 403},
		{"cross-port host", func(r *http.Request) { r.Host = "127.0.0.1:9999" }, 403},
		{"non-loopback host", func(r *http.Request) { r.Host = "external.example:17788" }, 403},
		{"non-loopback origin", func(r *http.Request) { r.Header.Set("Origin", "http://external.example") }, 403},
		{"missing origin", func(r *http.Request) { r.Header.Del("Origin") }, 403},
		{"duplicate origin", func(r *http.Request) { r.Header.Add("Origin", app.listenOrigin) }, 403},
		{"missing token", func(r *http.Request) { r.Header.Del("X-Tongtou-Token") }, 401},
		{"missing media type", func(r *http.Request) { r.Header.Del("Content-Type") }, 415},
		{"wrong media type", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, r := range []*http.Request{briefPreviewReq(app, "outbound", "test"),
				briefCommitReq(app, "unknown", "archive", "guard-test")} {
				tc.edit(r)
				briefStatus(t, recordBrief(app, r), tc.code)
			}
		})
	}
}

func TestBriefLimits(t *testing.T) {
	app := makeBriefTestApp(t)
	for _, tc := range []struct {
		direction string
		max       int
	}{{"outbound", 64 << 10}, {"inbound", 256 << 10}} {
		t.Run(tc.direction, func(t *testing.T) {
			text := strings.Repeat("界", tc.max/3) + strings.Repeat("x", tc.max%3)
			briefStatus(t, recordBrief(app, briefPreviewReq(app, tc.direction, text)), 200)
			if w := recordBrief(app, briefPreviewReq(app, tc.direction, text+"x")); w.Code != 413 && w.Code != 400 {
				t.Fatalf("oversize payload status %d", w.Code)
			}
		})
	}
	briefStatus(t, recordBrief(app, briefPreviewReq(app, "inbound", strings.Repeat("x", 321<<10))), 413)
	limited := false
	for range 31 {
		w := recordBrief(app, briefPreviewReq(app, "outbound", "small"))
		if w.Code == 429 {
			limited = true
			break
		}
		briefStatus(t, w, 200)
	}
	if !limited {
		t.Fatal("write quota did not engage")
	}
	briefStatus(t, recordBrief(app, briefRequest(app, http.MethodGet, "/providers", nil)), 200)
}

func TestBriefArchiveAndKillSwitch(t *testing.T) {
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	key := "sk-" + "synthetic00000001"
	path := "/Users/" + "synthetic/private/brief.md"
	input := "Research notes " + key + " " + path
	out := briefRequest(app, http.MethodPost, "/preview", map[string]string{
		"direction": "outbound", "text": input, "provider_id": "chatgpt",
	})
	p := briefObject(t, recordBrief(app, out))
	clean, _ := p["text"].(string)
	digest := sha256.Sum256([]byte(clean))
	if clean == "" || clean == input || redact.VerifyCleanMixedText([]byte(clean)) != nil ||
		p["provider_url"] != "https://chatgpt.com/" || p["sha256_16"] != hex.EncodeToString(digest[:8]) {
		t.Fatal("invalid outbound preview")
	}
	id := briefPreviewID(t, app, input)
	briefStatus(t, recordBrief(app, briefCommitReq(app, id, "invalid", "brief-invalid")), 400)
	archived := recordBrief(app, briefCommitReq(app, id, "archive", "brief-archive"))
	receipt := briefObject(t, archived)
	receiptID, _ := receipt["id"].(string)
	if receiptID == "" || receipt["model_calls"] != float64(0) || receipt["state"] != "stored" ||
		receipt["action"] != "archive" || receipt["sha256_16"] != p["sha256_16"] || receipt["text"] != clean {
		t.Fatalf("archive receipt incomplete: %v", receipt)
	}
	briefStatus(t, recordBrief(app, briefCommitReq(app, id, "archive", "different-request")), 404)

	// Retry from a fresh in-memory session to prove request IDs survive restart.
	restarted := makeBriefTestApp(t)
	restarted.state, restarted.studio = app.state, app.studio
	duplicate := briefObject(t, recordBrief(restarted, briefCommitReq(restarted, id, "archive", "brief-archive")))
	if duplicate["id"] != receiptID {
		t.Fatal("idempotent retry returned a different receipt")
	}
	files, err := filepath.Glob(filepath.Join(app.state.dir, "briefs", "*", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archive files = %v, %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(key)) || bytes.Contains(raw, []byte(path)) ||
		redact.VerifyCleanFinalBytes(raw) != nil {
		t.Fatal("stored receipt failed final-byte verification")
	}

	t.Setenv("TONGTOU_DISABLE_BRIEF_BRIDGE", "1")
	noToken := briefPreviewReq(app, "outbound", "test")
	noToken.Header.Del("X-Tongtou-Token")
	briefStatus(t, recordBrief(app, noToken), 503)
	briefStatus(t, recordBrief(app, briefCommitReq(app, id, "archive", "brief-archive")), 503)
	list := briefObject(t, recordBrief(app, briefRequest(app, http.MethodGet, "", nil)))
	items, _ := list["receipts"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != receiptID {
		t.Fatal("stored receipt missing from read-only list")
	}
	detail := briefObject(t, recordBrief(app, briefRequest(app, http.MethodGet, "/get?id="+receiptID, nil)))
	if detail["id"] != receiptID || detail["text"] != clean {
		t.Fatal("stored detail missing in read-only mode")
	}
	briefStatus(t, recordBrief(app, briefRequest(app, http.MethodGet, "/providers", nil)), 200)
}

func briefAdvanceHead(t *testing.T, dir string) {
	t.Helper()
	hunkTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.test",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
		"commit", "--allow-empty", "-qm", "advance HEAD")
}

func TestBriefPreviewDrift(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
	}{{"expiry", 410}, {"workspace", 409}, {"lineup", 409}, {"revision", 409}, {"capability", 409}, {"final wire", 422}} {
		t.Run(tc.name, func(t *testing.T) {
			app := makeBriefTestApp(t)
			briefTestRequireStore(t, app.state.dir)
			if tc.name == "revision" {
				hunkTestGit(t, app.studio.workspace, "init", "--template=", "-q")
				briefAdvanceHead(t, app.studio.workspace)
			}
			id := briefPreviewID(t, app, "ready to archive")
			switch tc.name {
			case "expiry":
				p := app.briefs.previews[id]
				p.expiresAt = time.Now().Add(-time.Second)
				app.briefs.previews[id] = p
			case "workspace":
				if _, err := app.studio.setWorkspace(briefTestDir(t)); err != nil {
					t.Fatal(err)
				}
			case "lineup":
				app.studio.threads = []*studioThread{{Worktree: app.studio.workspace, Turns: []threadTurn{{Seats: []threadSeatTurn{{Role: "lead", Route: "cli:grok", Model: "grok-4.7"}}}}}}
			case "revision":
				briefAdvanceHead(t, app.studio.workspace)
			case "capability":
				app.token = strings.Repeat("b", 64)
			case "final wire":
				p := app.briefs.previews[id]
				p.text = "sk-" + "synthetic00000002"
				app.briefs.previews[id] = p
			}
			briefStatus(t, recordBrief(app, briefCommitReq(app, id, "archive", "drift-test")), tc.code)
		})
	}
}

func briefTestRequireStore(t *testing.T, base string) {
	t.Helper()
	store, err := openBriefStore(filepath.Join(base, "store-probe"), strings.Repeat("a", 64), true)
	if errors.Is(err, errBriefStoreUnsupportedPlatform) {
		t.Skip("brief store unavailable on this platform")
	} else if err != nil {
		t.Fatal(err)
	}
	store.close()
}

func TestBriefStoreTree(t *testing.T) {
	base := briefTestDir(t)
	briefTestRequireStore(t, base)
	root := filepath.Join(base, "briefs")
	ws, receipt := strings.Repeat("a", 64), strings.Repeat("b", 64)
	store, err := openBriefStore(root, ws, true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	for _, invalid := range []string{"../" + ws, "..", ws + "/sub", ws + "\\sub"} {
		if unexpected, err := openBriefStore(root, invalid, true); err == nil {
			unexpected.close()
			t.Fatalf("accepted invalid workspace ID %q", invalid)
		}
		if _, err := store.read(invalid); err == nil {
			t.Fatalf("accepted invalid receipt ID %q", invalid)
		}
		if err := store.write(invalid, []byte("{}")); err == nil {
			t.Fatalf("wrote invalid receipt ID %q", invalid)
		}
	}
	outside, linkedRoot, linkedWS := briefTestDir(t), filepath.Join(base, "outer"), strings.Repeat("c", 64)
	for _, path := range []string{linkedRoot, filepath.Join(root, linkedWS)} {
		if err := os.Symlink(outside, path); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{{linkedRoot, ws}, {root, linkedWS}} {
		if alias, err := openBriefStore(pair[0], pair[1], true); err == nil {
			alias.close()
			t.Fatalf("followed symlink for %s / %s", pair[0], pair[1])
		}
	}
	dir, outsideFile := filepath.Join(root, ws), filepath.Join(outside, "untouched.json")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		make func(string) error
	}{
		{"symlink", func(name string) error { return os.Symlink(outsideFile, name) }},
		{"hardlink", func(name string) error { return os.Link(outsideFile, name) }},
		{"directory", func(name string) error { return os.Mkdir(name, 0700) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := filepath.Join(dir, receipt+".json")
			if err := tc.make(name); err != nil {
				t.Fatal(err)
			}
			defer os.Remove(name)
			if _, err := store.read(receipt); err == nil {
				t.Fatal("read a non-regular or multiply linked receipt")
			}
			if store.write(receipt, []byte("{}")) == nil {
				t.Fatal("replaced an unsafe receipt target")
			}
		})
	}
	original, replacement := []byte(`{"value":"held"}`), []byte(`{"value":"replacement"}`)
	if store.write(receipt, original) != nil || os.WriteFile(filepath.Join(outside, receipt+".json"), replacement, 0600) != nil ||
		os.Rename(dir, filepath.Join(root, "retired")) != nil || os.Symlink(outside, dir) != nil {
		t.Fatal("setup dirfd swap failed")
	}
	if got, err := store.read(receipt); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("dirfd read = %q, %v", got, err)
	}
}

func TestBriefStoreCrashRecoveryAndConcurrentPublish(t *testing.T) {
	base := briefTestDir(t)
	briefTestRequireStore(t, base)
	root := filepath.Join(base, "briefs")
	ws, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	one, err := openBriefStore(root, ws, true)
	if err != nil {
		t.Fatal(err)
	}
	defer one.close()
	dir, outside := filepath.Join(root, ws), filepath.Join(base, "keep")
	original, hard, soft := filepath.Join(dir, ".tmp-deadbeef"), filepath.Join(dir, ".tmp-1111"), filepath.Join(dir, ".tmp-2222")
	if os.WriteFile(original, []byte("half"), 0600) != nil || os.WriteFile(outside, []byte("keep"), 0600) != nil ||
		os.Link(outside, hard) != nil || os.Symlink(outside, soft) != nil {
		t.Fatal("fixture setup failed")
	}
	two, err := openBriefStore(root, ws, true)
	if err != nil {
		t.Fatal(err)
	}
	defer two.close()
	results := make(chan error, 2)
	var writers sync.WaitGroup
	for _, store := range []*briefStore{one, two} {
		writers.Go(func() { results <- store.write(id, []byte("{}")) })
	}
	writers.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, os.ErrExist) {
			t.Fatalf("concurrent publish: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful writes = %d, want 1", successes)
	}
	if ids, err := one.list(); err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("archive list = %v, %v", ids, err)
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan remains: %v", err)
	}
	for _, keep := range []string{outside, hard, soft} {
		if _, err := os.Lstat(keep); err != nil {
			t.Errorf("recovery touched %s: %v", filepath.Base(keep), err)
		}
	}
}

func TestBriefDraftFillGuidanceAndZeroEligiblePreview(t *testing.T) {
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	js := webRequest(app, "/brief_bridge.js", "", app.listenAddr, "").Body.String()
	for _, want := range []string{
		"已脱敏归档并填入左席输入框（尚未发送），请检查左席输入与当前阵容后再发送",
		"脱敏文本已复制 → 请确认浏览器已切至目标订阅账号，粘贴（⌘V / Ctrl+V）并复查后，按该官网页面开启深度研究或联网搜索手动提交（各站入口随平台与套餐而异；无研究入口亦可导入普通回答）。",
		"可在 Gemini 页面选用 Deep Research 研究工具；若当前账号模型菜单可见 Neon / Pro 等档位可按需选用（第三方菜单时变，实际可用组合与检索规模由账号方案决定，本工具不作承诺）。",
		"当前没有符合条件的纯对话审阅席位（本地 CLI、未就绪或模拟席位不参与自动盲审）",
		"已授权 ${n} 家提供商，本次最多调用 ${m} 次，可能产生费用",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("brief_bridge.js missing required copy: %s", want)
		}
	}
	for _, removed := range []string{"工具 / 更多工具", "Tools / More Tools", "发给三席", "Deep Research / 长方案省额桥"} {
		if strings.Contains(js, removed) {
			t.Fatalf("brief_bridge.js retained hardcoded copy: %s", removed)
		}
	}
	cliSeats := []streamSeatReq{{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"}, {Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"}}
	p := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]any{
		"direction": "inbound", "text": "draft fill note", "readonly_seats": cliSeats, "budget_cap": 0,
	})))
	if len(p["authorized_providers"].([]any)) != 0 || p["eligible_seat_count"] != float64(0) || p["budget_cap"] != float64(0) || p["source_provenance"] != "undeclared" {
		t.Fatalf("unexpected zero-eligible preview: %v", p)
	}
	swapped := []streamSeatReq{{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"}, {Role: "deputy_a", Route: "cli:codex", Model: "gpt-5.4"}}
	briefStatus(t, recordBrief(app, briefRequest(app, http.MethodPost, "/commit", map[string]any{
		"preview_id": p["preview_id"], "action": "archive", "request_id": "fill-drift", "readonly_seats": swapped,
	})), 409)
	p2 := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]any{
		"direction": "inbound", "text": "draft fill clean", "readonly_seats": cliSeats, "budget_cap": 0, "source_provider": "google",
	})))
	archived := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/commit", map[string]any{
		"preview_id": p2["preview_id"], "action": "archive", "request_id": "fill-ok", "readonly_seats": cliSeats, "source_provider": "google",
	})))
	if archived["model_calls"] != float64(0) || archived["source_provider"] != "google" || archived["source_provenance"] != "user_declared" {
		t.Fatalf("unexpected draft-fill archive receipt: %v", archived)
	}
	briefStatus(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]any{
		"direction": "inbound", "text": "bad source", "source_provider": "invalid",
	})), 400)
}

package adapter

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestValidateProviderSpec(t *testing.T) {
	valid := ProviderSpec{
		ID:             "nvidia-nim",
		Label:          "NVIDIA NIM",
		Protocol:       ProtocolOpenAIChat,
		BaseURL:        "https://integrate.api.nvidia.com/v1",
		Auth:           AuthModeBearer,
		RequiresAPIKey: true,
		DefaultModel:   "meta/llama-3.1-70b-instruct",
		ExtraHeaders:   map[string]string{"X-Title": "Tongtou"},
	}
	if err := ValidateProviderSpec(valid); err != nil {
		t.Fatalf("expected valid spec, got %v", err)
	}

	norm := NormalizeProviderSpec(valid)
	if norm.Trust != TrustCustomRemote {
		t.Fatalf("want trust %q, got %q", TrustCustomRemote, norm.Trust)
	}
	if norm.APIKeyEnv != "TONGTOU_NVIDIA_NIM_API_KEY" {
		t.Fatalf("want auto APIKeyEnv, got %q", norm.APIKeyEnv)
	}
	if norm.ModelsPath != "/models" {
		t.Fatalf("want default models_path /models, got %q", norm.ModelsPath)
	}

	// Custom provider pointing at an official host must NEVER claim official trust.
	officialSpoof := NormalizeProviderSpec(ProviderSpec{
		ID:       "my-openai",
		Source:   SourceCustom,
		Protocol: ProtocolOpenAIChat,
		BaseURL:  "https://api.openai.com/v1",
		Trust:    TrustOfficial,
	})
	if officialSpoof.Trust != TrustCustomRemote {
		t.Fatalf("custom provider spoofed trust: got %q", officialSpoof.Trust)
	}

	// Loopback custom provider gets custom_local trust.
	local := NormalizeProviderSpec(ProviderSpec{
		ID:       "my-vllm",
		Protocol: ProtocolOpenAIChat,
		BaseURL:  "http://127.0.0.1:8000/v1",
	})
	if local.Trust != TrustCustomLocal {
		t.Fatalf("want custom_local, got %q", local.Trust)
	}

	invalidCases := []struct {
		name string
		spec ProviderSpec
	}{
		{"empty id", ProviderSpec{BaseURL: "https://example.com/v1"}},
		{"uppercase id", ProviderSpec{ID: "BadID", BaseURL: "https://example.com/v1"}},
		{"underscore id", ProviderSpec{ID: "bad_id", BaseURL: "https://example.com/v1"}},
		{"too long id", ProviderSpec{ID: strings.Repeat("a", 41), BaseURL: "https://example.com/v1"}},
		{"bad protocol", ProviderSpec{ID: "ok", Protocol: "grpc", BaseURL: "https://example.com/v1"}},
		{"remote http", ProviderSpec{ID: "ok", BaseURL: "http://example.com/v1"}},
		{"userinfo in url", ProviderSpec{ID: "ok", BaseURL: "https://user:pass@example.com/v1"}},
		{"query in url", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1?foo=bar"}},
		{"port 15721", ProviderSpec{ID: "ok", BaseURL: "http://127.0.0.1:15721/v1"}},
		{"metadata ip", ProviderSpec{ID: "ok", BaseURL: "https://169.254.169.254/v1"}},
		{"forbidden header auth", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", ExtraHeaders: map[string]string{"Authorization": "Bearer x"}}},
		{"forbidden header host", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", ExtraHeaders: map[string]string{"Host": "evil.com"}}},
		{"forbidden header cl", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", ExtraHeaders: map[string]string{"Content-Length": "10"}}},
		{"header crlf", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", ExtraHeaders: map[string]string{"X-Foo": "a\r\nb"}}},
		{"header auth missing name", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", Auth: AuthModeHeader}},
		{"explicit proxy missing url", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", ProxyMode: ProxyModeExplicit}},
		{"bad models path", ProviderSpec{ID: "ok", BaseURL: "https://example.com/v1", ModelsPath: "../secret"}},
	}
	for _, tc := range invalidCases {
		if err := ValidateProviderSpec(tc.spec); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}

	// Remote HTTP allowed only when AllowPrivateIP is true.
	if err := ValidateProviderSpec(ProviderSpec{ID: "lan-vllm", BaseURL: "http://192.168.1.50:8000/v1", AllowPrivateIP: true}); err != nil {
		t.Fatalf("expected LAN HTTP allowed with AllowPrivateIP, got %v", err)
	}
}

func TestRegistryCRUDAndPersistence(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

	subs := []ProviderSpec{{
		ID: "glm-coding", Label: "GLM Coding", VendorFamily: "glm",
		Protocol: ProtocolOpenAIChat, BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
		RequiresAPIKey: true, APIKeyEnv: "TONGTOU_GLM_CODING_KEY",
	}}
	reg, err := NewRegistry(dir, subs, lookup)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Cannot collide with built-in or subscription IDs.
	for _, reserved := range []string{"deepseek", "openai", "ollama", "glm-coding"} {
		if _, err := reg.Create(ProviderSpec{ID: reserved, BaseURL: "https://example.com/v1"}); !errors.Is(err, ErrProviderBuiltinLocked) {
			t.Fatalf("reserved %q: want ErrProviderBuiltinLocked, got %v", reserved, err)
		}
	}

	created, err := reg.Create(ProviderSpec{
		ID: "my-nim", Label: "My NIM", VendorFamily: "nvidia",
		Protocol: ProtocolOpenAIChat, BaseURL: "https://integrate.api.nvidia.com/v1/",
		RequiresAPIKey: true, DefaultModel: "meta/llama-3.1-70b-instruct",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.BaseURL != "https://integrate.api.nvidia.com/v1" || created.Source != SourceCustom {
		t.Fatalf("unexpected created spec: %+v", created)
	}

	// Duplicate rejected.
	if _, err := reg.Create(ProviderSpec{ID: "my-nim", BaseURL: "https://example.com/v1"}); !errors.Is(err, ErrProviderExists) {
		t.Fatalf("duplicate: want ErrProviderExists, got %v", err)
	}

	// File permissions 0600 on non-Windows.
	cfgPath := filepath.Join(dir, providersFileName)
	info, err := os.Lstat(cfgPath)
	if err != nil {
		t.Fatalf("stat providers.json: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("want 0600 perms, got %o", info.Mode().Perm())
	}

	// Env override updates BaseURL dynamically.
	env["TONGTOU_MY_NIM_BASE_URL"] = "https://override.example.com/v1"
	got, ok := reg.Get("my-nim")
	if !ok || got.BaseURL != "https://override.example.com/v1" {
		t.Fatalf("env override failed: ok=%v base=%q", ok, got.BaseURL)
	}
	delete(env, "TONGTOU_MY_NIM_BASE_URL")

	// Update.
	updated, err := reg.Update("my-nim", ProviderSpec{
		Label: "NIM v2", Protocol: ProtocolOpenAIChat,
		BaseURL: "https://integrate.api.nvidia.com/v1", RequiresAPIKey: true,
	})
	if err != nil || updated.Label != "NIM v2" {
		t.Fatalf("Update failed: %+v err=%v", updated, err)
	}

	// Reload into a fresh registry.
	reg2, err := NewRegistry(dir, subs, lookup)
	if err != nil {
		t.Fatalf("reload NewRegistry: %v", err)
	}
	if len(reg2.Custom()) != 1 || reg2.Custom()[0].Label != "NIM v2" {
		t.Fatalf("reloaded custom mismatch: %+v", reg2.Custom())
	}

	// Delete.
	if err := reg2.Delete("my-nim"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(reg2.Custom()) != 0 {
		t.Fatalf("expected 0 custom after delete")
	}
}

func TestStoreRejectsUnknownFieldsAndSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, providersFileName)

	// Reject unknown api_key field.
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"providers":[{"id":"x","base_url":"https://example.com/v1","api_key":"sk-secret"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCustomProviders(dir); err == nil {
		t.Fatal("expected error when providers.json contains unknown api_key field")
	}

	// Reject unsupported schema_version.
	if err := os.WriteFile(path, []byte(`{"schema_version":99,"providers":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCustomProviders(dir); err == nil {
		t.Fatal("expected error for unsupported schema_version")
	}

	if runtime.GOOS != "windows" {
		_ = os.Remove(path)
		target := filepath.Join(dir, "real.json")
		_ = os.WriteFile(target, []byte(`{"schema_version":1,"providers":[]}`), 0600)
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadCustomProviders(dir); err == nil {
			t.Fatal("expected error loading symlinked providers.json")
		}
		if err := SaveCustomProviders(dir, nil); err == nil {
			t.Fatal("expected error saving over symlinked providers.json")
		}
	}
}

func TestProviderHTTPClientSSRFAndHardening(t *testing.T) {
	// Reject InsecureSkipVerify.
	insecureBase := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if _, err := NewProviderHTTPClient(ProviderSpec{ID: "x", BaseURL: "https://example.com/v1"}, 5*time.Second, insecureBase); err == nil {
		t.Fatal("expected error for InsecureSkipVerify")
	}

	// Remote provider blocks loopback, private IP, and cloud metadata.
	remoteSpec := NormalizeProviderSpec(ProviderSpec{ID: "rem", BaseURL: "https://example.com/v1"})
	client, err := NewProviderHTTPClient(remoteSpec, 2*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := client.Transport.(*http.Transport)
	for _, addr := range []string{"127.0.0.1:443", "10.0.0.1:443", "192.168.1.1:443", "169.254.169.254:80", "127.0.0.1:15721"} {
		if conn, derr := tr.DialContext(context.Background(), "tcp", addr); !errors.Is(derr, ErrRelaySSRFBlocked) {
			if conn != nil {
				_ = conn.Close()
			}
			t.Errorf("remote dial %s: want ErrRelaySSRFBlocked, got %v", addr, derr)
		}
	}

	// AllowPrivateIP still blocks cloud metadata and port 15721.
	privSpec := NormalizeProviderSpec(ProviderSpec{ID: "lan", BaseURL: "http://127.0.0.1:8000/v1", AllowPrivateIP: true})
	privClient, err := NewProviderHTTPClient(privSpec, 2*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	privTr := privClient.Transport.(*http.Transport)
	for _, addr := range []string{"169.254.169.254:80", "127.0.0.1:15721"} {
		if conn, derr := privTr.DialContext(context.Background(), "tcp", addr); !errors.Is(derr, ErrRelaySSRFBlocked) {
			if conn != nil {
				_ = conn.Close()
			}
			t.Errorf("private dial %s: want ErrRelaySSRFBlocked, got %v", addr, derr)
		}
	}

	// Local loopback provider can talk to httptest.Server and does NOT follow redirects.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com", http.StatusFound)
	}))
	defer srv.Close()
	localSpec := NormalizeProviderSpec(ProviderSpec{ID: "loc", BaseURL: srv.URL})
	localClient, err := NewProviderHTTPClient(localSpec, 2*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := localClient.Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatalf("local GET failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("want 302 (no follow), got %d", resp.StatusCode)
	}
}

func TestCommunityTemplatesAndVendorFamily(t *testing.T) {
	tpls := CommunityTemplates()
	if len(tpls) != 10 {
		t.Fatalf("want 10 community templates, got %d", len(tpls))
	}
	for _, tpl := range tpls {
		if err := ValidateProviderSpec(tpl.Spec); err != nil {
			t.Errorf("template %q invalid: %v", tpl.Spec.ID, err)
		}
	}
	nim := ProviderSpec{ID: "nvidia-nim", VendorFamily: "gateway"}
	if got := InferVendorFamily(nim, "meta/llama-3.1-70b-instruct"); got != "meta" {
		t.Errorf("want meta, got %q", got)
	}
	if got := InferVendorFamily(nim, "deepseek-ai/DeepSeek-V3"); got != "deepseek" {
		t.Errorf("want deepseek, got %q", got)
	}
	if got := InferVendorFamily(nim, "anthropic/claude-sonnet-4"); got != "anthropic" {
		t.Errorf("want anthropic, got %q", got)
	}
	if got := InferVendorFamily(ProviderSpec{ID: "my-box", VendorFamily: "acme"}, "custom-1"); got != "acme" {
		t.Errorf("want acme, got %q", got)
	}
}

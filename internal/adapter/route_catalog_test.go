package adapter

import (
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestRouteCatalogElevenValidate(t *testing.T) {
	routes := DefaultCatalog()
	if err := ValidateCatalog(routes); err != nil {
		t.Fatal(err)
	}
	want := []string{"xAI Grok", "OpenAI Codex", "Anthropic Claude", "Google Gemini", "DeepSeek", "Alibaba Qwen", "Moonshot Kimi", "Zhipu GLM", "MiniMax", "ByteDance Doubao/Ark", "Local Ollama"}
	if len(routes) != len(want) {
		t.Fatalf("len %d", len(routes))
	}
	for i, name := range want {
		if routes[i].Entry.Vendor != name {
			t.Fatalf("vendor %s", routes[i].Entry.Vendor)
		}
		if routes[i].Entry.Status != protocol.RouteNeedsConfig || routes[i].Entry.LabelZH != "需配置" {
			t.Fatalf("default status %+v", routes[i].Entry)
		}
	}
	kimi, ok := FindRoute("cli:kimi")
	if !ok || kimi.CLIName != "kimi-code" {
		t.Fatalf("kimi %+v", kimi)
	}
	for _, id := range []string{"cli:qwen", "api:glm", "api:minimax", "api:doubao"} {
		r, ok := FindRoute(id)
		if !ok || !r.DomesticSplit || !strings.Contains(r.Kinds, "coding_plan") || !strings.Contains(r.Kinds, "regional_key") || !strings.Contains(r.Kinds, "standard_paygo") {
			t.Fatalf("domestic split %+v", r)
		}
	}
}

func TestRouteOllamaLoopback(t *testing.T) {
	r, ok := FindRoute("local:ollama")
	if !ok {
		t.Fatal("missing ollama")
	}
	if r.LoopbackURL != "http://127.0.0.1:11434" || strings.Contains(strings.ToLower(r.LoopbackURL), "localhost") {
		t.Fatal(r.LoopbackURL)
	}
	if r.Entry.EvidenceGap != "EG-16/EG-28" || r.Entry.Verified || r.Entry.Disclosure.SendsExternal == nil || *r.Entry.Disclosure.SendsExternal {
		t.Fatalf("ollama entry %+v", r.Entry)
	}
}

func TestRouteHeadlineAndFirstScreen(t *testing.T) {
	unknown := OpenAccessHeadline(false, 0)
	if unknown != "多厂商开放接入（路线核验待执行）" || strings.ContainsAny(unknown, "0123456789") || strings.Contains(unknown, "11 家已认证供应商") {
		t.Fatal(unknown)
	}
	if got := OpenAccessHeadline(true, 0); got != "多厂商开放接入，已实核 0 条路线" {
		t.Fatal(got)
	}
	view := BuildFirstScreen(DefaultCatalog())
	if view.HeadlineZH != unknown || len(view.AvailableRoutes) != 0 || len(view.CollapsedRoutes) != 11 || !view.ShowDirectConfigEntry {
		t.Fatalf("%+v", view)
	}
	if view.ConfigEntryLabelZH != "立即配置路线" || view.ConfigEntryTarget != "tongtou seats / settings:routes" {
		t.Fatalf("entry %+v", view)
	}
	routes := DefaultCatalog()
	routes[0].Entry.Status = protocol.RouteAvailable
	routes[0].Entry.LabelZH = "可用"
	routes[0].Entry.Verified = true
	view = BuildFirstScreen(routes)
	if len(view.AvailableRoutes) != 1 || view.ShowDirectConfigEntry || view.HeadlineZH != "多厂商开放接入，已实核 1 条路线" {
		t.Fatalf("filter %+v", view)
	}
	measuredZero := DefaultCatalog()
	measuredZero[0].Measured = true
	view = BuildFirstScreen(measuredZero)
	if view.HeadlineZH != "多厂商开放接入，已实核 0 条路线" {
		t.Fatal(view.HeadlineZH)
	}
}

func TestRouteLocalProjectionIsThreeState(t *testing.T) {
	facts := LocalFacts{
		BinaryFound: func(cli string) bool { return cli == "grok" || cli == "qwen" },
		CLILogin:    func(id string) bool { return id == "cli:grok" },
		APIEnv:      func(id string) bool { return id == "api:deepseek" || id == "cli:qwen" },
	}
	got := ProjectLocalReadiness(DefaultCatalog(), facts)
	byID := map[string]CatalogRoute{}
	for _, r := range got {
		byID[r.Entry.ID] = r
		if r.Entry.Verified || r.Measured {
			t.Fatalf("local projection is not vendor verification: %+v", r.Entry)
		}
		if err := r.Entry.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if byID["cli:grok"].Entry.Status != protocol.RouteAvailable {
		t.Fatal(byID["cli:grok"].Entry.Status)
	}
	if byID["cli:qwen"].Entry.Status != protocol.RouteNeedsConfig {
		t.Fatal("api env must not complete a CLI login")
	}
	if byID["api:deepseek"].Entry.Status != protocol.RouteAvailable {
		t.Fatal(byID["api:deepseek"].Entry.Status)
	}
	if byID["cli:codex"].Entry.Status != protocol.RouteUnavailable || byID["local:ollama"].Entry.Status != protocol.RouteNeedsConfig {
		t.Fatalf("codex %s ollama %s", byID["cli:codex"].Entry.Status, byID["local:ollama"].Entry.Status)
	}
	grok, _ := FindRoute("cli:grok")
	if grok.EndpointURL == "" || strings.HasSuffix(grok.EndpointURL, "api.x.ai/") || !strings.Contains(grok.EndpointURL, "/v1/") {
		t.Fatal(grok.EndpointURL)
	}
}

func TestRouteBriefBridgeHonest(t *testing.T) {
	for _, r := range DefaultCatalog() {
		if strings.Contains(r.BriefNoteZH, "零门槛") || strings.Contains(r.BriefNoteZH, "零费用") {
			t.Fatalf("overclaim %s %s", r.Entry.ID, r.BriefNoteZH)
		}
		if strings.Contains(r.Kinds, "brief_bridge") && !strings.Contains(r.BriefNoteZH, "尚未核实") {
			t.Fatalf("note %s", r.Entry.ID)
		}
	}
}

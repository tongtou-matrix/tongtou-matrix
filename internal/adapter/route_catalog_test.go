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
	if got := OpenAccessHeadline(0); got != "多厂商开放接入，已实核 0 条路线" || strings.Contains(got, "11 家已认证供应商") {
		t.Fatal(got)
	}
	view := BuildFirstScreen(DefaultCatalog())
	if len(view.AvailableRoutes) != 0 || len(view.CollapsedRoutes) != 11 || !view.ShowDirectConfigEntry || view.ConfigEntryLabelZH != "立即配置路线" {
		t.Fatalf("%+v", view)
	}
	if strings.Contains(view.HeadlineZH, "11 家已认证供应商") || strings.Contains(view.HeadlineZH, "代理拓扑") {
		t.Fatal(view.HeadlineZH)
	}
	routes := DefaultCatalog()
	routes[0].Entry.Status = protocol.RouteAvailable
	routes[0].Entry.LabelZH = "可用"
	routes[0].Entry.Verified = true
	view = BuildFirstScreen(routes)
	if len(view.AvailableRoutes) != 1 || view.AvailableRoutes[0].ID != "cli:grok" || len(view.CollapsedRoutes) != 10 || view.ShowDirectConfigEntry {
		t.Fatalf("filter %+v", view)
	}
	if view.HeadlineZH != "多厂商开放接入，已实核 1 条路线" {
		t.Fatal(view.HeadlineZH)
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

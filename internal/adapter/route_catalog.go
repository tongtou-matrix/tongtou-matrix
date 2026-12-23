package adapter

import (
	"fmt"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	gapVendorEvidence = "EG-06/EG-28"
	gapLocalEvidence  = "EG-16/EG-28"
	briefBridgeNoteZH = "简报桥只是登记入口，门槛和费用都尚未核实。"
	configEntryLabel  = "立即配置路线"
	ollamaLoopback    = "http://127.0.0.1:11434"
)

// CatalogRoute is one of the 11 unverified model-family routes (§7.2).
type CatalogRoute struct {
	Entry         protocol.RouteEntry
	CLIName       string
	ProbeHost     string
	LoopbackURL   string
	ProbeGstatic  bool
	DomesticSplit bool
	Kinds         string
	BriefNoteZH   string
}

// DefaultCatalog returns the 11 families. None is marked verified on this host.
func DefaultCatalog() []CatalogRoute {
	paygo := true
	return []CatalogRoute{
		route("cli:grok", "xAI Grok", "cli", "spark", "grok", "api.x.ai", false, false, "official_cli", "", gapVendorEvidence, paygo),
		route("cli:codex", "OpenAI Codex", "cli", "terminal", "codex", "api.openai.com", false, false, "official_cli", "", gapVendorEvidence, paygo),
		route("cli:claude", "Anthropic Claude", "cli", "badge", "claude", "api.anthropic.com", true, false, "official_cli+agy", "", gapVendorEvidence, paygo),
		route("cli:gemini", "Google Gemini", "cli", "gem", "gemini", "generativelanguage.googleapis.com", true, false, "official_cli+agy", "", gapVendorEvidence, paygo),
		route("api:deepseek", "DeepSeek", "api", "wave", "", "api.deepseek.com", false, false, "standard_paygo+brief_bridge", briefBridgeNoteZH, gapVendorEvidence, paygo),
		route("cli:qwen", "Alibaba Qwen", "cli", "layers", "qwen", "dashscope.aliyuncs.com", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH, gapVendorEvidence, paygo),
		route("cli:kimi", "Moonshot Kimi", "cli", "moon", "kimi-code", "api.moonshot.cn", false, false, "official_cli+standard_paygo+brief_bridge", briefBridgeNoteZH, gapVendorEvidence, paygo),
		route("api:glm", "Zhipu GLM", "api", "book", "", "open.bigmodel.cn", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH, gapVendorEvidence, paygo),
		route("api:minimax", "MiniMax", "api", "hex", "", "api.minimaxi.com", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH, gapVendorEvidence, paygo),
		route("api:doubao", "ByteDance Doubao/Ark", "api", "arch", "", "ark.cn-beijing.volces.com", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH, gapVendorEvidence, paygo),
		{
			Entry: protocol.RouteEntry{
				ID: "local:ollama", Vendor: "Local Ollama", Channel: "local",
				Status: protocol.RouteNeedsConfig, Icon: "loop", LabelZH: "需配置",
				Disclosure:  protocol.NewRouteDisclosure(true, false, false),
				Verified:    false,
				EvidenceGap: gapLocalEvidence,
			},
			LoopbackURL: ollamaLoopback,
			Kinds:       "local_loopback",
		},
	}
}

func route(id, vendor, channel, icon, cli, host string, gstatic, domestic bool, kinds, note, gap string, mayBill bool) CatalogRoute {
	return CatalogRoute{
		Entry: protocol.RouteEntry{
			ID: id, Vendor: vendor, Channel: channel,
			Status: protocol.RouteNeedsConfig, Icon: icon, LabelZH: "需配置",
			Disclosure:  protocol.NewRouteDisclosure(true, true, mayBill),
			Verified:    false,
			EvidenceGap: gap,
		},
		CLIName: cli, ProbeHost: host, ProbeGstatic: gstatic, DomesticSplit: domestic,
		Kinds: kinds, BriefNoteZH: note,
	}
}

// FindRoute returns a catalog copy by id.
func FindRoute(id string) (CatalogRoute, bool) {
	for _, r := range DefaultCatalog() {
		if r.Entry.ID == id {
			return r, true
		}
	}
	return CatalogRoute{}, false
}

// ValidateCatalog checks the frozen RouteEntry rules and the local endpoint ban.
func ValidateCatalog(routes []CatalogRoute) error {
	if len(routes) != 11 {
		return fmt.Errorf("catalog size %d", len(routes))
	}
	seen := make(map[string]bool, len(routes))
	for _, r := range routes {
		if err := r.Entry.Validate(); err != nil {
			return fmt.Errorf("%s: %w", r.Entry.ID, err)
		}
		if seen[r.Entry.ID] {
			return fmt.Errorf("duplicate route %s", r.Entry.ID)
		}
		seen[r.Entry.ID] = true
		blob := strings.ToLower(r.ProbeHost + " " + r.LoopbackURL)
		if strings.Contains(blob, "localhost") {
			return fmt.Errorf("%s uses a forbidden loopback name", r.Entry.ID)
		}
		if r.LoopbackURL != "" && r.LoopbackURL != ollamaLoopback {
			return fmt.Errorf("%s loopback %s", r.Entry.ID, r.LoopbackURL)
		}
		if strings.Contains(r.BriefNoteZH, "零门槛") || strings.Contains(r.BriefNoteZH, "零费用") {
			return fmt.Errorf("%s overclaims the brief bridge", r.Entry.ID)
		}
		if strings.Contains(r.Kinds, "brief_bridge") && r.BriefNoteZH == "" {
			return fmt.Errorf("%s missing brief note", r.Entry.ID)
		}
		if r.Entry.Verified {
			return fmt.Errorf("%s must stay unverified in the default catalog", r.Entry.ID)
		}
	}
	return nil
}

// OpenAccessHeadline is the §7.1 count of routes actually verified on this host.
func OpenAccessHeadline(verified int) string {
	if verified < 0 {
		verified = 0
	}
	return fmt.Sprintf("多厂商开放接入，已实核 %d 条路线", verified)
}

// FirstScreenView shows only available routes above the fold.
type FirstScreenView struct {
	HeadlineZH            string                `json:"headline_zh"`
	AvailableRoutes       []protocol.RouteEntry `json:"available_routes"`
	CollapsedRoutes       []protocol.RouteEntry `json:"collapsed_routes"`
	ShowDirectConfigEntry bool                  `json:"show_direct_config_entry"`
	ConfigEntryLabelZH    string                `json:"config_entry_label_zh,omitempty"`
}

// CountVerified counts routes whose evidence has been confirmed on this host.
func CountVerified(routes []CatalogRoute) int {
	n := 0
	for _, r := range routes {
		if r.Entry.Verified {
			n++
		}
	}
	return n
}

// BuildFirstScreen folds every non-available route and opens a config entry when none are available.
func BuildFirstScreen(routes []CatalogRoute) FirstScreenView {
	view := FirstScreenView{
		HeadlineZH:      OpenAccessHeadline(CountVerified(routes)),
		AvailableRoutes: []protocol.RouteEntry{},
		CollapsedRoutes: []protocol.RouteEntry{},
	}
	for _, r := range routes {
		if r.Entry.Status == protocol.RouteAvailable {
			view.AvailableRoutes = append(view.AvailableRoutes, r.Entry)
			continue
		}
		view.CollapsedRoutes = append(view.CollapsedRoutes, r.Entry)
	}
	if len(view.AvailableRoutes) == 0 {
		view.ShowDirectConfigEntry = true
		view.ConfigEntryLabelZH = configEntryLabel
	}
	return view
}

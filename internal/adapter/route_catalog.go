package adapter

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const (
	gapVendorEvidence  = "EG-06/EG-28"
	gapLocalEvidence   = "EG-16/EG-28"
	briefBridgeNoteZH  = "简报桥只是登记入口，门槛和费用都尚未核实。"
	configEntryLabel   = "立即配置路线"
	configEntryTarget  = "tongtou seats / settings:routes"
	headlineUnverified = "多厂商开放接入（路线核验待执行）"
	ollamaLoopback     = "http://127.0.0.1:11434"
)

// CatalogRoute is one of the 11 model-family routes (§7.2).
// Measured is set only after a real verification pass. Local projection leaves it false.
type CatalogRoute struct {
	Entry         protocol.RouteEntry
	CLIName       string
	ProbeHost     string
	EndpointURL   string
	LoopbackURL   string
	ProbeGstatic  bool
	DomesticSplit bool
	Kinds         string
	BriefNoteZH   string
	Measured      bool
}

// DefaultCatalog returns the 11 families. None is marked verified on this host.
func DefaultCatalog() []CatalogRoute {
	return []CatalogRoute{
		route("cli:grok", "xAI Grok", "cli", "spark", "grok", "https://api.x.ai/v1/models", false, false, "official_cli", ""),
		route("cli:codex", "OpenAI Codex", "cli", "terminal", "codex", "https://api.openai.com/v1/models", false, false, "official_cli", ""),
		route("cli:claude", "Anthropic Claude", "cli", "badge", "claude", "https://api.anthropic.com/v1/models", false, false, "official_cli", ""),
		route("cli:gemini", "Google Gemini", "cli", "gem", "gemini", "https://generativelanguage.googleapis.com/v1beta/models", true, false, "official_cli+agy", ""),
		route("api:deepseek", "DeepSeek", "api", "wave", "", "https://api.deepseek.com/v1/models", false, false, "standard_paygo+brief_bridge", briefBridgeNoteZH),
		route("cli:qwen", "Alibaba Qwen", "cli", "layers", "qwen", "https://dashscope.aliyuncs.com/compatible-mode/v1/models", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH),
		route("cli:kimi", "Moonshot Kimi", "cli", "moon", "kimi-code", "https://api.moonshot.cn/v1/models", false, false, "official_cli+standard_paygo+brief_bridge", briefBridgeNoteZH),
		route("api:glm", "Zhipu GLM", "api", "book", "", "https://open.bigmodel.cn/api/paas/v4/models", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH),
		route("api:minimax", "MiniMax", "api", "hex", "", "https://api.minimaxi.com/v1/models", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH),
		route("api:doubao", "ByteDance Doubao/Ark", "api", "arch", "", "https://ark.cn-beijing.volces.com/api/v3/models", false, true, "standard_paygo+coding_plan+regional_key+brief_bridge", briefBridgeNoteZH),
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

func route(id, vendor, channel, icon, cli, endpoint string, gstatic, domestic bool, kinds, note string) CatalogRoute {
	return CatalogRoute{
		Entry: protocol.RouteEntry{
			ID: id, Vendor: vendor, Channel: channel,
			Status: protocol.RouteNeedsConfig, Icon: icon, LabelZH: "需配置",
			Disclosure:  protocol.NewRouteDisclosure(true, true, true),
			Verified:    false,
			EvidenceGap: gapVendorEvidence,
		},
		CLIName: cli, ProbeHost: hostOf(endpoint), EndpointURL: endpoint,
		ProbeGstatic: gstatic, DomesticSplit: domestic, Kinds: kinds, BriefNoteZH: note,
	}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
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

// ValidateCatalog checks the frozen RouteEntry rules and the endpoint bounds.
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
		blob := strings.ToLower(r.ProbeHost + " " + r.LoopbackURL + " " + r.EndpointURL)
		if strings.Contains(blob, "localhost") {
			return fmt.Errorf("%s uses a forbidden loopback name", r.Entry.ID)
		}
		if r.LoopbackURL != "" && r.LoopbackURL != ollamaLoopback {
			return fmt.Errorf("%s loopback %s", r.Entry.ID, r.LoopbackURL)
		}
		if r.EndpointURL != "" {
			u, err := url.Parse(r.EndpointURL)
			if err != nil || u.Path == "" || u.Path == "/" {
				return fmt.Errorf("%s endpoint must name a path", r.Entry.ID)
			}
		}
		if r.Entry.ID == "cli:claude" && r.ProbeGstatic {
			return fmt.Errorf("claude must not inherit the gstatic probe")
		}
		if r.Entry.ID == "cli:gemini" && !r.ProbeGstatic {
			return fmt.Errorf("gemini must probe gstatic")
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

// OpenAccessHeadline prints the unverified sentence, or a measured count.
// measured false never emits a digit.
func OpenAccessHeadline(measured bool, verified int) string {
	if !measured {
		return headlineUnverified
	}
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
	ConfigEntryTarget     string                `json:"config_entry_target,omitempty"`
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

func verificationMeasured(routes []CatalogRoute) bool {
	for _, r := range routes {
		if r.Measured || r.Entry.Verified {
			return true
		}
	}
	return false
}

// BuildFirstScreen folds every non-available route and opens a config entry when none are available.
func BuildFirstScreen(routes []CatalogRoute) FirstScreenView {
	view := FirstScreenView{
		HeadlineZH:      OpenAccessHeadline(verificationMeasured(routes), CountVerified(routes)),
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
		view.ConfigEntryTarget = configEntryTarget
	}
	return view
}

// LocalFacts is a zero-egress view of this machine: commands and environment only.
type LocalFacts struct {
	BinaryFound func(cli string) bool
	CLILogin    func(routeID string) bool
	APIEnv      func(routeID string) bool
}

// ProjectLocalReadiness assigns the three states from local facts. It does not dial or HTTP.
func ProjectLocalReadiness(routes []CatalogRoute, facts LocalFacts) []CatalogRoute {
	out := make([]CatalogRoute, len(routes))
	for i, r := range routes {
		out[i] = projectOne(r, facts)
	}
	return out
}

func projectOne(r CatalogRoute, facts LocalFacts) CatalogRoute {
	if r.LoopbackURL != "" {
		setRouteStatus(&r, protocol.RouteNeedsConfig)
		return r
	}
	bin := facts.BinaryFound != nil && r.CLIName != "" && facts.BinaryFound(r.CLIName)
	login := facts.CLILogin != nil && facts.CLILogin(r.Entry.ID)
	env := facts.APIEnv != nil && facts.APIEnv(r.Entry.ID)
	switch {
	case r.CLIName != "" && bin && login:
		setRouteStatus(&r, protocol.RouteAvailable)
	case r.CLIName == "" && env:
		setRouteStatus(&r, protocol.RouteAvailable)
	case bin || login || env:
		setRouteStatus(&r, protocol.RouteNeedsConfig)
	default:
		setRouteStatus(&r, protocol.RouteUnavailable)
	}
	r.Entry.Verified = false
	r.Measured = false
	return r
}

func setRouteStatus(r *CatalogRoute, st protocol.RouteAvailability) {
	r.Entry.Status = st
	switch st {
	case protocol.RouteAvailable:
		r.Entry.LabelZH = "可用"
	case protocol.RouteUnavailable:
		r.Entry.LabelZH = "不可用"
	default:
		r.Entry.LabelZH = "需配置"
	}
}

// DisclosureTextZH is the three pre-click facts, safe for the inventory screen.
func DisclosureTextZH(d protocol.RouteDisclosure) string {
	return "读本地=" + zhBool(d.ReadsLocalFiles) + " 外发=" + zhBool(d.SendsExternal) + " 计费=" + zhBool(d.MayBill)
}

func zhBool(v *bool) string {
	if v == nil {
		return "未明示"
	}
	if *v {
		return "是"
	}
	return "否"
}

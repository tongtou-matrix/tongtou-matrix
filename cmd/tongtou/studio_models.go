package main

import (
	"net/url"
	"os"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

type studioEffortOpt struct {
	ID      string `json:"id"`
	LabelZH string `json:"label_zh"`
	LabelEN string `json:"label_en"`
	Default bool   `json:"default,omitempty"`
}

type studioModelVariant struct {
	ID            string            `json:"id"`
	Label         string            `json:"label"`
	Default       bool              `json:"default,omitempty"`
	DefaultEffort string            `json:"default_effort,omitempty"`
	Efforts       []studioEffortOpt `json:"efforts,omitempty"`
}

type studioModel struct {
	Route               string               `json:"route"`
	Name                string               `json:"name"`
	Label               string               `json:"label"`
	Group               string               `json:"group"` // "cli" | "api" | "local" | "simulated"
	Provider            string               `json:"provider"`
	ProviderTrust       string               `json:"provider_trust,omitempty"`
	Vendor              string               `json:"vendor"`
	VendorFamily        string               `json:"vendor_family,omitempty"`
	CatalogVersion      string               `json:"catalog_version,omitempty"`
	SubscriptionChannel string               `json:"subscription_channel,omitempty"`
	BillingMode         string               `json:"billing_mode,omitempty"`
	DefaultModel        string               `json:"default_model"`
	ActiveModel         string               `json:"active_model"`
	DefaultEffort       string               `json:"default_effort,omitempty"`
	ModelChoices        []string             `json:"model_choices,omitempty"`
	Variants            []studioModelVariant `json:"variants,omitempty"`
	Host                string               `json:"host,omitempty"`
	APIKeyEnv           string               `json:"api_key_env,omitempty"`
	Installed           bool                 `json:"installed"`
	KeyConfigured       bool                 `json:"key_configured"`
	KeySource           string               `json:"key_source,omitempty"`
	Ready               bool                 `json:"ready"`
	HealthState         string               `json:"health_state,omitempty"`
	HealthHint          string               `json:"health_hint,omitempty"`
	HealthGeneration    uint64               `json:"health_generation,omitempty"`
	HasLocalTools       bool                 `json:"has_local_tools"`
	RecommendedRoles    []string             `json:"recommended_roles,omitempty"`
	RoleTagZH           string               `json:"role_tag_zh,omitempty"`
	RoleTagEN           string               `json:"role_tag_en,omitempty"`
	InstallCommand      string               `json:"install_command,omitempty"`
	InstallURL          string               `json:"install_url,omitempty"`
}

func makeEfforts(def string, ids ...string) []studioEffortOpt {
	names := map[string][2]string{
		"low":    {"Low 极速", "Low"},
		"medium": {"Medium 标准", "Medium"},
		"high":   {"High 深思", "High"},
		"xhigh":  {"XHigh 超深", "XHigh"},
		"max":    {"Max 极限", "Max"},
	}
	out := make([]studioEffortOpt, 0, len(ids))
	for _, id := range ids {
		pair, ok := names[id]
		if !ok {
			pair = [2]string{id, id}
		}
		out = append(out, studioEffortOpt{
			ID:      id,
			LabelZH: pair[0],
			LabelEN: pair[1],
			Default: id == def,
		})
	}
	return out
}

func variantIDs(vs []studioModelVariant) []string {
	ids := make([]string, len(vs))
	for i, v := range vs {
		ids[i] = v.ID
	}
	return ids
}

var cliCatalog = map[string]struct {
	label    string
	vendor   string
	variants []studioModelVariant
}{
	"agy": {
		label:  "AGY (Antigravity)",
		vendor: "Google",
		variants: []studioModelVariant{
			{ID: "gemini-4-neon", Label: "Gemini 4 Neon", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gemini-4-carbon", Label: "Gemini 4 Carbon", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "gemini-4-hydrogen", Label: "Gemini 4 Hydrogen", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gemini-pro-orchestrator", Label: "Orchestrator"},
			{ID: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5 (AGY 内置)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
			{ID: "claude-opus-5-5", Label: "Claude Opus 5.5 (AGY 内置)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"agy-claude": {
		label:  "Claude (AGY 内置额度)",
		vendor: "Anthropic · AGY",
		variants: []studioModelVariant{
			{ID: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5 (AGY 内置)", Default: true, DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
			{ID: "claude-opus-5-5", Label: "Claude Opus 5.5 (AGY 内置)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"grok": {
		label:  "Grok CLI",
		vendor: "xAI",
		variants: []studioModelVariant{
			{ID: "grok-4.7", Label: "Grok 4.7", Default: true, DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high", "xhigh")},
			{ID: "grok-4.6", Label: "Grok 4.6", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
			{ID: "grok-4.7-build-fast", Label: "Grok 4.7 Fast", DefaultEffort: "low", Efforts: makeEfforts("low", "low", "medium")},
			{ID: "grok-4.5", Label: "Grok 4.5", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"codex": {
		label:  "Codex CLI",
		vendor: "OpenAI",
		variants: []studioModelVariant{
			{ID: "gpt-6.3-astra", Label: "GPT-6.3-Astra", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gpt-6.2-astra", Label: "GPT-6.2-Astra", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh")},
			{ID: "gpt-6.2-sol", Label: "GPT-6.2-Sol", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "gpt-6.1-sol", Label: "GPT-6.1-Sol", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "gpt-5.3-codex", Label: "GPT-5.3-Codex", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
		},
	},
	"claude": {
		label:  "Claude Code (官方独立订阅)",
		vendor: "Anthropic · CLI",
		variants: []studioModelVariant{
			{ID: "sonnet", Label: "Claude Sonnet 5.5 (官方)", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh", "max")},
			{ID: "opus", Label: "Claude Opus 5.5 (官方)", DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high", "xhigh", "max")},
			{ID: "haiku", Label: "Claude Haiku 4.5 (官方)", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
		},
	},
	"gemini": {
		label:  "Gemini CLI",
		vendor: "Google",
		variants: []studioModelVariant{
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Default: true},
			{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash"},
			{ID: "gemini-2.5-flash-lite", Label: "Gemini 2.5 Flash-Lite"},
		},
	},
	"qwen": {
		label:  "Qwen Code CLI (千问官方订阅)",
		vendor: "Alibaba",
		variants: []studioModelVariant{
			{ID: "qwen3-coder-plus", Label: "Qwen3-Coder-Plus", Default: true},
			{ID: "qwen-max", Label: "Qwen-Max"},
			{ID: "qwen-plus", Label: "Qwen-Plus"},
		},
	},
	"kimi": {
		label:  "Kimi Code CLI (官方扫码订阅)",
		vendor: "Moonshot",
		variants: []studioModelVariant{
			{ID: "kimi-k3.1-pro", Label: "Kimi K3.1 Pro", Default: true},
			{ID: "kimi-k2-0711-preview", Label: "Kimi-K2"},
		},
	},
}

type domesticCLISpec struct {
	name, provider, url, command string
}

var domesticCLISpecs = []domesticCLISpec{
	{"qwen", "qwen", "https://github.com/QwenLM/qwen-code", "npm install -g @qwen-code/qwen-code"},
	{"kimi", "kimi", "https://www.kimi.com/code", "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash"},
}

type subPlanSpec struct {
	preset   adapter.OpenAICompatPreset
	label    string
	vendor   string
	planURL  string
	variants []studioModelVariant
}

// Official monthly coding subscription channels (distinct BaseURLs & keys from pay-as-you-go APIs).
var subscriptionSpecs = []subPlanSpec{
	{
		preset:  adapter.OpenAICompatPreset{Name: "glm-coding", Provider: "glm", BaseURL: "https://open.bigmodel.cn/api/coding/paas/v4", DefaultModel: "glm-5", APIKeyEnv: "TONGTOU_GLM_CODING_KEY", RequiresAPIKey: true},
		label:   "智谱 GLM · 官方包月 (Coding Plan)",
		vendor:  "Zhipu · 包月",
		planURL: "https://open.bigmodel.cn",
		variants: []studioModelVariant{
			{ID: "glm-5", Label: "GLM-5 (包月主力)", Default: true},
			{ID: "glm-4.7", Label: "GLM-4.7"},
			{ID: "glm-4-plus", Label: "GLM-4-Plus"},
		},
	},
	{
		preset:  adapter.OpenAICompatPreset{Name: "qwen-coding", Provider: "qwen", BaseURL: "https://coding.dashscope.aliyuncs.com/v1", DefaultModel: "qwen3-coder-plus", APIKeyEnv: "TONGTOU_QWEN_CODING_KEY", RequiresAPIKey: true},
		label:   "通义千问 · 百炼包月 (Coding Plan)",
		vendor:  "Alibaba · 包月",
		planURL: "https://bailian.console.aliyun.com",
		variants: []studioModelVariant{
			{ID: "qwen3-coder-plus", Label: "Qwen3-Coder-Plus", Default: true},
			{ID: "qwen-max", Label: "Qwen-Max"},
			{ID: "qwen-plus", Label: "Qwen-Plus"},
		},
	},
	{
		preset:  adapter.OpenAICompatPreset{Name: "kimi-coding", Provider: "kimi", BaseURL: "https://api.kimi.com/coding/v1", DefaultModel: "kimi-for-coding", APIKeyEnv: "TONGTOU_KIMI_CODING_KEY", RequiresAPIKey: true},
		label:   "Kimi · 官方包月 (Kimi Code Plan)",
		vendor:  "Moonshot · 包月",
		planURL: "https://www.kimi.com/code",
		variants: []studioModelVariant{
			{ID: "kimi-for-coding", Label: "Kimi K3.1 Pro (Coding)", Default: true},
			{ID: "kimi-k2-0711-preview", Label: "Kimi-K2"},
			{ID: "moonshot-v1-auto", Label: "Moonshot-V1-Auto"},
		},
	},
	{
		preset:  adapter.OpenAICompatPreset{Name: "minimax-coding", Provider: "minimax", BaseURL: "https://api.minimaxi.com/v1", DefaultModel: "MiniMax-M4", APIKeyEnv: "TONGTOU_MINIMAX_CODING_KEY", RequiresAPIKey: true},
		label:   "MiniMax · 官方包月 (M Plan)",
		vendor:  "MiniMax · 包月",
		planURL: "https://platform.minimaxi.com",
		variants: []studioModelVariant{
			{ID: "MiniMax-M4", Label: "MiniMax-M4 (包月主力)", Default: true},
			{ID: "MiniMax-M2.5", Label: "MiniMax-M2.5"},
			{ID: "deepseek-chat", Label: "DeepSeek-Flash (M Plan内置)"},
		},
	},
	{
		preset:  adapter.OpenAICompatPreset{Name: "doubao-coding", Provider: "doubao", BaseURL: "https://ark.cn-beijing.volces.com/api/coding/v3", DefaultModel: "ark-code-latest", APIKeyEnv: "TONGTOU_ARK_CODING_KEY", RequiresAPIKey: true},
		label:   "火山方舟/豆包 · 多模型包月 (Coding Plan)",
		vendor:  "Volcengine · 包月",
		planURL: "https://console.volcengine.com/ark",
		variants: []studioModelVariant{
			{ID: "ark-code-latest", Label: "Ark-Code 智能调度", Default: true},
			{ID: "doubao-seed-code", Label: "Doubao-Seed-Code"},
			{ID: "deepseek-v3", Label: "DeepSeek-V3 (方舟包月)"},
			{ID: "glm-4-plus", Label: "GLM-4-Plus (方舟包月)"},
			{ID: "kimi-k2", Label: "Kimi-K2 (方舟包月)"},
		},
	},
}

// Without a studio only official presets are visible, including to the
// system keychain and /session/keys. Custom routes use their own write gate.
func lookupStudioHTTPPreset(name string, studio ...*studioState) (adapter.OpenAICompatPreset, bool) {
	if len(studio) == 1 && studio[0] != nil && strings.HasPrefix(name, "custom:") {
		if g, _, ok := studio[0].customGateway(name); ok {
			return g.preset(), true
		}
		return adapter.OpenAICompatPreset{}, false
	}
	if p, ok := adapter.LookupOpenAICompatPreset(name); ok {
		return p, true
	}
	for _, sp := range subscriptionSpecs {
		if sp.preset.Name == name {
			return sp.preset, true
		}
	}
	return adapter.OpenAICompatPreset{}, false
}

var apiCatalog = map[string]struct {
	label    string
	vendor   string
	variants []studioModelVariant
}{
	"deepseek": {
		label: "DeepSeek (按量 API · 无包月)", vendor: "DeepSeek",
		variants: []studioModelVariant{
			{ID: "deepseek-chat", Label: "DeepSeek-V3.2 Chat", Default: true},
			{ID: "deepseek-reasoner", Label: "DeepSeek-R1 Reasoner"},
		},
	},
	"qwen": {
		label: "通义千问 Qwen (按量 API)", vendor: "Alibaba",
		variants: []studioModelVariant{
			{ID: "qwen-plus", Label: "Qwen-Plus", Default: true},
			{ID: "qwen-max", Label: "Qwen-Max"},
			{ID: "qwen3-coder-plus", Label: "Qwen3-Coder-Plus"},
			{ID: "qwq-32b", Label: "QwQ-32B Reasoning"},
		},
	},
	"kimi": {
		label: "Kimi Moonshot (按量 API)", vendor: "Moonshot",
		variants: []studioModelVariant{
			{ID: "kimi-k2-0711-preview", Label: "Kimi-K2", Default: true},
			{ID: "moonshot-v1-auto", Label: "Moonshot-V1-Auto"},
			{ID: "kimi-thinking-preview", Label: "Kimi-Thinking"},
		},
	},
	"glm": {
		label: "智谱 GLM (按量 API)", vendor: "Zhipu",
		variants: []studioModelVariant{
			{ID: "glm-5", Label: "GLM-5", Default: true},
			{ID: "glm-4.5", Label: "GLM-4.5"},
			{ID: "glm-4-plus", Label: "GLM-4-Plus"},
		},
	},
	"minimax": {
		label: "MiniMax (按量 API)", vendor: "MiniMax",
		variants: []studioModelVariant{
			{ID: "MiniMax-M4", Label: "MiniMax-M4", Default: true},
			{ID: "MiniMax-M1", Label: "MiniMax-M1"},
		},
	},
	"doubao": {
		label: "豆包 Doubao (按量 API)", vendor: "Volcengine",
		variants: []studioModelVariant{
			{ID: "doubao-1-5-pro-32k", Label: "Doubao-1.5-Pro", Default: true},
			{ID: "doubao-1-5-thinking-pro", Label: "Doubao-1.5-Thinking"},
		},
	},
	"openai": {
		label: "OpenAI (按量 API)", vendor: "OpenAI",
		variants: []studioModelVariant{
			{ID: "gpt-4.1", Label: "GPT-4.1", Default: true},
			{ID: "o4-mini", Label: "o4-mini", DefaultEffort: "medium", Efforts: makeEfforts("medium", "low", "medium", "high")},
			{ID: "gpt-4.1-mini", Label: "GPT-4.1-mini"},
		},
	},
	"grok": {
		label: "xAI Grok (按量 API)", vendor: "xAI",
		variants: []studioModelVariant{
			{ID: "grok-4", Label: "Grok 4", Default: true, DefaultEffort: "high", Efforts: makeEfforts("high", "low", "medium", "high")},
			{ID: "grok-4-fast", Label: "Grok 4 Fast"},
		},
	},
	"gemini": {
		label: "Gemini (按量 API)", vendor: "Google",
		variants: []studioModelVariant{
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Default: true},
			{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash"},
		},
	},
	"ollama": {
		label: "本地 Ollama", vendor: "Ollama",
		variants: []studioModelVariant{
			{ID: "qwen2.5-coder:14b", Label: "Qwen2.5-Coder 14B", Default: true},
			{ID: "deepseek-r1:14b", Label: "DeepSeek-R1 14B"},
			{ID: "llama3.2", Label: "Llama 3.2"},
		},
	},
}

func (s *studioState) models() []studioModel {
	seats := collectSeats()
	out := make([]studioModel, 0, len(seats)+11)
	seatByName := map[string]SeatReadiness{}
	for _, st := range seats {
		seatByName[st.Name] = st
	}
	for _, name := range []string{"agy", "agy-claude", "grok", "codex", "claude", "gemini"} {
		lookupName := name
		provOverride := ""
		if name == "agy-claude" {
			lookupName = "agy"
			provOverride = "anthropic"
		}
		st, ok := seatByName[lookupName]
		if !ok {
			continue
		}
		c := cliCatalog[name]
		prov := st.Provider
		if provOverride != "" {
			prov = provOverride
		}
		defModel, defEffort := "default", ""
		if len(c.variants) > 0 {
			defModel = c.variants[0].ID
			defEffort = c.variants[0].DefaultEffort
		}
		subChan := "official_cli_subscription"
		if name == "agy-claude" {
			subChan = "agy_builtin_claude"
		} else if name == "claude" {
			subChan = "standalone_claude_cli"
		}
		out = append(out, studioModel{
			Route: "cli:" + name, Name: name, Label: c.label, Group: "cli",
			Provider: prov, Vendor: c.vendor,
			SubscriptionChannel: subChan, BillingMode: "subscription_quota",
			DefaultModel: defModel, ActiveModel: defModel, DefaultEffort: defEffort,
			ModelChoices: variantIDs(c.variants), Variants: c.variants,
			Installed: st.Installed, InstallCommand: st.InstallCommand, InstallURL: st.InstallURL,
		})
	}
	for _, dc := range domesticCLISpecs {
		c := cliCatalog[dc.name]
		installed := false
		if cand, err := adapter.ResolveCLI(dc.name); err == nil {
			if info, serr := os.Lstat(cand.Path); serr == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
				installed = true
			}
		}
		defModel := c.variants[0].ID
		out = append(out, studioModel{
			Route: "cli:" + dc.name, Name: dc.name, Label: c.label, Group: "cli",
			Provider: dc.provider, Vendor: c.vendor,
			SubscriptionChannel: "official_cli_subscription", BillingMode: "subscription_quota",
			DefaultModel: defModel, ActiveModel: defModel, DefaultEffort: c.variants[0].DefaultEffort,
			ModelChoices: variantIDs(c.variants), Variants: c.variants,
			Installed: installed, InstallCommand: dc.command, InstallURL: dc.url,
		})
	}
	for _, sp := range subscriptionSpecs {
		u, _ := url.Parse(sp.preset.BaseURL)
		key, src, active := s.lookupKey(sp.preset)
		defModel := sp.variants[0].ID
		if active == "" {
			active = defModel
		}
		out = append(out, studioModel{
			Route: "sub:" + sp.preset.Name, Name: sp.preset.Name, Label: sp.label, Group: "subscription",
			Provider: sp.preset.Provider, Vendor: sp.vendor,
			SubscriptionChannel: "monthly_coding_plan", BillingMode: "subscription_quota",
			DefaultModel: defModel, ActiveModel: active, ModelChoices: variantIDs(sp.variants), Variants: sp.variants,
			Host: u.Host, APIKeyEnv: sp.preset.APIKeyEnv, InstallURL: sp.planURL,
			KeyConfigured: key != "", KeySource: src, Ready: key != "",
		})
	}
	for _, p := range adapter.OpenAICompatPresets() {
		u, _ := url.Parse(p.BaseURL)
		c, has := apiCatalog[p.Name]
		label, vendor := p.Name, p.Provider
		variants := []studioModelVariant{{ID: p.DefaultModel, Label: p.DefaultModel, Default: true}}
		if has {
			label, vendor, variants = c.label, c.vendor, c.variants
		}
		key, src, active := s.lookupKey(p)
		defModel, defEffort := variants[0].ID, variants[0].DefaultEffort
		if active == p.DefaultModel && defModel != "" {
			active = defModel
		}
		if p.LocalLoopback {
			out = append(out, studioModel{
				Route: "local:" + p.Name, Name: p.Name, Label: label, Group: "local",
				Provider: p.Provider, Vendor: vendor, BillingMode: "zero_local", DefaultModel: defModel,
				ActiveModel: active, DefaultEffort: defEffort,
				ModelChoices: variantIDs(variants), Variants: variants, Host: u.Host,
				Installed: true, KeyConfigured: true, KeySource: "local", Ready: true,
			})
			continue
		}
		out = append(out, studioModel{
			Route: "api:" + p.Name, Name: p.Name, Label: label, Group: "api",
			Provider: p.Provider, Vendor: vendor, BillingMode: "api_micro_usd", DefaultModel: defModel,
			ActiveModel: active, DefaultEffort: defEffort,
			ModelChoices: variantIDs(variants), Variants: variants, Host: u.Host, APIKeyEnv: p.APIKeyEnv,
			KeyConfigured: key != "", KeySource: src, Ready: key != "",
		})
	}
	out = append(out, studioModel{
		Route: "sim:offline", Name: "offline", Label: "离线快速演示", Group: "simulated",
		Provider: "simulated", Vendor: "Local Demo", DefaultModel: "offline",
		ActiveModel: "offline", Variants: []studioModelVariant{{ID: "offline", Label: "Offline Simulator", Default: true}},
		Installed: true, KeyConfigured: true, KeySource: "local", Ready: true,
	})
	gateways, _ := s.gateways()
	for _, g := range gateways {
		p := g.preset()
		choice := gatewayModelChoice(g.Model)
		u, _ := url.Parse(g.BaseURL)
		key, src, _ := s.lookupKey(p)
		out = append(out, studioModel{
			Route: p.Name, Name: p.Name, Label: "自定义 · " + g.Name, Group: "api",
			ProviderTrust: provenance.ProviderTrustUnverifiedRelay, Provider: p.Provider, Vendor: "自定义网关 · " + u.Host, Host: u.Host,
			DefaultModel: choice, ActiveModel: choice, ModelChoices: []string{choice},
			Variants:      []studioModelVariant{{ID: choice, Label: g.Model, Default: true}},
			KeyConfigured: key != "", KeySource: src, Ready: key != "" || g.AllowLocalHTTP,
		})
	}
	home, _ := os.UserHomeDir()
	probe := studioCLIProbe{homeDir: home, getenv: os.Getenv}
	for i := range out {
		probe.annotate(&out[i])
		annotateModelCapabilities(&out[i])
		annotateModelVendor(&out[i])
	}
	return out
}

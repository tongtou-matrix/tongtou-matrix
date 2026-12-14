package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type seatRoleCharter struct {
	Role            string `json:"role"`
	PositionZH      string `json:"position_zh"`
	PositionEN      string `json:"position_en"`
	TitleZH         string `json:"title_zh"`
	TitleEN         string `json:"title_en"`
	DefaultRoute    string `json:"default_route"`
	DefaultModel    string `json:"default_model"`
	DefaultEffort   string `json:"default_effort"`
	DefaultDutyZH   string `json:"default_duty_zh"`
	DefaultDutyEN   string `json:"default_duty_en"`
	UniversalDutyZH string `json:"universal_duty_zh"`
	UniversalDutyEN string `json:"universal_duty_en"`
}

type workflowStepSpec struct {
	Step   int    `json:"step"`
	NameZH string `json:"name_zh"`
	NameEN string `json:"name_en"`
	DescZH string `json:"desc_zh"`
	DescEN string `json:"desc_en"`
}

type lineupPresetSeat struct {
	Role   string `json:"role"`
	Route  string `json:"route"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type lineupPreset struct {
	ID      string             `json:"id"`
	BadgeZH string             `json:"badge_zh"`
	BadgeEN string             `json:"badge_en"`
	DescZH  string             `json:"desc_zh"`
	DescEN  string             `json:"desc_en"`
	Default bool               `json:"default,omitempty"`
	Ready   bool               `json:"ready"`
	Seats   []lineupPresetSeat `json:"seats"`
}

func defaultRoleCharters() []seatRoleCharter {
	return []seatRoleCharter{
		{
			Role: "lead", PositionZH: "左席", PositionEN: "Left Pane",
			TitleZH: "牵头统帅 · Lead", TitleEN: "Lead Coordinator",
			DefaultRoute: "cli:agy", DefaultModel: "gemini-4-neon", DefaultEffort: "high",
			DefaultDutyZH:   "AGY 六边形战士牵头：总控拆解刀序、召集多向总线对读、消解分歧签发口径 A sha256_16 定盘综合稿、60% 自动压缩管家（疑难攻坚可同厂升档 Carbon High）。",
			DefaultDutyEN:   "AGY all-rounder Lead: task decomposition, multi-directional bus orchestration, Caliber-A sha256_16 converged synthesis, 60% auto-compact.",
			UniversalDutyZH: "全局统筹与分步拆解、召集多向交叉质询、汇总消解全部分歧并产出口径 A sha256_16 定盘综合稿。",
			UniversalDutyEN: "Task decomposition, multi-directional orchestration, conflict resolution, and Caliber-A sha256_16 synthesis.",
		},
		{
			Role: "deputy_a", PositionZH: "右上席", PositionEN: "Right-Top Pane",
			TitleZH: "架构与边界复审 · 审席 A", TitleEN: "Architecture & Boundary · Critic A",
			DefaultRoute: "cli:grok", DefaultModel: "grok-4.6", DefaultEffort: "medium",
			DefaultDutyZH:   "Grok 4.6 架构复审官：独立首轮盲审、专挑架构缺陷/协议边界漏洞与过度设计、跨席交叉质询与签票、300k 上下文清屏水位管控。",
			DefaultDutyEN:   "Grok 4.6 Architecture Reviewer: blind Round-1 critique, protocol/edge-case scrutiny, cross-examination & voting, 300k context watermark.",
			UniversalDutyZH: "异源跨厂独立盲审，重点挑出架构缺陷、协议边界遗漏与过度设计，开展交叉质询并投 ACCEPT/CONTEST 票。",
			UniversalDutyEN: "Cross-vendor blind architecture critique, protocol boundary checks, cross-examination, and ACCEPT/CONTEST voting.",
		},
		{
			Role: "deputy_b", PositionZH: "右下席", PositionEN: "Right-Bottom Pane",
			TitleZH: "编码施工与安全把关 · 审席 B", TitleEN: "Code Builder & Security · Reviewer B",
			DefaultRoute: "cli:codex", DefaultModel: "gpt-6.3-astra", DefaultEffort: "high",
			DefaultDutyZH:   "Codex Astra 6.3 编码与安全官：按落盘任务书精准编码落地（支持单写手令牌移交）、单测与竞态/安全边界穿透审查、单步收口 /new 清屏防滚雪球。",
			DefaultDutyEN:   "Codex Astra 6.3 Builder & Security: surgical code implementation on handoff, race/security boundary audit, post-slice /new reset.",
			UniversalDutyZH: "具备本机 CLI 工具时可接棒单写手精准编码并做安全/竞态穿透审查；若配置为纯云端 API 则自动锁定为纯代码与安全审查军师。",
			UniversalDutyEN: "Surgical coding + security audit when backed by a local CLI; automatically locked to advisory code/security review when backed by a cloud API.",
		},
		{
			Role: "blade", PositionZH: "左上下第 4 屏", PositionEN: "4th Challenger Pane",
			TitleZH: "顶层 Plan 与冷眼刀刃 · 第 4 屏", TitleEN: "Top-Level Plan & Cold-Eye Blade",
			DefaultRoute: "cli:agy-claude", DefaultModel: "claude-sonnet-5-5", DefaultEffort: "medium",
			DefaultDutyZH:   "Claude 好钢用在刀刃专席（默认复用 AGY 内置 Sonnet 5.5 / 顶层 Opus 5.5）：仅在正式顶层 Plan 首稿、疑难架构卡壳与发版安全终审时唤起，喂浓缩上下文一枪成稿。",
			DefaultDutyEN:   "Claude surgical blade (AGY built-in Sonnet/Opus 5.5): invoked on demand for top-level Plans, hard architectural deadlocks, and final release security sign-off.",
			UniversalDutyZH: "平时休眠省额度；仅在顶层 Plan 首稿、跨层架构难题与发版前冷眼安全终审时按需开启。",
			UniversalDutyEN: "Dormant by default to save quota; invoked on demand for top-level Plans and final cold-eye security audits.",
		},
	}
}

func defaultWorkflowSpec() []workflowStepSpec {
	return []workflowStepSpec{
		{Step: 1, NameZH: "① 规划与独立盲写", NameEN: "① Plan & Blind Draft", DescZH: "主写席统帅定边界（大任务自动拆步），各席独立产出首轮方案，防互相抄袭锚定。", DescEN: "Lead defines scope; all seats draft independently without anchoring."},
		{Step: 2, NameZH: "② 多人多向互审", NameEN: "② All-to-All Cross-Exam", DescZH: "通过 pkg/protocol 信封总线全员交叉挑刺架构与安全漏洞（支持点对点转交施工）。", DescEN: "Multi-directional critique over pkg/protocol envelopes plus targeted handoffs."},
		{Step: 3, NameZH: "③ 分歧归零定盘", NameEN: "③ Zero-Conflict Synthesis", DescZH: "分歧同轮续商直至阻塞归零，严禁求同存异或抛选择题，由主写席产出综合定盘稿。", DescEN: "Same-turn re-negotiation until blockers=0; Lead writes unified synthesis."},
		{Step: 4, NameZH: "④ 口径 A 指纹签批", NameEN: "④ Caliber-A sha256_16 Vote", DescZH: "全席对同一份 sha256_16 指纹实名签 ACCEPT (BLOCKERS: 0)，拦截同厂伪互审。", DescEN: "Every seat votes ACCEPT (BLOCKERS: 0) on identical sha256_16 digest."},
		{Step: 5, NameZH: "⑤ 封存与收口清屏", NameEN: "⑤ Seal & Slice Reset", DescZH: "签发 Ed25519 离线证据包，副席收口重置（/new）防额度膨胀，主写席过 60% 自动压缩。", DescEN: "Ed25519 evidence pack sealed; deputies reset (/new); Lead auto-compacts >=60%."},
	}
}

func annotateModelCapabilities(m *studioModel) {
	m.HasLocalTools = m.Group == "cli"
	switch m.Route {
	case "cli:agy":
		m.RecommendedRoles = []string{"lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认左席统帅", "★ Default Lead"
	case "cli:grok", "api:xai":
		m.RecommendedRoles = []string{"deputy_a"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认右上架构审", "★ Default Arch Critic"
	case "cli:codex", "api:openai":
		m.RecommendedRoles = []string{"deputy_b", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认右下编码/安全", "★ Default Code/Sec"
	case "cli:agy-claude":
		m.RecommendedRoles = []string{"blade", "deputy_a"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认第4屏Plan/刀刃", "★ Default 4th Blade"
	case "cli:claude", "api:anthropic":
		m.RecommendedRoles = []string{"blade", "lead", "deputy_b"}
		m.RoleTagZH, m.RoleTagEN = "★ Plan/统帅/编码", "★ Plan/Lead/Code"
	case "cli:qwen", "sub:qwen-coding", "api:qwen":
		m.RecommendedRoles = []string{"deputy_b", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 编码/统帅适配", "★ Code/Lead Fit"
	case "cli:kimi", "sub:kimi-coding", "api:kimi":
		m.RecommendedRoles = []string{"deputy_a", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 长文架构/统帅", "★ Long-Ctx Arch/Lead"
	case "api:deepseek":
		m.RecommendedRoles = []string{"deputy_a", "blade"}
		m.RoleTagZH, m.RoleTagEN = "★ 深度推理复审", "★ Deep Reasoning Critic"
	case "cli:gemini", "api:gemini":
		m.RecommendedRoles = []string{"deputy_a", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 架构/统帅适配", "★ Arch/Lead Fit"
	case "sub:glm-coding", "api:glm", "sub:minimax-coding", "api:minimax", "sub:doubao-coding", "api:doubao":
		m.RecommendedRoles = []string{"deputy_b", "deputy_a"}
		m.RoleTagZH, m.RoleTagEN = "★ 编码与交叉复审", "★ Code & Cross-Review"
	default:
		m.RecommendedRoles = []string{"deputy_a", "deputy_b"}
	}
}

func buildLineupPresets(models []studioModel) []lineupPreset {
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	isReady := func(routes ...string) bool {
		for _, r := range routes {
			if !byRoute[r].Ready {
				return false
			}
		}
		return true
	}
	flagship := lineupPreset{
		ID:      "flagship_default",
		BadgeZH: "🏆 官方默认旗舰三席（AGY + Grok + Codex）",
		BadgeEN: "🏆 Default Flagship Trio (AGY + Grok + Codex)",
		DescZH:  "内置默认三席位置、各自分工表与五步/分步收口工作流：左 AGY 统帅 + 右上 Grok 架构复审 + 右下 Codex 编码安全 + 第4屏内置 Claude 刀刃。",
		DescEN:  "Canonical Trio positions, division of labor, and 5-step workflow: Left AGY Lead + Right-Top Grok Arch + Right-Bottom Codex Code/Sec + 4th Blade Claude.",
		Default: true,
		Ready:   isReady("cli:agy", "cli:grok", "cli:codex"),
		Seats: []lineupPresetSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon", Effort: "high"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.6", Effort: "medium"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra", Effort: "high"},
			{Role: "blade", Route: "cli:agy-claude", Model: "claude-sonnet-5-5", Effort: "medium"},
		},
	}

	// Auto-detect best available 3-vendor local CLI trio when a default CLI is missing
	leadPrefs := []string{"cli:agy", "cli:claude", "cli:codex", "cli:qwen", "cli:kimi", "cli:gemini"}
	depAPrefs := []string{"cli:grok", "cli:gemini", "cli:kimi", "cli:claude", "api:deepseek"}
	depBPrefs := []string{"cli:codex", "cli:qwen", "cli:claude", "sub:glm-coding", "sub:qwen-coding"}
	usedProv := map[string]bool{}
	pickDistinct := func(prefs []string, fallback string) lineupPresetSeat {
		for _, r := range prefs {
			m, ok := byRoute[r]
			if ok && m.Ready && !usedProv[m.Provider] {
				usedProv[m.Provider] = true
				return lineupPresetSeat{Role: "", Route: m.Route, Model: m.DefaultModel, Effort: m.DefaultEffort}
			}
		}
		m := byRoute[fallback]
		return lineupPresetSeat{Route: fallback, Model: m.DefaultModel, Effort: m.DefaultEffort}
	}
	sLead := pickDistinct(leadPrefs, "cli:agy")
	sLead.Role = "lead"
	sDepA := pickDistinct(depAPrefs, "cli:grok")
	sDepA.Role = "deputy_a"
	sDepB := pickDistinct(depBPrefs, "cli:codex")
	sDepB.Role = "deputy_b"
	bladeRoute := "cli:claude"
	if byRoute["cli:agy-claude"].Ready && sLead.Route == "cli:agy" {
		bladeRoute = "cli:agy-claude"
	}
	bm := byRoute[bladeRoute]
	autoLocal := lineupPreset{
		ID:      "auto_ready",
		BadgeZH: "⚡ 本机已装就绪三厂最优组",
		BadgeEN: "⚡ Best Ready 3-Vendor Local Lineup",
		DescZH:  "自动扫描本机已安装/已配好密钥的模型，按「统帅 + 架构复审 + 编码安全」凑齐三家异源独立阵容。",
		DescEN:  "Automatically pairs your ready CLIs/keys across 3 distinct vendors into Lead + Arch Critic + Code/Sec.",
		Ready:   byRoute[sLead.Route].Ready && byRoute[sDepA.Route].Ready && byRoute[sDepB.Route].Ready,
		Seats: []lineupPresetSeat{
			sLead, sDepA, sDepB,
			{Role: "blade", Route: bladeRoute, Model: bm.DefaultModel, Effort: bm.DefaultEffort},
		},
	}

	cnLead := "cli:qwen"
	if !byRoute[cnLead].Ready && byRoute["cli:kimi"].Ready {
		cnLead = "cli:kimi"
	}
	cnDepA := "api:deepseek"
	if !byRoute[cnDepA].Ready && byRoute["sub:kimi-coding"].Ready {
		cnDepA = "sub:kimi-coding"
	}
	cnDepB := "sub:glm-coding"
	if !byRoute[cnDepB].Ready && byRoute["sub:qwen-coding"].Ready {
		cnDepB = "sub:qwen-coding"
	}
	cnDirect := lineupPreset{
		ID:      "cn_direct",
		BadgeZH: "🇨🇳 国内直连三厂高性价比组",
		BadgeEN: "🇨🇳 Domestic Direct 3-Vendor Lineup",
		DescZH:  "左 Qwen/Kimi CLI 本机工具牵头 + 右上 DeepSeek-R1 深度推理审架构 + 右下 GLM-5.1 Coding 编码安全审查。",
		DescEN:  "Qwen/Kimi CLI Lead + DeepSeek-R1 Architecture Reasoning + GLM-5.1 Coding Security Reviewer.",
		Ready:   isReady(cnLead, cnDepA, cnDepB),
		Seats: []lineupPresetSeat{
			{Role: "lead", Route: cnLead, Model: byRoute[cnLead].DefaultModel, Effort: byRoute[cnLead].DefaultEffort},
			{Role: "deputy_a", Route: cnDepA, Model: byRoute[cnDepA].DefaultModel, Effort: byRoute[cnDepA].DefaultEffort},
			{Role: "deputy_b", Route: cnDepB, Model: byRoute[cnDepB].DefaultModel, Effort: byRoute[cnDepB].DefaultEffort},
			{Role: "blade", Route: "api:deepseek", Model: byRoute["api:deepseek"].DefaultModel, Effort: byRoute["api:deepseek"].DefaultEffort},
		},
	}
	return []lineupPreset{flagship, autoLocal, cnDirect}
}

func (s *studioState) lineupCatalog() map[string]any {
	models := s.models()
	return map[string]any{
		"charters": defaultRoleCharters(),
		"workflow": defaultWorkflowSpec(),
		"presets":  buildLineupPresets(models),
	}
}

// capabilityAwarePermission ensures pure cloud HTTP APIs never claim local file-write permission.
func capabilityAwarePermission(reqPerm, route string, totalSeats, seatIdx int, role string) string {
	if !strings.HasPrefix(route, "cli:") {
		return "read_only"
	}
	return seatEffectivePermission(reqPerm, totalSeats, seatIdx, role)
}

func isDefaultFlagshipTrio(seats []streamSeatReq) bool {
	var hasAGY, hasGrok, hasCodex bool
	for _, st := range seats {
		switch st.Role {
		case "lead":
			hasAGY = st.Route == "cli:agy"
		case "deputy_a":
			hasGrok = st.Route == "cli:grok"
		case "deputy_b":
			hasCodex = st.Route == "cli:codex"
		}
	}
	return hasAGY && hasGrok && hasCodex
}

func roleSystemPromptForSeat(role, route, mode, effPerm, locale string, flagship bool) string {
	base := roleSystemPrompt(role, mode, locale)
	if mode == "solo" {
		return base
	}
	zh := locale == "zh-CN"
	hasCLI := strings.HasPrefix(route, "cli:")
	if flagship {
		switch role {
		case "lead":
			if zh {
				return base + "\n【默认三席旗舰分工】你是左席 AGY 六边形牵头统帅，协同右上审席 A（Grok 4.6 架构与边界复审）与右下审席 B（Codex Astra 6.3 编码落地与安全把关），负责全局拆解、消解分歧并产出口径 A sha256_16 定盘结论。"
			}
		case "deputy_a":
			if zh {
				return base + "\n【默认三席旗舰分工】你是右上审席 A（Grok 4.6 架构复审官），专责独立盲审、挑出架构漏洞/协议边界缺陷与过度设计，严禁客套附和。"
			}
		case "deputy_b":
			if zh {
				return base + "\n【默认三席旗舰分工】你是右下审席 B（Codex Astra 6.3 编码与安全官），专责代码级实现推演、单测覆盖与竞态/安全边界穿透核验。"
			}
		case "blade":
			if zh {
				return base + "\n【默认第 4 屏刀刃分工】你是 Claude 顶层战略与冷眼终审专席（好钢用在刀刃），直击跨层架构盲点、安全不变量与发版阻塞项。"
			}
		}
	} else if !hasCLI && effPerm == "read_only" {
		if zh {
			return base + "\n【能力边界护栏】当前席位通过纯云端 API 接入（无本机文件写入工具），请专注于架构/代码审查推理与可直接复用的代码片段建议，本地落盘修改由具备本机 CLI 工具的席位执行。"
		}
		return base + "\n[Capability Guardrail] Connected via cloud API without local file-write tools; provide crisp architectural/code review and exact patch snippets."
	}
	return base
}

func (a *webApp) serveLineup(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, a.studio.lineupCatalog())
}

// serveSeatSwap implements the 3-state mid-task model switching gate:
// State 1 (Active run in progress) -> 409 Conflict hard lock;
// State 2 (Idle same-vendor tier shift) -> seamless session continuity;
// State 3 (Idle cross-vendor mid-thread replacement) -> Caliber-A handoff brief + SEAT_SWAP bus/audit record.
func (a *webApp) serveSeatSwap(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID   string          `json:"thread_id"`
		Role       string          `json:"role"`
		FromRoute  string          `json:"from_route"`
		FromModel  string          `json:"from_model"`
		ToRoute    string          `json:"to_route"`
		ToModel    string          `json:"to_model"`
		ToEffort   string          `json:"to_effort"`
		Permission string          `json:"permission"`
		Seats      []streamSeatReq `json:"seats"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if a.studio.hasActiveRun(in.ThreadID) {
		http.Error(w, "任务运行中已硬件锁定席位模型；如需更换请先点击停止当前回合 / Active run in progress; stop the running turn before switching models", http.StatusConflict)
		return
	}
	models := a.studio.models()
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	fromM, toM := byRoute[in.FromRoute], byRoute[in.ToRoute]
	if toM.Route == "" {
		http.Error(w, "unknown target model route", http.StatusBadRequest)
		return
	}
	fromProv := effectiveSeatProvider(fromM, in.FromModel)
	toProv := effectiveSeatProvider(toM, in.ToModel)
	grade := "cross_vendor_independent"
	if len(in.Seats) > 0 {
		grade = evaluateProvenanceGrade(models, in.Seats)
	}
	capWarningZH, capWarningEN := "", ""
	if in.Role == "lead" && in.Permission == "workspace" && !toM.HasLocalTools {
		capWarningZH = "提示：新选左席为纯云端 API（无本机改文件手脚），建议改代码任务左席选用本机 CLI（如 AGY / Claude / Codex），或切换为只读讨论模式。"
		capWarningEN = "Note: Selected Lead is a cloud API without local file tools; use a local CLI for workspace edits or switch to read-only mode."
	}
	// State 2: Same-vendor / same-route tier shift (e.g. AGY Neon -> Carbon)
	if in.FromRoute == in.ToRoute || (fromProv != "" && fromProv == toProv) {
		jsonReply(w, map[string]any{
			"ok":                 true,
			"swap_kind":          "same_vendor_tier",
			"session_preserved":  in.FromRoute == in.ToRoute,
			"independence_grade": grade,
			"has_local_tools":    toM.HasLocalTools,
			"warning_zh":         capWarningZH,
			"warning_en":         capWarningEN,
			"message_zh":         fmt.Sprintf("%s 已同厂切换为 %s（上下文记忆无缝续接）", in.Role, toM.Label),
			"message_en":         fmt.Sprintf("%s shifted to %s within vendor (context preserved)", in.Role, toM.Label),
		})
		return
	}
	// State 3: Cross-vendor mid-thread replacement -> mint handoff brief + audit record
	var sha16 string
	var swapEnv *protocol.Envelope
	if in.ThreadID != "" {
		brief, digest, env := a.studio.recordCrossVendorSwap(in.ThreadID, in.Role, fromM.Label, toM.Label, fromProv, toProv)
		sha16 = digest
		swapEnv = env
		if brief != "" && a.state != nil && a.state.audit != nil {
			rec := observe.TaskRecord{TaskID: in.ThreadID, StageID: "seat_swap", State: "swapped", LeadSeat: "lead"}
			_, _ = a.state.audit.Append(rec, "studio.seat_swap", "tongtou", fmt.Sprintf("role=%s %s->%s sha256_16=%s", in.Role, in.FromRoute, in.ToRoute, sha16))
		}
	}
	jsonReply(w, map[string]any{
		"ok":                 true,
		"swap_kind":          "cross_vendor_handoff",
		"handoff_sha256_16":  sha16,
		"envelope":           swapEnv,
		"independence_grade": grade,
		"has_local_tools":    toM.HasLocalTools,
		"warning_zh":         capWarningZH,
		"warning_en":         capWarningEN,
		"message_zh":         fmt.Sprintf("席位换将完成：%s → %s（已自动预置交接简报并记入审计链）", fromM.Label, toM.Label),
		"message_en":         fmt.Sprintf("Seat swapped: %s → %s (handoff brief staged & recorded in audit chain)", fromM.Label, toM.Label),
	})
}

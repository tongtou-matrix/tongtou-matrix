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
			TitleZH: "牵头统筹 · 前端主写 · Lead", TitleEN: "Lead Coordinator · Frontend Writer",
			DefaultRoute: "cli:agy", DefaultModel: "gemini-4-neon", DefaultEffort: "high",
			DefaultDutyZH:   "AGY 统筹拆步与前端交互/视觉主写（严格单写手互斥）：召集多向总线对读、消解分歧签发口径 A sha256_16 定盘综合稿、达 60% 自动压缩（高难度任务可同厂升档 Carbon High）。",
			DefaultDutyEN:   "AGY Lead Coordinator & Frontend UI/UX Single-Writer (strict mutex): task decomposition, multi-directional bus orchestration, Caliber-A sha256_16 synthesis, 60% auto-compact.",
			UniversalDutyZH: "全局统筹与分步拆解、前端交互主写（严格单写手互斥）、召集多向交叉质询、汇总消解全部分歧并产出口径 A sha256_16 定盘综合稿。",
			UniversalDutyEN: "Task decomposition, frontend single-writer edits, multi-directional orchestration, conflict resolution, and Caliber-A sha256_16 synthesis.",
		},
		{
			Role: "deputy_a", PositionZH: "右上席", PositionEN: "Right-Top Pane",
			TitleZH: "架构与边界复审 · 审席 A", TitleEN: "Architecture & Boundary · Critic A",
			DefaultRoute: "cli:grok", DefaultModel: "grok-4.7", DefaultEffort: "medium",
			DefaultDutyZH:   "Grok 4.7 (medium) 架构与边界复审官：独立盲审、排查架构与协议边界缺陷、交叉质询表决、300k 水位监测（无论哪席主写均参与异源双审）。",
			DefaultDutyEN:   "Grok 4.7 (medium) Architecture & Boundary Reviewer: independent blind review, architecture/protocol defect detection, cross-examination & voting, 300k context watermark (always joins cross-vendor dual review).",
			UniversalDutyZH: "异源跨厂独立盲审，聚焦排查架构缺陷、协议边界漏洞与过度设计，开展交叉质询并投 ACCEPT/CONTEST 票（无论哪席主写均参与异源双审）。",
			UniversalDutyEN: "Cross-vendor blind architecture critique, protocol boundary checks, cross-examination, and ACCEPT/CONTEST voting across every slice.",
		},
		{
			Role: "deputy_b", PositionZH: "右下席", PositionEN: "Right-Bottom Pane",
			TitleZH: "后端主写与安全复审 · 审席 B", TitleEN: "Backend Writer & Security Critic · Reviewer B",
			DefaultRoute: "cli:codex", DefaultModel: "gpt-6.3-astra", DefaultEffort: "high",
			DefaultDutyZH:   "Codex GPT-6.3-Astra (high) 后端核心算法与并发边界主写（单写手互斥接棒）及独立安全复审、竞态测试验证、3× 缓存基线提醒与收口重置（前端改动时参与交叉质疑，后端主写时由 AGY + Grok 双审）。",
			DefaultDutyEN:   "Codex GPT-6.3-Astra (high) Backend Core/Race Single-Writer (mutex handoff) & independent security/race reviewer, 3x cache baseline advisory & post-slice reset (co-reviews frontend edits; AGY + Grok dual-review backend writes).",
			UniversalDutyZH: "具备本机 CLI 工具时可接棒后端核心算法与并发边界单写手实现，并承担安全边界与竞态验证复审；若配置为纯云端 API 则自动锁定为纯代码与安全审查席位。",
			UniversalDutyEN: "Backend core/race single-writer + independent security/race audit when backed by a local CLI; locked to read-only code/security review when backed by a cloud API.",
		},
		{
			Role: "blade", PositionZH: "左下扩展屏", PositionEN: "Left-Bottom Extension",
			TitleZH: "规划与独立终审", TitleEN: "Planning & Independent Audit",
			DefaultRoute: "cli:agy-claude", DefaultModel: "claude-sonnet-5-5", DefaultEffort: "medium",
			DefaultDutyZH:   "Claude Sonnet 5.5 / Opus 5.5 独立终审专席（默认复用 AGY 内置额度）：顶层方案首稿、复杂架构难题与发版安全终审按需唤起，以精炼上下文单次成稿。",
			DefaultDutyEN:   "Claude Sonnet 5.5 / Opus 5.5 Independent Audit Seat (AGY built-in quota): invoked on demand for top-level Plans, complex architecture reviews, and final release security sign-off using concise context in a single pass.",
			UniversalDutyZH: "默认休眠以节省额度；仅在顶层方案首稿、复杂架构难题与发版安全终审时按需唤起。",
			UniversalDutyEN: "Dormant by default to conserve quota; invoked on demand for top-level Plans, complex architecture reviews, and final release security sign-off.",
		},
	}
}

func defaultWorkflowSpec() []workflowStepSpec {
	return []workflowStepSpec{
		{Step: 1, NameZH: "① 规划与独立盲写", NameEN: "① Plan & Blind Draft", DescZH: "主写席统筹界定范围（大任务自动分步），各席独立产出首轮方案，避免首轮思路趋同与相互锚定。", DescEN: "Lead defines scope; all seats draft independently without anchoring."},
		{Step: 2, NameZH: "② 多人多向互审", NameEN: "② All-to-All Cross-Exam", DescZH: "通过 pkg/protocol 信封总线全员交叉质疑架构与安全漏洞（支持点对点转交）；首轮一次性列清全部已知阻断项与同类边界，严禁多轮挤牙膏。", DescEN: "Multi-directional critique over pkg/protocol envelopes plus targeted handoffs; enumerate all known blockers and same-class edge cases in Round 1 (zero drip-feeding)."},
		{Step: 3, NameZH: "③ 分歧归零定盘", NameEN: "③ Zero-Conflict Synthesis", DescZH: "主写席集中从根因修平分歧并产出综合定盘稿，二轮起仅做旧项闭合核验与新引入回归检查，严禁搁置分歧或向用户抛选择题。", DescEN: "Lead fixes root causes in one consolidated pass and writes unified synthesis; Round 2+ checks closure and newly introduced regressions only without punting choices."},
		{Step: 4, NameZH: "④ 口径 A 指纹签批", NameEN: "④ Caliber-A sha256_16 Vote", DescZH: "全席对同一份 sha256_16 指纹实名签 ACCEPT (BLOCKERS: 0)，拦截同源伪独立审查。", DescEN: "Every seat votes ACCEPT (BLOCKERS: 0) on identical sha256_16 digest."},
		{Step: 5, NameZH: "⑤ 收口重置与按需封存", NameEN: "⑤ Slice Reset & On-Demand Seal", DescZH: "全票通过后自动收口并重置审席（主写席达 60% 自动压缩）；按需点击「封存证明」签发 Ed25519 离线证据包。", DescEN: "Auto-closes slice and resets deputies (Lead auto-compacts >=60%); click Seal Proof on demand to emit an Ed25519 evidence pack."},
	}
}

func annotateModelCapabilities(m *studioModel) {
	m.HasLocalTools = m.Group == "cli"
	switch m.Route {
	case "cli:agy":
		m.RecommendedRoles = []string{"lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认左席统筹/前端", "★ Default Lead/Frontend"
	case "cli:grok", "api:xai":
		m.RecommendedRoles = []string{"deputy_a"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认右上架构复审", "★ Default Arch Critic"
	case "cli:codex", "api:openai":
		m.RecommendedRoles = []string{"deputy_b", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认右下后端/安全", "★ Default Backend/Sec"
	case "cli:agy-claude":
		m.RecommendedRoles = []string{"blade", "deputy_a"}
		m.RoleTagZH, m.RoleTagEN = "★ 默认扩展终审专席", "★ Default Extension Audit"
	case "cli:claude", "api:anthropic":
		m.RecommendedRoles = []string{"blade", "lead", "deputy_b"}
		m.RoleTagZH, m.RoleTagEN = "★ 规划/统筹/编码", "★ Plan/Lead/Code"
	case "cli:qwen", "sub:qwen-coding", "api:qwen":
		m.RecommendedRoles = []string{"deputy_b", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 编码/统筹适配", "★ Code/Lead Fit"
	case "cli:kimi", "sub:kimi-coding", "api:kimi":
		m.RecommendedRoles = []string{"deputy_a", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 长文架构/统筹", "★ Long-Ctx Arch/Lead"
	case "api:deepseek":
		m.RecommendedRoles = []string{"deputy_a", "blade"}
		m.RoleTagZH, m.RoleTagEN = "★ 深度推理复审", "★ Deep Reasoning Critic"
	case "cli:gemini", "api:gemini":
		m.RecommendedRoles = []string{"deputy_a", "lead"}
		m.RoleTagZH, m.RoleTagEN = "★ 架构/统筹适配", "★ Arch/Lead Fit"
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
		DescZH:  "内置默认三席位置、前后端单写手互斥分工表与五步工作流：左席 AGY 统筹与前端主写 + 右上 Grok 4.7 架构复审 + 右下 Codex 后端与安全验证 + 左下扩展屏 Claude 规划与独立终审。",
		DescEN:  "Canonical Trio positions, frontend/backend single-writer charter, and 5-step workflow: Left AGY Lead/Frontend + Right-Top Grok 4.7 Arch + Right-Bottom Codex Backend/Sec + Left-Bottom Ext. Claude Plan/Audit.",
		Default: true,
		Ready:   isReady("cli:agy", "cli:grok", "cli:codex"),
		Seats: []lineupPresetSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon", Effort: "high"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7", Effort: "medium"},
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
		DescZH:  "自动扫描本机已安装或已配置密钥的模型，按「统筹协调 + 架构复审 + 编码安全」组合三家异源独立阵容。",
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
		DescZH:  "左席 Qwen/Kimi CLI 本机工具牵头 + 右上 DeepSeek-R1 深度推理架构复审 + 右下 GLM-5.1 Coding 编码安全审查。",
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

func roleSystemPromptForSeat(role, route, mode, effPerm, locale string, _ bool) string {
	base := roleSystemPrompt(role, mode, locale)
	if mode == "solo" {
		return base
	}
	hasCLI := strings.HasPrefix(route, "cli:")
	if !hasCLI && effPerm == "read_only" {
		if locale == "zh-CN" {
			return base + "\n（注：本席通过云端 API 接入，无本机写文件工具；如需落地改文件可由本机 CLI 席位执行。）"
		}
		return base + "\n(Note: Connected via cloud API without local file-write tools; provide review findings and exact code patches.)"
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
		capWarningZH = "提示：新选左席为纯云端 API（无本机文件读写能力），建议代码修改任务左席选用本机 CLI（如 AGY / Claude / Codex），或切换为只读讨论模式。"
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
		"message_zh":         fmt.Sprintf("席位切换完成：%s → %s（已自动预置交接简报并记入审计链）", fromM.Label, toM.Label),
		"message_en":         fmt.Sprintf("Seat swapped: %s → %s (handoff brief staged & recorded in audit chain)", fromM.Label, toM.Label),
	})
}

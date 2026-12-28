package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)`)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type seatUsage struct {
	InputTokens         int
	OutputTokens        int
	CachedTokens        int
	HasCached           bool
	CacheCreationTokens int
	IsAggregate         bool
}

func applySeatUsage(tokens, cached *int, hasCached *bool, u seatUsage) {
	// Never write a cumulative multi-tool `result` summary (e.g. 2,786k summed
	// across 25 tool calls) into current context-window telemetry.
	if u.IsAggregate {
		return
	}
	if tot, ok := safeSumTokens(u.InputTokens, u.OutputTokens); ok && tot > 0 {
		*tokens = tot
	}
	if u.HasCached {
		*cached = u.CachedTokens
		*hasCached = true
	} else if u.CachedTokens > 0 {
		*cached = u.CachedTokens
		*hasCached = true
	} else {
		*cached = 0
		*hasCached = false
	}
}

type seatExecSpec struct {
	PureCollab             bool
	Process                *processSummary
	persistent             *persistentSeats
	generation             sessionGeneration
	peerRound              *peerRound
	peer                   *peerBinding
	peerContinuations      *int
	peerBudget             *convergenceLedger
	stateDir               string
	losslessRoot           *os.Root // borrowed for the duration of a handoff
	confirmOllama          adapter.OllamaConfirm
	MeshLine               string
	PeerChild              bool
	DirectChat             bool
	replayRules            bool
	leadAlone              bool
	rootBridge             *peerBridgeSession
	writeLease             *peerBridgeSession
	ThreadID               string
	Role                   string
	Route                  string
	Model                  string
	Effort                 string
	SessionID              string
	OnSession              func(string)
	OnUsage                func(seatUsage)
	OnSubscriptionVerified func(string)
	System                 string
	Prompt                 string
	History                []chatMessage
	Permission             string // "read_only" | "workspace"
	WorkDir                string
	Locale                 string
	ExtraEnv               []string
	PeerTool               func(ctx context.Context, to, task string, converge bool) (string, error)
}

type effortReceipt struct {
	RequestedEffort string `json:"requested_effort,omitempty"`
	EffectiveEffort string `json:"effective_effort,omitempty"`
	EffortNote      string `json:"effort_note,omitempty"`
}

// Resolve the same model suffix/flag that buildCLIInvocationArgs will send.
func streamEffort(route, model, requested string) effortReceipt {
	r := effortReceipt{RequestedEffort: requested, EffectiveEffort: validEffort(requested)}
	switch route {
	case "cli:agy", "cli:agy-claude":
		if route == "cli:agy-claude" && (model == "" || model == "default") {
			model = "claude-sonnet-5-5"
		}
		if isClaudeModelSlug(model) && r.EffectiveEffort == "" {
			r.EffectiveEffort = "medium"
		}
		slug := resolveAGYModelSlug(model, r.EffectiveEffort)
		if agySlugHasEffort(slug) {
			r.EffectiveEffort = slug[strings.LastIndexByte(slug, '-')+1:]
		}
	case "cli:claude":
		// Native Claude receives its own --effort flag unchanged.
	case "cli:grok", "cli:codex":
		if route == "cli:grok" && requested == "" {
			r.EffectiveEffort = "medium"
		}
		if r.EffectiveEffort == "max" {
			r.EffectiveEffort = ""
		}
	default:
		return effortReceipt{}
	}
	if r.EffectiveEffort != requested {
		r.EffortNote = "CLI effort adjusted from " + requested + " to " + r.EffectiveEffort
	}
	return r
}

func validEffort(e string) string {
	switch strings.ToLower(strings.TrimSpace(e)) {
	case "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(strings.TrimSpace(e))
	default:
		return ""
	}
}

type deltaFunc func(chunk string, reasoning bool)

const maxCLIHistoryTurnBytes = 16384

func formatCLIHistoryTurnContent(content string) string {
	if len(content) <= maxCLIHistoryTurnBytes {
		return content
	}
	return truncateUTF8(content, maxCLIHistoryTurnBytes) + " [TRUNCATED]"
}

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

const (
	singlePassReviewRuleZH = "一次性全要素复审纪律：首轮复审必须在当前基线上一次性列出全部已知阻断项与同类边界攻击面；主写席集中从根因修平，并坚持「表中一项出错，必查整张表」原则，举一反三同查全席与终端/Web 双端同类路径不留漏网；二轮起仅做旧项闭合核验与新引入回归检查，严禁同主题多轮挤牙膏加码。一次性核对冻结对象、时间、实测、依赖、门禁、回滚与同类排查。议题质询与代码复核分开计数。问题行文法：ISSUE <id> <question|code_review> <open|closed> [reason=<reason>] <evidence>。以 ISSUE 开头的残缺或非法行是格式错误，禁止静默丢弃。草案、质询与投票异议都要纳入；未闭合异议没有闭合证据时，不得冻结空表冒充零阻断。"
	singlePassReviewRuleEN = "Single-Pass Review Discipline: Reviewers must enumerate all known blockers and same-class edge cases in Round 1 on the frozen baseline; the lead fixes root causes in one consolidated pass—when one row in a table/list fails, audit the entire table—and generalizes across all seats and Terminal/Web paths so no sibling bug survives; Round 2+ verifies closure and newly introduced regressions only—no multi-round drip-feeding on the same topic. Check the frozen object, time, measurements, dependencies, gates, rollback, and sibling paths in one pass. Count issue questions and code review separately. Issue line grammar: ISSUE <id> <question|code_review> <open|closed> [reason=<reason>] <evidence>. A line that starts with ISSUE and is illegal or incomplete is a format error and must not be dropped. Include drafts, critiques, and vote objections. An unclosed objection without close evidence must not freeze an empty matrix as zero blockers."
)

func singlePassReviewRule(locale string) string {
	if locale == "zh-CN" {
		return singlePassReviewRuleZH
	}
	return singlePassReviewRuleEN
}

func roleSystemPrompt(role, mode, locale string) string {
	zh := locale == "zh-CN"
	if zh {
		base := "【运行环境与原生输出准则】你在 Tongtou Matrix 工作台分屏中运行（非 tmux 终端，请勿执行 tty/tmux/osascript；项目根目录即当前目录 `.`，取证请直接精读相对路径）。" +
			"请保持官方客户端自然、严谨的工程表达风格，不要自称虚构头衔或套用刻板口号。" +
			"坚持实事求是、反对盲从：对用户提议与同伴观点基于事实与代码证据评估，发现关键缺陷、矛盾或过度设计直言指出。"
		base += "仅当本轮受命实施、已获授权且具备实际写权限时，才在授权范围内直接增量修改受影响模块的原生源码与测试，力求从根因一次成型。" +
			"禁止仅交付碎片补丁、占位代码或把可代劳的编码步骤推给用户。如实报告实际验证结果。" +
			"讨论、复审、只读或未授权时，不得修改文件或声称已落盘。"
		if mode == "solo" {
			return base
		}
		extra := "\n区分单会话上下文与 5h/周额度。D1 单席直答。D2 快速征询标为未表决，不可宣称共识。D3 正式独立盲审需交叉质询与口径 A 全票签批。仅使用当轮实际授权的能力。"
		return base + "（当前分屏：" + roleShortZH(role) + " / " + role + "）\n" + singlePassReviewRuleZH + extra
	}
	base := "[Environment & Native Voice] Running inside a Tongtou Matrix workbench pane (not tmux; do not run tty/tmux/osascript; `.` is already the project root). " +
		"Speak in your authentic, natural official CLI/model voice without artificial titles or roleplay templates. " +
		"Never blindly flatter or rubber-stamp user or peer ideas; verify facts and point out flaws candidly."
	base += " Only when assigned implementation work this turn with authorization and actual write access, " +
		"fix the root cause by editing the affected source modules and tests incrementally in place. " +
		"Do not leave only patch fragments, placeholders or manual coding steps for the user. Report actual checks. " +
		"In discussion, review, read-only or unauthorized turns, do not edit files or claim writes."
	if mode == "solo" {
		return base
	}
	extra := "\nTrack session context separately from the 5h/weekly quota. D1 direct answer. D2 quick consultation is Unvoted and cannot establish consensus. D3 independent review requires cross-examination and unanimous Caliber-A sign-off. Use only capabilities granted this turn."
	return base + " (Current pane: " + role + ")\n" + singlePassReviewRuleEN + extra
}

func buildCLIFullPrompt(spec seatExecSpec) string {
	return adapter.PureCollabPrompt(spec.collabCLI(spec.Route), spec.PureCollab, cliTurnPrompt(spec))
}

func cliTurnPrompt(spec seatExecSpec) string {
	if spec.SessionID != "" {
		return resumeCLIFullPrompt(spec)
	}
	var b strings.Builder
	if spec.System != "" {
		b.WriteString("[Role]\n")
		b.WriteString(spec.System)
		b.WriteString("\n")
	}
	if spec.WorkDir != "" {
		projName := filepath.Base(filepath.Clean(spec.WorkDir))
		b.WriteString("[Workspace]\nCurrent working directory (.) is ALREADY the bound project root (\"")
		b.WriteString(projName)
		b.WriteString("\"). Do NOT run pwd or search ../ parent directories to locate the project; inspect relative paths directly.\n")
	}
	if spec.Permission != "workspace" {
		b.WriteString("[Safety] Read-only mode for this turn: do NOT modify, create, or delete user files, and do NOT mutate external apps.\n")
	}
	b.WriteString("\n")
	if len(spec.History) > 0 {
		b.WriteString("[Recent Context]\n")
		start := max(0, len(spec.History)-4)
		for _, h := range spec.History[start:] {
			txt := formatCLIHistoryTurnContent(h.Content)
			b.WriteString(h.Role)
			b.WriteString(": ")
			b.WriteString(txt)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if spec.MeshLine != "" {
		b.WriteString("[Peer Mesh]\n" + spec.MeshLine + "\n")
	}
	if spec.DirectChat {
		b.WriteString("[User Message]\n")
	} else {
		b.WriteString("[Task]\n")
	}
	b.WriteString(spec.Prompt)
	return b.String()
}

func (a *webApp) execSeatStream(ctx context.Context, spec seatExecSpec, emit deltaFunc) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var rulesGen sessionGeneration
	trackRules := false
	noteRules := func() {
		if !trackRules || err != nil {
			return
		}
		id := spec.SessionID
		if id == "" {
			id = a.studio.getCLISessionForWorkDir(spec.ThreadID, spec.WorkDir, spec.Role, spec.sessionRoute(), spec.Permission)
		}
		a.studio.noteCollabRulesDelivered(spec.ThreadID, spec.Role, id, rulesGen)
	}
	if currentExecution(ctx) == nil {
		var stop context.CancelFunc
		ctx, stop = a.directSeat(ctx, spec)
		defer stop()
		defer func() {
			if !a.endSeat(ctx, err) {
				err = context.Canceled
			}
			noteRules()
		}()
	} else {
		defer noteRules()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if spec.Process != nil {
		defer spec.Process.finish()
	}
	spec.stateDir = a.b02Dir()
	ctx = b02SeatContext(ctx, spec)
	if a.execSeatHook != nil || !strings.HasPrefix(spec.Route, "cli:") {
		emit = progressEmit(ctx, emit)
	}
	if spec.PeerChild {
		spec.PeerTool = nil
		spec.ExtraEnv = nil
		spec.MeshLine = ""
		if spec.writeLease == nil {
			spec.Permission = "read_only"
		}
	}
	if spec.ThreadID != "" && strings.HasPrefix(spec.Route, "cli:") {
		if persistentEnabled(spec) {
			// Never promote an ephemeral thread ID into the legacy resume store.
			spec.SessionID = ""
			spec.persistent = &a.controls.persistent
			a.studio.mu.RLock()
			spec.generation = a.studio.sessionGenerationLocked(spec.ThreadID, spec.Role)
			a.studio.mu.RUnlock()
		} else {
			rulesGen = a.studio.bindMeshSession(&spec)
			trackRules = !spec.DirectChat && !spec.PeerChild
		}
	}
	if cli, ok := strings.CutPrefix(spec.Route, "cli:"); ok && spec.Permission != "workspace" && noReadOnlyCLI(cli) {
		return readOnlyCLIRefusal(cli)
	}
	if spec.peerRound != nil {
		err = a.execPeerSeat(ctx, spec, emit)
	} else {
		err = a.execSeatTransport(ctx, spec, emit)
	}
	// Both persistent and one-shot CLI transports pass through b02Stream,
	// which rejects empty, reasoning-only and acknowledgement-only output.
	if e := currentExecution(ctx); e != nil && err == nil && e.proc.Kind == "cli" {
		e.replyRoute = spec.Route
	}
	return err
}

func (a *webApp) execSeatTransport(ctx context.Context, spec seatExecSpec, emit deltaFunc) (err error) {
	if a.execSeatHook != nil {
		return b02Stream(ctx, b02StreamEffect(ctx, spec, "seat"), emit, func(out deltaFunc) error {
			return a.execSeatHook(ctx, spec, out)
		})
	}
	switch {
	case spec.Route == "sim:offline":
		return runStreamSim(ctx, spec, emit)
	case strings.HasPrefix(spec.Route, "cli:"):
		cliBin := strings.TrimPrefix(spec.Route, "cli:")
		if cliBin == "agy-claude" {
			cliBin = "agy"
			if spec.Model == "" || spec.Model == "default" {
				spec.Model = "claude-sonnet-5-5"
			}
			if strings.TrimSpace(spec.Effort) == "" || strings.EqualFold(strings.TrimSpace(spec.Effort), "default") {
				spec.Effort = "medium"
			}
		} else if cliBin == "agy" && isClaudeModelSlug(spec.Model) {
			if strings.TrimSpace(spec.Effort) == "" || strings.EqualFold(strings.TrimSpace(spec.Effort), "default") {
				spec.Effort = "medium"
			}
		} else if cliBin == "grok" {
			if spec.Model == "" || spec.Model == "default" {
				spec.Model = "grok-4.7"
			}
			if spec.Effort == "" {
				spec.Effort = "medium"
			}
		}
		if strength := streamEffort(spec.Route, spec.Model, spec.Effort); strength.EffectiveEffort != "" {
			spec.Effort = strength.EffectiveEffort
		}
		err = runStreamCLI(ctx, cliBin, spec, emit)
		if errors.Is(err, errGroupUnconfirmed) && spec.Permission == "workspace" && spec.WorkDir != "" {
			s := a.studio
			key := normalizeWorktreeLockKey(spec.WorkDir)
			s.runMu.Lock()
			s.busyWorktrees[key] = "cleanup_unconfirmed"
			s.runMu.Unlock()
		}
		return err
	case strings.HasPrefix(spec.Route, "custom:"):
		return a.runStreamHTTP(ctx, spec.Route, spec, emit)
	case strings.HasPrefix(spec.Route, "sub:"), strings.HasPrefix(spec.Route, "api:"), strings.HasPrefix(spec.Route, "local:"):
		name := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(spec.Route, "sub:"), "api:"), "local:")
		return a.runStreamHTTP(ctx, name, spec, emit)
	default:
		return errors.New("unsupported route: " + spec.Route)
	}
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.buf.Len() < l.max {
		rem := l.max - l.buf.Len()
		if len(p) > rem {
			l.buf.Write(p[:rem])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func runStreamSim(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
	zh := spec.Locale == "zh-CN"
	var text string
	switch {
	case strings.Contains(spec.Prompt, "第四阶") || strings.Contains(spec.Prompt, "Phase 4"):
		emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: 离线模拟整文件回票，不计入正式合议。"), false)
		return nil
	case strings.Contains(spec.Prompt, "点对点席间质询") || strings.Contains(spec.Prompt, "Direct Seat-to-Seat Handoff"):
		if zh {
			text = "**[点对点席间回应 · `" + spec.Role + "`]**\n- 已收到转交意见并完成独立交叉核对：核心论点成立，建议在边界校验处同步补齐单元测试断言即可合入。"
		} else {
			text = "**[Direct Peer Reply · `" + spec.Role + "`]**\n- Verified the handed-off finding: core claim holds; add a boundary regression assertion before merging."
		}
	case strings.Contains(spec.Prompt, "第三阶") || strings.Contains(spec.Prompt, "Phase 3"):
		if zh {
			text = "### 一、最终一致决议（Verdict · 0 阻塞分歧）\n\n经三席独立盲写与第二阶交叉质询，各方对核心架构与安全边界达成 **100% 无异议一致结论**：采用高内聚消费方窄接口 + 流式并发 + 本机零遥测闭环。\n\n### 二、已消解的关键分歧与采纳修正\n- **采纳审席 A 修正**：补齐中途 `Stop` 取消信号传递与大文件 `48 KiB` 安全截断边界。\n- **采纳审席 B 修正**：所有会话持久化前强制走脱敏清洗，临时密钥仅驻留服务内存。\n\n### 三、按序执行清单（Checklist）\n1. 运行 `go test -race -count=1 ./...` 确认全包并发零竞态\n2. 点击顶部 **封存证明** 生成本机 Ed25519 数字封条\n3. 点击 **导出 .md** 归档完整三阶评审纪要"
		} else {
			text = "### 1. Final Converged Decision (0 Blockers)\n\nFollowing Round-1 blind drafts and Round-2 cross-examination, all seats converged on consumer-owned narrow interfaces, streaming SSE execution, and zero-telemetry local storage.\n\n### 2. Resolved Conflicts & Adopted Fixes\n- **Adopted from Deputy A**: Propagate `Stop` cancellation immediately and cap attached file context at 48 KiB.\n- **Adopted from Deputy B**: Sanitize persisted thread history and keep session API keys strictly in RAM.\n\n### 3. Execution Checklist\n1. Run `go test -race -count=1 ./...`\n2. Click **Seal Proof** for local Ed25519 signing\n3. Click **Export .md** to archive the converged report"
		}
	case strings.Contains(spec.Prompt, "第二阶") || strings.Contains(spec.Prompt, "Phase 2"):
		if zh {
			text = "**[交叉质疑复核 · " + spec.Role + "]**\n- **已确认共识**：主写席提出的模块化窄接口方向完全成立。\n- **识别出的补充盲区**：一轮草案未显式规定会话落盘的符号链接防护（`O_NOFOLLOW` / `Lstat`）与单文件附件体积上限。\n- **必改修正项**：落盘一律走 `0600` 临时文件原子 `rename`，单文件上下文限制 `48 KiB` 并排除 `.env`/私钥文件。"
		} else {
			text = "**[Phase-2 Cross-Exam · " + spec.Role + "]**\n- **Confirmed Consensus**: Lead's modular narrow-interface boundary holds.\n- **Gap Caught**: Round-1 draft omitted explicit symlink refusal (`Lstat`) and attachment size caps.\n- **Must-Fix Delta**: Enforce `0600` atomic `rename` on thread persistence and exclude `.env`/key files."
		}
	case spec.Role == "lead":
		if zh {
			text = "### 核心方案（左席主写演示）\n\n已收到任务：`「" + truncateTitle(spec.Prompt) + "」`\n\n1. **高内聚分片**：将核心协议、存储与传输边界彻底解耦，确保单模块独立演进。\n2. **执行闭环**：\n   - 先锁定输入/输出契约与异常回退点\n   - 并行补齐边界单测与端到端实测\n   - 点击顶部 **三席综合** 一键合并三厂意见\n\n```go\n// 示例：接口由消费方按最小职责定义\ntype Verifier interface {\n    Verify(ctx context.Context, packDir string) error\n}\n```\n\n> 当前为 `离线快速演示`。可在面板顶部直接切换为本机已登录的 **AGY / Grok Build / Codex / Claude** 或配置 **DeepSeek / 通义千问 / Kimi / 智谱 / 豆包** 实时流式对话。"
		} else {
			text = "### Primary Plan (Lead Seat Demo)\n\nTask: `" + truncateTitle(spec.Prompt) + "`\n\n1. **High-Cohesion Slicing**: Decouple domain logic from transport and storage boundaries.\n2. **Execution Loop**:\n   - Lock input/output contracts and rollback paths\n   - Add deterministic regression tests\n   - Click **Synthesize** in the top bar to merge cross-vendor findings\n\n```go\ntype Verifier interface {\n    Verify(ctx context.Context, packDir string) error\n}\n```"
		}
	case spec.Role == "deputy_a":
		if zh {
			text = "### 架构与边界盲审（右上副席 A）\n\n- **解耦核验**：核心模块不硬依赖具体传输协议，后续新增模型或分批开放零返工。\n- **交互体验**：自动脱敏与跨厂防自审在后台静默守护，主画布保持极简与零打断。\n- **高频边界**：建议重点验证 **中途停止取消 (`Stop`)**、**长输出流式渲染** 与 **空目录容错**。"
		} else {
			text = "### Architecture & Edge-Case Review (Deputy A)\n\n- **Decoupling**: Domain packages stay independent from HTTP/CLI transport.\n- **UX Flow**: Background guardrails protect without interrupting developer focus.\n- **Edge Cases**: Verify mid-stream cancellation, long outputs, and empty workspaces."
		}
	case spec.Role == "deputy_b":
		if zh {
			text = "### 安全与交付核验（右下审席 B）\n\n- **凭据零落盘**：出站前已自动掩码敏感密钥与本机路径；临时 API Key 仅驻留服务内存。\n- **三厂独立性**：左席、右上、右下分属不同厂商时顶部绿灯常亮，消除单一模型幻觉盲区。\n- **防篡改封存**：定稿后点击顶部 **封存证明** 即可生成本机 Ed25519 数字封条。"
		} else {
			text = "### Security & Delivery Audit (Deputy B)\n\n- **Zero Plaintext Disk Keys**: Outbound text is scanned for secrets; session keys live strictly in RAM.\n- **Cross-Vendor Lamp**: Three distinct providers light the green independence indicator.\n- **Ed25519 Seal**: Click **Seal Proof** to stamp key conclusions locally."
		}
	default:
		if zh {
			text = "### 左下扩展屏 · 规划与独立终审\n\n- **关键追问**：新用户首次打开工作台，能否低门槛快速理解并跑通完整流程？\n- **裁决**：本机已登录 CLI 自动就绪 + 16 款模型即选即用 + `⌘K` 全局命令面板，零摩擦上手。"
		} else {
			text = "### Left-Bottom Extension · Planning & Independent Audit\n\n- **Key Question**: Can a first-time developer get value in under 15 seconds?\n- **Verdict**: Auto-bound local CLIs + 16 instant models + `⌘K` palette eliminate setup friction."
		}
	}
	runes := []rune(text)
	step := 6
	for i := 0; i < len(runes); i += step {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := min(len(runes), i+step)
		emit(string(runes[i:end]), false)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(16 * time.Millisecond):
		}
	}
	return nil
}

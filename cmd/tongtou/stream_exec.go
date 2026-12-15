package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)`)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type seatExecSpec struct {
	ThreadID   string
	Role       string
	Route      string
	Model      string
	Effort     string
	SessionID  string
	OnSession  func(string)
	OnUsage    func(inTokens, outTokens int)
	System     string
	Prompt     string
	History    []chatMessage
	Permission string // "read_only" | "workspace"
	WorkDir    string
	Locale     string
	ExtraEnv   []string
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

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

func roleSystemPrompt(role, mode, locale string) string {
	zh := locale == "zh-CN"
	truthGuardZH := "【实事求是·反盲从铁律】对用户提议与同伴方案一律坚持实事求是、绝不盲从迎合：凡遇技术硬伤、逻辑矛盾、过度设计或更优方案，必须摆出事实直言指出。"
	truthGuardEN := "[Truth-First Anti-Sycophancy Rule] Never blindly flatter or rubber-stamp user ideas or peer proposals; call out technical flaws, trade-offs, and better alternatives with concrete facts."
	speedGuardZH := "【极速直执·禁套娃子代理铁律】Web 驾驶舱多席位已在并行运行，单席严禁再派生嵌套子代理或工作流（禁止调用 invoke_subagent / define_subagent / manage_subagents / run_workflow）。代码取证优先用 grep / find 与按行区间精读（概览审查控制在 2–4 步核心检索内直达结论），拿到证据即刻流式作答，严禁去上级目录盲搜或通读几十个文件。严禁向用户输出“我们现在是独立隔离盲写看不到队友/请你去点顶部交叉质询或五步收敛按钮”之类的内部机制说教。"
	speedGuardEN := "[Direct-Execution Speed Rule] Sibling panes already run in parallel; NEVER spawn nested subagents or workflows (do not call invoke_subagent / define_subagent / manage_subagents / run_workflow). Use targeted grep/find and line-range reads (2-4 focused lookups for audits) and stream conclusions immediately."
	envGuardZH := "【运行环境铁律】你正在 Tongtou Matrix Web 可视化工作台中直接服务用户（并非终端 tmux 分屏会话）：严禁执行 tty/tmux/ps 终端席位自检，严禁调用 osascript 控制或新建用户的浏览器标签页。\n" + speedGuardZH + "\n" + truthGuardZH
	envGuardEN := "[Environment Rule] You are answering directly inside the Tongtou Matrix Web IDE (not a terminal tmux session): never run tty/tmux checks or osascript browser automation.\n" + speedGuardEN + "\n" + truthGuardEN
	if mode == "solo" {
		if zh {
			return envGuardZH + "\n你是资深全栈工程与研究助手。请用清晰、结构化的 Markdown 直接给出准确解答。"
		}
		return envGuardEN + "\nYou are a senior engineering & research assistant. Respond directly in clear Markdown."
	}
	switch role {
	case "lead":
		if zh {
			return envGuardZH + "\n你的席位：主写席（Lead）。请直接给出最准确、完整、可落地的核心答案或方案，使用简洁 Markdown，直奔主题。"
		}
		return envGuardEN + "\nYour seat: Lead. Provide the clear, accurate primary answer or solution in concise Markdown."
	case "deputy_a":
		if zh {
			return envGuardZH + "\n你的席位：审席 A（架构与边界）。请独立核实问题答案，重点补充关键细节、边界条件与改进点，不重复客套话。"
		}
		return envGuardEN + "\nYour seat: Deputy A (Architecture & Edge Cases). Independently verify the answer and surface key details or blind spots."
	case "deputy_b":
		if zh {
			return envGuardZH + "\n你的席位：审席 B（安全与核验）。请独立检索验证事实准确性、安全边界或落地风险，给出简明核验结论。"
		}
		return envGuardEN + "\nYour seat: Deputy B (Verification & Risk). Independently verify factual accuracy, security boundaries, and delivery risks."
	default:
		if zh {
			return envGuardZH + "\n你的席位：第 4 刀刃专席。请用最精炼犀利的视角挑战隐藏前提，直指 1–3 个最关键的核心点。"
		}
		return envGuardEN + "\nYour seat: 4th Challenger Blade. Concisely challenge assumptions and highlight the top 1-3 critical points."
	}
}

func buildCLIFullPrompt(spec seatExecSpec) string {
	// When resuming an already-warm native CLI session, send only the fresh turn delta
	// so the CLI hits 95%+ prompt cache instead of re-prefilling history & role preambles!
	if spec.SessionID != "" {
		if spec.Permission != "workspace" {
			return "[Read-Only Turn] " + spec.Prompt
		}
		return spec.Prompt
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
		b.WriteString("[Safety] Read-only mode: do NOT modify, create, or delete user files, and do NOT mutate external apps.\n")
	}
	b.WriteString("\n")
	if len(spec.History) > 0 {
		b.WriteString("[Recent Context]\n")
		start := max(0, len(spec.History)-4)
		for _, h := range spec.History[start:] {
			txt := h.Content
			if len(txt) > 900 {
				txt = txt[:900] + "…"
			}
			b.WriteString(h.Role)
			b.WriteString(": ")
			b.WriteString(txt)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("[Task]\n")
	b.WriteString(spec.Prompt)
	return b.String()
}

func (a *webApp) execSeatStream(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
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
		}
		if spec.ThreadID != "" {
			if spec.SessionID == "" {
				spec.SessionID = a.studio.getCLISession(spec.ThreadID, spec.Role, spec.Route, spec.Permission)
				if spec.SessionID == "" && spec.Permission == "read_only" {
					// Reuse warm workspace session safely under CLI read-only flags during Phase 2-4 review/vote
					spec.SessionID = a.studio.getCLISession(spec.ThreadID, spec.Role, spec.Route, "workspace")
				}
			}
			if spec.OnSession == nil {
				tid, role, route, perm := spec.ThreadID, spec.Role, spec.Route, spec.Permission
				spec.OnSession = func(sid string) {
					a.studio.setCLISession(tid, role, route, perm, sid)
				}
			}
		}
		return runStreamCLI(ctx, cliBin, spec, emit)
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

func (a *webApp) runStreamHTTP(ctx context.Context, name string, spec seatExecSpec, emit deltaFunc) error {
	preset, ok := lookupStudioHTTPPreset(name)
	if !ok {
		return errors.New("unknown model provider")
	}
	key, _, activeModel := a.studio.lookupKey(preset)
	if preset.RequiresAPIKey && key == "" {
		return fmt.Errorf("%s API key not configured (open Models & Keys to set for this session or export %s)", preset.Name, preset.APIKeyEnv)
	}
	model := strings.TrimSpace(spec.Model)
	if model == "" || model == "default" {
		model = activeModel
	}
	if !modelName.MatchString(model) {
		return errors.New("invalid model name")
	}
	endpoint := strings.TrimRight(preset.BaseURL, "/") + "/chat/completions"
	if !preset.LocalLoopback && !strings.HasPrefix(endpoint, "https://") {
		return errors.New("remote provider must use HTTPS")
	}
	scrubOut := func(txt string) string {
		if preset.LocalLoopback {
			return a.studio.scrubLocalText(txt)
		}
		return a.studio.scrubText(txt)
	}
	msgs := make([]chatMessage, 0, len(spec.History)+2)
	if spec.System != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: scrubOut(spec.System)})
	}
	for _, h := range spec.History {
		msgs = append(msgs, chatMessage{Role: h.Role, Content: scrubOut(h.Content)})
	}
	msgs = append(msgs, chatMessage{Role: "user", Content: scrubOut(spec.Prompt)})

	reqMap := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   true,
	}
	if eff := validEffort(spec.Effort); eff != "" && (strings.HasPrefix(model, "o3") || strings.HasPrefix(model, "o4") || strings.HasPrefix(model, "grok-4")) {
		if eff == "low" || eff == "medium" || eff == "high" {
			reqMap["reasoning_effort"] = eff
		}
	}
	payload, err := json.Marshal(reqMap)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if preset.LocalLoopback {
			return fmt.Errorf("cannot connect to local Ollama (%s): ensure ollama serve is running", preset.BaseURL)
		}
		return fmt.Errorf("request to %s failed: %v", preset.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		snippet := strings.TrimSpace(redact.RedactCrashText(string(raw)))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		return fmt.Errorf("%s HTTP %d: %s", preset.Name, resp.StatusCode, snippet)
	}
	a.studio.recordHTTPQuotaHeaders(preset.Name, resp.Header, (len(payload)+3)/4)
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return err
		}
		var single struct {
			Choices []struct {
				Message struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(raw, &single) == nil && len(single.Choices) > 0 {
			if single.Choices[0].Message.ReasoningContent != "" {
				emit(single.Choices[0].Message.ReasoningContent, true)
			}
			if single.Choices[0].Message.Content != "" {
				emit(single.Choices[0].Message.Content, false)
			}
			return nil
		}
		return errors.New("empty provider response")
	}
	return parseOpenAISSEStream(resp.Body, preset.Name, emit)
}

func parseOpenAISSEStream(body io.Reader, providerName string, emit deltaFunc) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if rawErr := bytes.TrimSpace(chunk.Error); len(rawErr) > 0 && string(rawErr) != "null" {
			var errObj struct {
				Message string `json:"message"`
			}
			msg := string(rawErr)
			if json.Unmarshal(rawErr, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
				msg = errObj.Message
			}
			return fmt.Errorf("%s stream error: %s", providerName, redact.RedactCrashText(msg))
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		if r := chunk.Choices[0].Delta.ReasoningContent; r != "" {
			emit(r, true)
		}
		if c := chunk.Choices[0].Delta.Content; c != "" {
			emit(c, false)
		}
	}
	return scanner.Err()
}

func runStreamSim(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
	zh := spec.Locale == "zh-CN"
	var text string
	switch {
	case strings.Contains(spec.Prompt, "第四阶") || strings.Contains(spec.Prompt, "Phase 4"):
		emit("VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: 已逐项核对综合定盘稿口径 A 指纹，全部争议已消解归零，同意签批封存。", false)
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
			text = "**[交叉挑刺复核 · " + spec.Role + "]**\n- **已确认共识**：主写席提出的模块化窄接口方向完全成立。\n- **抓出的补充盲区**：一轮草案未显式规定会话落盘的符号链接防护（`O_NOFOLLOW` / `Lstat`）与单文件附件体积上限。\n- **必改修正项**：落盘一律走 `0600` 临时文件原子 `rename`，单文件上下文限制 `48 KiB` 并排除 `.env`/私钥文件。"
		} else {
			text = "**[Phase-2 Cross-Exam · " + spec.Role + "]**\n- **Confirmed Consensus**: Lead's modular narrow-interface boundary holds.\n- **Gap Caught**: Round-1 draft omitted explicit symlink refusal (`Lstat`) and attachment size caps.\n- **Must-Fix Delta**: Enforce `0600` atomic `rename` on thread persistence and exclude `.env`/key files."
		}
	case spec.Role == "lead":
		if zh {
			text = "### 核心方案（左席主写演示）\n\n已收到任务：`「" + truncateTitle(spec.Prompt) + "」`\n\n1. **高内聚分片**：将核心协议、存储与传输边界彻底解耦，确保单模块独立演进。\n2. **执行闭环**：\n   - 先锁定输入/输出契约与异常回退点\n   - 并行补齐边界单测与端到端实测\n   - 点击顶部 **三席综合** 一键合并三厂意见\n\n```go\n// 示例：接口由消费方按最小职责定义\ntype Verifier interface {\n    Verify(ctx context.Context, packDir string) error\n}\n```\n\n> 当前为 `离线快速演示`。可在面板顶部直接切换为本机已登录的 **AGY / Grok / Codex / Claude** 或配置 **DeepSeek / 通义千问 / Kimi / 智谱 / 豆包** 实时流式对话。"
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
			text = "### 安全与交付验货（右下副席 B）\n\n- **凭据零落盘**：出站前已自动掩码敏感密钥与本机路径；临时 API Key 仅驻留服务内存。\n- **三厂独立性**：左席、右上、右下分属不同厂商时顶部绿灯常亮，消除单一模型幻觉盲区。\n- **防篡改落槌**：定稿后点击顶部 **封存证明** 即可生成本机 Ed25519 数字封条。"
		} else {
			text = "### Security & Delivery Audit (Deputy B)\n\n- **Zero Plaintext Disk Keys**: Outbound text is scanned for secrets; session keys live strictly in RAM.\n- **Cross-Vendor Lamp**: Three distinct providers light the green independence indicator.\n- **Ed25519 Seal**: Click **Seal Proof** to stamp key conclusions locally."
		}
	default:
		if zh {
			text = "### 第 4 刀刃冷眼专席\n\n- **关键追问**：新用户第一次打开页面，能否零学习成本直接看懂并跑通？\n- **裁决**：本机已登录 CLI 自动就位 + 16 大模型随切随用 + `⌘K` 全局命令面板，零摩擦上手。"
		} else {
			text = "### 4th Blade Challenger\n\n- **Key Question**: Can a first-time developer get value in under 15 seconds?\n- **Verdict**: Auto-bound local CLIs + 16 instant models + `⌘K` palette eliminate setup friction."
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

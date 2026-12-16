package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type trioPaneManifest struct {
	Role        string `json:"role"`
	PositionZH  string `json:"position_zh"`
	CLI         string `json:"cli"`
	Provider    string `json:"provider"`
	ModeBadge   string `json:"mode_badge"`
	TmuxSession string `json:"tmux_session,omitempty"`
	DutyZH      string `json:"duty_zh"`
}

type trioSessionManifest struct {
	Session           string             `json:"session"`
	Backend           string             `json:"backend"`
	Worktree          string             `json:"worktree"`
	TmuxPath          string             `json:"tmux_path,omitempty"`
	FlagshipDefault   bool               `json:"flagship_default"`
	IndependenceGrade string             `json:"independence_grade"`
	CreatedAt         time.Time          `json:"created_at"`
	Panes             []trioPaneManifest `json:"panes"`
}

func trioSeatDutySummary(role, cli string, flagship bool) (posZH, dutyZH string) {
	switch role {
	case "lead":
		posZH = "左席 (统筹/前端)"
		if flagship {
			return posZH, "AGY 统筹拆步与前端交互/视觉主写（严格单写手互斥）/ 召集多向总线对读 / 口径A sha256_16 定盘 / 60%自动压缩"
		}
		return posZH, fmt.Sprintf("%s 牵头统筹：全局分步 / 前端主写 / 召集多向对读 / 口径A sha256_16 定盘", strings.ToUpper(cli))
	case "deputy_a":
		posZH = "右上 (架构复审A)"
		if flagship {
			return posZH, "Grok 4.7 (medium) 架构与边界复审官：独立盲审 / 排查架构与协议漏洞 / 交叉质询表决 / 300k 水位监测（全程异源双审）"
		}
		return posZH, fmt.Sprintf("%s 架构复审官：异源独立盲审 / 排查架构与协议漏洞 / 交叉质询投票", strings.ToUpper(cli))
	default:
		posZH = "右下 (后端/安全B)"
		if flagship {
			return posZH, "Codex 后端核心算法/并发边界主写（单写手接棒）与独立安全复审 / 竞态单测验证 / 3×缓存基线提醒与收口重置"
		}
		return posZH, fmt.Sprintf("%s 后端主写与安全复审：后端核心实现 / 并发与安全边界审查 / 收口重置", strings.ToUpper(cli))
	}
}

func selfBinaryPath() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		if realExe, rerr := filepath.EvalSymlinks(exe); rerr == nil && realExe != "" {
			return realExe
		}
		return exe
	}
	return "tongtou"
}

func isFlagshipTrioCLIs(lead, depA, depB string) bool {
	return lead == "agy" && depA == "grok" && depB == "codex"
}

func saveTrioManifest(plan trioPlan, subMap map[string]string) error {
	return saveTrioManifestWithState("", plan, subMap)
}

func saveTrioManifestWithState(stateDirOverride string, plan trioPlan, subMap map[string]string) error {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return err
	}
	dir := filepath.Join(sdir, "trio")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	flagship := len(plan.Panes) == 3 && isFlagshipTrioCLIs(plan.Panes[0].CLI, plan.Panes[1].CLI, plan.Panes[2].CLI)
	m := trioSessionManifest{
		Session:           plan.Session,
		Backend:           plan.Backend,
		Worktree:          plan.Worktree,
		TmuxPath:          plan.TmuxPath,
		FlagshipDefault:   flagship,
		IndependenceGrade: plan.IndependenceGrade,
		CreatedAt:         time.Now().UTC(),
	}
	for _, p := range plan.Panes {
		_, badge := trioSeatDefaultArgs(p.CLI)
		posZH, dutyZH := trioSeatDutySummary(p.Role, p.CLI, flagship)
		m.Panes = append(m.Panes, trioPaneManifest{
			Role:        p.Role,
			PositionZH:  posZH,
			CLI:         p.CLI,
			Provider:    p.Provider,
			ModeBadge:   badge,
			TmuxSession: subMap[p.Role],
			DutyZH:      dutyZH,
		})
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, plan.Session+".json"), raw, 0o600)
}

func readTrioManifestFile(p, session string) (trioSessionManifest, error) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return trioSessionManifest{}, fmt.Errorf("trio session %q not found", session)
	}
	var m trioSessionManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return trioSessionManifest{}, err
	}
	return m, nil
}

func loadTrioManifest(session string) (trioSessionManifest, string, error) {
	if !validTrioSessionRe.MatchString(session) {
		return trioSessionManifest{}, "", errors.New("invalid --verify session ID")
	}
	sdir, err := resolveStateDir("")
	if err != nil {
		return trioSessionManifest{}, "", err
	}
	p := filepath.Join(sdir, "trio", session+".json")
	m, err := readTrioManifestFile(p, session)
	return m, p, err
}

// runTrioVerifyLive performs a zero-token (<30ms) post-split live check of all 3 seats
// and prints a clean, zero-jargon readiness & division-of-labor table.
func runTrioVerifyLive(session string, asJSON bool) error {
	return runTrioVerifyLiveWithState("", session, asJSON)
}

func runTrioVerifyLiveWithState(stateDirOverride, session string, asJSON bool) error {
	m, err := loadTrioManifestFromState(stateDirOverride, session)
	if err != nil {
		return err
	}
	tmuxBin := m.TmuxPath
	if tmuxBin == "" {
		tmuxBin, _ = exec.LookPath("tmux")
	}
	type seatCheck struct {
		Role       string `json:"role"`
		PositionZH string `json:"position_zh"`
		CLI        string `json:"cli"`
		ModeBadge  string `json:"mode_badge"`
		Session    string `json:"tmux_session,omitempty"`
		DutyZH     string `json:"duty_zh"`
		Status     string `json:"status"`
	}
	checks := make([]seatCheck, 0, len(m.Panes))
	allOK := true
	for _, p := range m.Panes {
		st := "READY"
		if p.TmuxSession != "" && tmuxBin != "" {
			if !tmuxTargetAlive(tmuxBin, p.TmuxSession) {
				st = "OFFLINE"
				allOK = false
			}
		} else if _, lerr := exec.LookPath(p.CLI); lerr != nil {
			st = "MISSING_CLI"
			allOK = false
		}
		checks = append(checks, seatCheck{
			Role: p.Role, PositionZH: p.PositionZH, CLI: p.CLI, ModeBadge: p.ModeBadge,
			Session: p.TmuxSession, DutyZH: p.DutyZH, Status: st,
		})
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": allOK, "session": m.Session, "flagship_default": m.FlagshipDefault,
			"independence_grade": m.IndependenceGrade, "seats": checks,
		})
	}
	provs := make([]string, 0, len(m.Panes))
	for _, p := range m.Panes {
		provs = append(provs, p.Provider)
	}
	lineupTitle := "自定义三席通用协同阵容"
	if m.FlagshipDefault {
		lineupTitle = "官方默认旗舰三席阵容（含默认分工表与五步工作流）"
	}
	fmt.Fprintf(os.Stdout, "Tongtou Matrix · 一窗三屏实机核验与分工表 [%s · %s]\n", m.Session, lineupTitle)
	fmt.Fprintln(os.Stdout, "沟通透彻，逻辑通透 —— 以系统性协同弥补单一大模型能力短板；多模型盲审交叉验证，层层抑制幻觉、动态校准方向不跑偏，高自动化归零闭环")
	fmt.Fprintln(os.Stdout, "────────────────────────────────────────────────────────────────────────────────────────")
	for _, c := range checks {
		sessTag := "主窗直连"
		if c.Session != "" {
			sessTag = c.Session
		}
		fmt.Fprintf(os.Stdout, "• %-11s │ %-24s (%s) │ %s │ [%s]\n",
			c.PositionZH, c.ModeBadge, sessTag, c.DutyZH, c.Status)
	}
	fmt.Fprintln(os.Stdout, "────────────────────────────────────────────────────────────────────────────────────────")
	fmt.Fprintf(os.Stdout, "• 跨厂独立校验：%s (%s) │ 工作目录：%s\n", m.IndependenceGrade, strings.Join(provs, " / "), m.Worktree)
	fmt.Fprintln(os.Stdout, "• 默认五步流程：① 规划拆步 › ② 多向盲审互质 › ③ 同轮续商归零 › ④ sha256_16 全员签批 › ⑤ 封存与副席收口")
	fmt.Fprintf(os.Stdout, "• 多向通信总线：tongtou bus <send|read|wait|seal|status> --session %s\n", m.Session)
	if !allOK {
		return errors.New("one or more trio seats failed live readiness check")
	}
	return nil
}

func buildTrioLeadBrief(plan trioPlan, subMap map[string]string) string {
	selfBin := selfBinaryPath()
	flagship := len(plan.Panes) == 3 && isFlagshipTrioCLIs(plan.Panes[0].CLI, plan.Panes[1].CLI, plan.Panes[2].CLI)
	p0, p1, p2 := plan.Panes[0], plan.Panes[1], plan.Panes[2]
	_, b0 := trioSeatDefaultArgs(p0.CLI)
	_, b1 := trioSeatDefaultArgs(p1.CLI)
	_, b2 := trioSeatDefaultArgs(p2.CLI)
	_, d0 := trioSeatDutySummary("lead", p0.CLI, flagship)
	_, d1 := trioSeatDutySummary("deputy_a", p1.CLI, flagship)
	_, d2 := trioSeatDutySummary("deputy_b", p2.CLI, flagship)
	sA := subMap["deputy_a"]
	if sA == "" {
		sA = plan.Session + " (pane 1)"
	}
	sB := subMap["deputy_b"]
	if sB == "" {
		sB = plan.Session + " (pane 2)"
	}
	return fmt.Sprintf(
		"当前终端已开启 Tongtou Matrix 一窗三屏协同会话（编号 %s，工作目录 %s）。\n"+
			"【本局三席位置与分工表】\n"+
			"1. 左席牵头统筹（你，lead）：%s (%s) —— %s\n"+
			"2. 右上审席 A（deputy_a，tmux 目标 %s）：%s (%s) —— %s\n"+
			"3. 右下审席 B（deputy_b，tmux 目标 %s）：%s (%s) —— %s\n"+
			"【默认协同工作流】① 规划分步与三席盲写 → ② 多向总线交叉质询（%s bus send/read/wait --session %s） → ③ 分歧同轮续商归零（禁抛选择题） → ④ 口径 A sha256_16 全员签 ACCEPT（%s bus seal） → ⑤ 单步收口后审席空闲可重置防上下文膨胀、主写席达 60%% 压缩（遇顶层方案首稿可运行 `%s blade --mode plan \"...\"`，重大安全终审可运行 `%s blade --diff` 唤起扩展终审专席 Claude）。\n"+
			"【反盲从与协同原则】以跨厂系统性协同制衡弥补单一模型能力短板：对用户提议与同伴方案必须坚持实事求是、严禁盲从附和，存在关键缺陷或更优解应直言指出。\n"+
			"【防串屏硬铁律】向右上/右下席派发指令时，必须调用受控发键门禁 `%s trio --send --to deputy_a|deputy_b --message \"...\"`（Go 引擎自动核验本窗 @tongtou_session 水印并同步记入总线），严禁裸调 tmux send-keys，严禁触碰非本局 %s / %s 的任何其他窗口。\n"+
			"【首回合动作】请立即执行一次 `%s trio --verify %s` 完成三席实机二次核对，向用户简洁展示三席就绪与分工表，然后提示“请下达本轮任务。”",
		plan.Session, plan.Worktree,
		p0.CLI, b0, d0,
		sA, p1.CLI, b1, d1,
		sB, p2.CLI, b2, d2,
		selfBin, plan.Session, selfBin, selfBin, selfBin,
		selfBin, sA, sB,
		selfBin, plan.Session,
	)
}

func trioLeadArgsWithBrief(cliName string, baseArgs []string, brief string, rawMode bool) (args []string, prePrintVerify bool) {
	if rawMode || strings.TrimSpace(brief) == "" {
		return baseArgs, false
	}
	out := append([]string(nil), baseArgs...)
	switch cliName {
	case "agy":
		return append(out, "--prompt-interactive", brief), false
	case "grok", "codex":
		return append(out, brief), false
	case "claude":
		return append(out, "--autocompact", "auto", brief), false
	default:
		// For gemini / qwen / kimi CLIs whose interactive prompt flags vary by version,
		// print the 0-token Go readiness table immediately before exec without risking an unknown flag.
		return out, true
	}
}

// interactivePickTrioSeats provides an optional terminal lineup selector (--pick or when a default CLI is missing).
func interactivePickTrioSeats(curLead, curA, curB string) (string, string, string, error) {
	allCLIs := []string{"agy", "grok", "codex", "claude", "gemini", "qwen", "kimi"}
	var installed []string
	instMap := map[string]bool{}
	for _, c := range allCLIs {
		if _, err := exec.LookPath(c); err == nil {
			installed = append(installed, c)
			instMap[c] = true
		}
	}
	autoLead, autoA, autoB := curLead, curA, curB
	if len(installed) >= 3 && (!instMap[curLead] || !instMap[curA] || !instMap[curB]) {
		autoLead, autoA, autoB = installed[0], installed[1], installed[2]
	}
	fmt.Fprintln(os.Stdout, "\n╭─ Tongtou Matrix · 一窗三屏席位阵容选择 ────────────────────────────────────╮")
	fmt.Fprintf(os.Stdout, "│ [1] 🏆 官方默认旗舰三席：左席 agy (统筹/前端) + 右上 grok 4.7 (架构复审) + 右下 codex (后端/安全) [默认回车]\n")
	fmt.Fprintf(os.Stdout, "│ [2] ⚡ 本机已装就绪组合：左 %s + 右上 %s + 右下 %s (本机已装: %s)\n", autoLead, autoA, autoB, strings.Join(installed, ", "))
	fmt.Fprintln(os.Stdout, "│ [3] ⚙️ 自定义逐席输入（支持 agy / grok / codex / claude / gemini / qwen / kimi 任意组合）")
	fmt.Fprintln(os.Stdout, "╰────────────────────────────────────────────────────────────────────────────╯")
	fmt.Fprint(os.Stdout, "请选择阵容编号 [1/2/3，直接回车选 1]: ")
	rd := bufio.NewReader(os.Stdin)
	line, _ := rd.ReadString('\n')
	switch strings.TrimSpace(line) {
	case "", "1":
		return "agy", "grok", "codex", nil
	case "2":
		return autoLead, autoA, autoB, nil
	case "3":
		ask := func(label, def string) string {
			fmt.Fprintf(os.Stdout, "  %s [默认 %s]: ", label, def)
			v, _ := rd.ReadString('\n')
			v = strings.ToLower(strings.TrimSpace(v))
			if v == "" {
				return def
			}
			return v
		}
		return ask("左席 (牵头统筹)", autoLead), ask("右上 (架构复审 A)", autoA), ask("右下 (后端安全 B)", autoB), nil
	default:
		return curLead, curA, curB, nil
	}
}

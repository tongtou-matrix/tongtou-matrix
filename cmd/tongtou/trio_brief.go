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
	Command     string `json:"command,omitempty"`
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
			Command:     p.Command,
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

type trioSeatCheck struct {
	Role       string `json:"role"`
	PositionZH string `json:"position_zh"`
	CLI        string `json:"cli"`
	ModeBadge  string `json:"mode_badge"`
	Session    string `json:"tmux_session,omitempty"`
	DutyZH     string `json:"duty_zh"`
	Status     string `json:"status"`
	Detail     string `json:"detail,omitempty"`
}

func verifyTrioManifestSeats(m trioSessionManifest, runner tmuxExecFn, lister procListFn) ([]trioSeatCheck, bool) {
	tmuxBin := m.TmuxPath
	if tmuxBin == "" {
		tmuxBin, _ = exec.LookPath("tmux")
	}
	byRole := make(map[string]trioPaneManifest, len(m.Panes))
	for _, p := range m.Panes {
		byRole[p.Role] = p
	}
	requiredRoles := []string{"lead", "deputy_a", "deputy_b"}
	ordered := make([]trioPaneManifest, 0, len(m.Panes)+3)
	seen := make(map[string]bool, 3)
	for _, role := range requiredRoles {
		if p, ok := byRole[role]; ok {
			ordered = append(ordered, p)
			seen[role] = true
		} else {
			posZH, _ := trioSeatDutySummary(role, "", m.FlagshipDefault)
			ordered = append(ordered, trioPaneManifest{Role: role, PositionZH: posZH})
		}
	}
	for _, p := range m.Panes {
		if !seen[p.Role] {
			ordered = append(ordered, p)
		}
	}

	checks := make([]trioSeatCheck, 0, len(ordered))
	allOK := true
	for _, p := range ordered {
		st := seatStatusDirectUnverified
		detail := ""
		if p.CLI == "" {
			st = seatStatusOffline
			detail = "missing seat in manifest"
			allOK = false
		} else if p.TmuxSession != "" {
			if tmuxBin == "" && runner == nil {
				st = seatStatusOffline
				detail = "tmux binary not available"
				allOK = false
			} else {
				probe := probeTmuxSeatWithDeps(tmuxBin, p.TmuxSession, m.Session, p.Role, p.CLI, runner, lister)
				st = probe.Status
				detail = probe.Detail
				if st != seatStatusReadyIdle && st != seatStatusBusy {
					allOK = false
				}
			}
		} else if _, lerr := exec.LookPath(p.CLI); lerr != nil {
			st = seatStatusMissingCLI
			detail = "CLI binary not found in PATH"
			allOK = false
		} else if p.Role == "lead" {
			st = seatStatusDirectUnverified
			detail = "direct terminal pane (unverified)"
			allOK = false
		} else {
			st = seatStatusOffline
			detail = "deputy seat has no bound tmux session"
			allOK = false
		}
		checks = append(checks, trioSeatCheck{
			Role: p.Role, PositionZH: p.PositionZH, CLI: p.CLI, ModeBadge: p.ModeBadge,
			Session: p.TmuxSession, DutyZH: p.DutyZH, Status: st, Detail: detail,
		})
	}
	return checks, allOK
}

// runTrioVerifyLive performs a zero-token (<30ms) post-split live check of all 3 seats
// and prints a clean, zero-jargon readiness & division-of-labor table.
func runTrioVerifyLive(session string, asJSON bool) error {
	return runTrioVerifyLiveWithState("", session, asJSON)
}

func runTrioVerifyLiveWithState(stateDirOverride, session string, asJSON bool) error {
	_, err := runTrioVerifyLiveReport(stateDirOverride, session, asJSON)
	return err
}

func runTrioVerifyLiveReport(stateDirOverride, session string, asJSON bool) ([]trioSeatCheck, error) {
	m, err := loadTrioManifestFromState(stateDirOverride, session)
	if err != nil {
		return nil, err
	}
	checks, allOK := verifyTrioManifestSeats(m, nil, nil)
	if asJSON {
		if encErr := json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": allOK, "session": m.Session, "flagship_default": m.FlagshipDefault,
			"independence_grade": m.IndependenceGrade, "seats": checks,
		}); encErr != nil {
			return checks, encErr
		}
		if !allOK {
			return checks, errors.New("one or more trio seats failed live readiness check")
		}
		return checks, nil
	}
	provs := make([]string, 0, len(m.Panes))
	for _, p := range m.Panes {
		provs = append(provs, p.Provider)
	}
	lineupTitle := "自定义三席通用协同阵容"
	if m.FlagshipDefault {
		lineupTitle = "官方默认旗舰三席阵容"
	}
	fmt.Fprintf(os.Stdout, "Tongtou Matrix · 一窗三屏实机核验 [%s · %s]\n", m.Session, lineupTitle)
	fmt.Fprintln(os.Stdout, "────────────────────────────────────────────────────────────────────────────────────────")
	for _, c := range checks {
		sessTag := "主窗直连"
		if c.Session != "" {
			sessTag = c.Session
		}
		statusCol := c.Status
		if c.Detail != "" {
			statusCol += ": " + c.Detail
		}
		fmt.Fprintf(os.Stdout, "• %-11s │ %-22s (%s) │ [%s]\n", c.PositionZH, c.ModeBadge, sessTag, statusCol)
	}
	fmt.Fprintln(os.Stdout, "────────────────────────────────────────────────────────────────────────────────────────")
	fmt.Fprintf(os.Stdout, "• 跨厂独立校验：%s (%s) │ 工作目录：%s\n", m.IndependenceGrade, strings.Join(provs, " / "), m.Worktree)
	fmt.Fprintf(os.Stdout, "• 多向通信总线：tongtou bus <send|read|wait|seal|status> --session %s\n", m.Session)
	if !allOK {
		return checks, errors.New("one or more trio seats failed live readiness check")
	}
	return checks, nil
}

func formatTrioSeatStatusZH(status string) string {
	switch status {
	case seatStatusReadyIdle:
		return "就绪"
	case seatStatusBusy:
		return "忙碌"
	case seatStatusAwaitingUser:
		return "待确认"
	case seatStatusShellOnly:
		return "仅壳"
	case seatStatusOffline:
		return "离线"
	case seatStatusUnknown:
		return "未知"
	case seatStatusHasDraft:
		return "含草稿"
	case seatStatusWatermarkMismatch:
		return "水印不符"
	case seatStatusMissingCLI:
		return "未安装"
	case seatStatusDirectUnverified:
		return "直连未核实"
	default:
		return "启动失败"
	}
}

var trioSeatDisplayNames = map[string]string{
	"agy": "AGY", "grok": "Grok", "codex": "Codex", "claude": "Claude", "gemini": "Gemini", "qwen": "Qwen", "kimi": "Kimi",
}

func trioDisplaySeatName(cli string) string {
	k := strings.ToLower(strings.TrimSpace(cli))
	if name, ok := trioSeatDisplayNames[k]; ok {
		return name
	}
	return strings.ToUpper(k)
}

func formatTrioStartupBanner(plan trioPlan, checks []trioSeatCheck, launchErr error) string {
	byRole := make(map[string]trioSeatCheck, len(checks))
	for _, c := range checks {
		byRole[c.Role] = c
	}
	isLive := func(st string) bool { return st == seatStatusReadyIdle || st == seatStatusBusy }
	lead, hasLead := byRole["lead"]
	depA, hasA := byRole["deputy_a"]
	depB, hasB := byRole["deputy_b"]
	deputiesLive := launchErr == nil && hasA && hasB && isLive(depA.Status) && isLive(depB.Status)
	if deputiesLive && hasLead && isLive(lead.Status) {
		return formatTrioReadyBanner(plan)
	}
	if deputiesLive && hasLead && lead.Status == seatStatusDirectUnverified {
		return fmt.Sprintf("右两席（%s / %s）已实机就绪，正在启动左席主写席…", trioDisplaySeatName(depA.CLI), trioDisplaySeatName(depB.CLI))
	}
	parts := make([]string, 0, len(checks))
	for _, c := range checks {
		lbl := c.Role
		switch c.Role {
		case "lead":
			lbl = "左 " + strings.ToUpper(c.CLI)
		case "deputy_a":
			lbl = "右上 " + strings.ToUpper(c.CLI)
		case "deputy_b":
			lbl = "右下 " + strings.ToUpper(c.CLI)
		}
		parts = append(parts, fmt.Sprintf("%s: %s", lbl, formatTrioSeatStatusZH(c.Status)))
	}
	msg := "三席状态告警（" + strings.Join(parts, " · ") + "）。"
	if launchErr != nil {
		msg += " 启动失败: " + launchErr.Error()
	}
	return msg
}

func formatTrioReadyBanner(plan trioPlan) string {
	if len(plan.Panes) == 3 && isFlagshipTrioCLIs(plan.Panes[0].CLI, plan.Panes[1].CLI, plan.Panes[2].CLI) {
		return "三席已就绪（左 AGY · 右上 Grok 4.7 · 右下 Codex Astra 6.3）。直接问我我来答；需要三席协同随时直说。"
	}
	if len(plan.Panes) == 3 {
		_, b0 := trioSeatDefaultArgs(plan.Panes[0].CLI)
		_, b1 := trioSeatDefaultArgs(plan.Panes[1].CLI)
		_, b2 := trioSeatDefaultArgs(plan.Panes[2].CLI)
		return fmt.Sprintf("三席已就绪（左 %s · 右上 %s · 右下 %s）。直接问我我来答；需要三席协同随时直说。", b0, b1, b2)
	}
	return "三席已就绪。直接问我我来答；需要三席协同随时直说。"
}

func buildTrioLeadBrief(plan trioPlan, subMap map[string]string) string {
	return buildTrioLeadBriefWithPrompt(plan, subMap, "")
}

func buildTrioLeadBriefWithPrompt(plan trioPlan, subMap map[string]string, initialPrompt string) string {
	selfBin := selfBinaryPath()
	p0, p1, p2 := plan.Panes[0], plan.Panes[1], plan.Panes[2]
	_, b0 := trioSeatDefaultArgs(p0.CLI)
	_, b1 := trioSeatDefaultArgs(p1.CLI)
	_, b2 := trioSeatDefaultArgs(p2.CLI)
	sA := subMap["deputy_a"]
	if sA == "" {
		sA = plan.Session + "-a"
	}
	sB := subMap["deputy_b"]
	if sB == "" {
		sB = plan.Session + "-b"
	}
	topo := fmt.Sprintf(
		"[Tongtou Trio session=%s | dir=%s]\n"+
			"席位：左 lead=%s(%s) | 右上 deputy_a=%s(%s, %s) | 右下 deputy_b=%s(%s, %s)\n"+
			"协同：派工 `%s trio --send --session %s --to deputy_a|deputy_b --message \"...\"`，空闲收口重置改用 `--reset-idle`（与 `--message` 互斥，禁裸调 tmux）；总线 `%s bus send|read|wait|seal --session %s`；终审 `%s blade --mode plan --prompt \"...\"` / `--diff`\n"+
			"原则：跨厂异源盲审、实事求是反盲从、单写手互斥。\n%s",
		plan.Session, plan.Worktree,
		p0.CLI, b0,
		p1.CLI, b1, sA,
		p2.CLI, b2, sB,
		selfBin, plan.Session,
		selfBin, plan.Session,
		selfBin,
		singlePassReviewRuleZH,
	)
	task := strings.TrimSpace(initialPrompt)
	if task != "" {
		gems := "\n工作纪律：\n" +
			"- L1 斥候防膨胀：大文件先定位行号再精读，或派只读斥候子代理仅回传 file:line 摘要，禁把整篇大文件塞入主席上下文。\n" +
			"- 双账本成本纪律：区分单席上下文水位（单刀收口空闲重置：Codex/AGY 用 /new，Grok/Claude 用 /clear）与 5h/周账号额度（高周额时缩刀或切富裕席，禁盲目清上下文）。\n" +
			"- 三档自然发言边界：D1 独答（0 副席消耗）；D2 快商一轮（显式标注“未表决”）；D3 正式任务/定盘（五步收敛 + 口径 A sha256_16 无异议签批）。"
		return topo + gems + "\n任务：" + task
	}
	return topo + "\n不要调用工具，简短一句确认就绪即可等待用户提问。"
}

func trioLeadLaunchArgs(plan trioPlan, subMap map[string]string, cliName string, rawMode, contMode bool, initialPrompt string) (args []string, prePrintVerify bool) {
	if contMode {
		return trioSeatContinueArgs(cliName), false
	}
	baseArgs, _ := trioSeatDefaultArgs(cliName)
	task := strings.TrimSpace(initialPrompt)
	if task == "" {
		// True 0-token blank launch: do not pass --prompt-interactive or positional prompt.
		return baseArgs, false
	}
	if rawMode {
		return trioLeadArgsWithBrief(cliName, baseArgs, task, false)
	}
	brief := buildTrioLeadBriefWithPrompt(plan, subMap, task)
	return trioLeadArgsWithBrief(cliName, baseArgs, brief, false)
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

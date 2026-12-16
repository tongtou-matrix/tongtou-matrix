package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

const (
	seatStatusReadyIdle         = "READY_IDLE"
	seatStatusBusy              = "BUSY"
	seatStatusAwaitingUser      = "AWAITING_USER"
	seatStatusHasDraft          = "HAS_DRAFT"
	seatStatusUnknown           = "UNKNOWN"
	seatStatusShellOnly         = "SHELL_ONLY"
	seatStatusOffline           = "OFFLINE"
	seatStatusWatermarkMismatch = "WATERMARK_MISMATCH"
	seatStatusMissingCLI        = "MISSING_CLI"
	seatStatusDirectUnverified  = "DIRECT_UNVERIFIED"
)

type seatLiveProbe struct {
	Target         string `json:"target,omitempty"`
	PaneID         string `json:"pane_id,omitempty"`
	PanePID        int    `json:"pane_pid,omitempty"`
	PaneCommand    string `json:"pane_command,omitempty"`
	WatermarkSess  string `json:"watermark_session,omitempty"`
	WatermarkRole  string `json:"watermark_role,omitempty"`
	WatermarkWT    string `json:"watermark_worktree,omitempty"`
	ExpectedCLI    string `json:"expected_cli,omitempty"`
	Status         string `json:"status"`
	Detail         string `json:"detail,omitempty"`
	MatchedProcess string `json:"matched_process,omitempty"`
	ScreenText     string `json:"-"`
}

type procEntry struct {
	PID, PPID        int
	Stat, Comm, Args string
}

type tmuxExecFn func(name string, args ...string) (string, error)
type procListFn func() ([]procEntry, error)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func defaultTmuxRunner(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimRight(string(out), "\r\n"), err
}

func isDefaultTmuxRunner(fn tmuxExecFn) bool {
	return fn == nil || reflect.ValueOf(fn).Pointer() == reflect.ValueOf(defaultTmuxRunner).Pointer()
}

func listSystemProcesses() ([]procEntry, error) {
	out, err := exec.Command("ps", "-eo", "pid=,ppid=,stat=,comm=,args=").Output()
	if err != nil {
		return nil, err
	}
	return parsePSOutput(string(out)), nil
}

func parsePSOutput(raw string) []procEntry {
	entries := make([]procEntry, 0, 64)
	for _, line := range strings.Split(raw, "\n") {
		pidStr, rest, ok := cutWhitespaceField(strings.TrimSpace(line))
		pid, err1 := strconv.Atoi(pidStr)
		ppidStr, rest, ok2 := cutWhitespaceField(rest)
		ppid, err2 := strconv.Atoi(ppidStr)
		stat, rest, ok3 := cutWhitespaceField(rest)
		comm, args, _ := cutWhitespaceField(rest)
		if ok && ok2 && ok3 && err1 == nil && pid > 0 && err2 == nil && ppid >= 0 && comm != "" {
			entries = append(entries, procEntry{PID: pid, PPID: ppid, Stat: stat, Comm: comm, Args: strings.TrimSpace(args)})
		}
	}
	return entries
}

func cutWhitespaceField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], strings.TrimLeft(s[i:], " \t"), true
	}
	return s, "", true
}

func cmdBaseName(s string) string {
	s = strings.Trim(strings.TrimSpace(s), "\"'")
	if s == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(filepath.Base(s)), "-")
}

func isBareShellCmd(cmd string) bool {
	switch cmdBaseName(cmd) {
	case "zsh", "bash", "sh", "fish", "dash", "ksh", "csh", "tcsh", "ash", "login":
		return true
	}
	return false
}
func isRuntimeWrapper(cmd string) bool {
	b := cmdBaseName(cmd)
	switch b {
	case "node", "nodejs", "bun", "deno", "python", "python3", "uv", "npx", "tsx", "ruby", "perl", "env":
		return true
	}
	return strings.HasPrefix(b, "python3.") || strings.HasPrefix(b, "node")
}

var cliPackageHints = map[string]string{
	"codex": "@openai/codex", "gemini": "@google/gemini-cli", "qwen": "@qwen-code/qwen-code", "agy": "antigravity",
}

func tokenMatchesCLI(tok, expected string) bool {
	expected = strings.ToLower(strings.TrimSpace(expected))
	clean := strings.Trim(strings.TrimSpace(tok), "\"'")
	if expected == "" || clean == "" {
		return false
	}
	b := cmdBaseName(clean)
	if b == expected || strings.HasPrefix(b, expected+"-") || strings.HasPrefix(b, expected+".") || strings.HasPrefix(b, expected+"_") {
		return true
	}
	low := strings.ToLower(clean)
	if strings.Contains(low, "/"+expected+"/") || strings.Contains(low, "/"+expected+"-") || strings.Contains(low, "/"+expected+"_") {
		return true
	}
	hint := cliPackageHints[expected]
	return hint != "" && strings.Contains(low, hint)
}

func processMatchesCLI(comm, args, expectedCLI string) bool {
	expected := strings.ToLower(strings.TrimSpace(expectedCLI))
	argToks := strings.Fields(args)
	argv0 := comm
	if len(argToks) > 0 {
		argv0 = argToks[0]
	}
	commBase, argv0Base := cmdBaseName(comm), cmdBaseName(argv0)
	if expected == "" {
		return !isBareShellCmd(argv0Base) && !isBareShellCmd(commBase)
	}
	if (!isBareShellCmd(commBase) && tokenMatchesCLI(commBase, expected)) ||
		(!isBareShellCmd(argv0Base) && tokenMatchesCLI(argv0, expected)) {
		return true
	}
	if (isRuntimeWrapper(argv0Base) || isRuntimeWrapper(commBase)) && len(argToks) > 1 {
		for _, tok := range argToks[1:] {
			if tok != "" && !strings.HasPrefix(tok, "-") && !strings.Contains(tok, "=") && tokenMatchesCLI(tok, expected) {
				return true
			}
		}
	}
	return false
}

func commandMatchesCLI(paneCmd, expectedCLI string) bool {
	expected := strings.ToLower(strings.TrimSpace(expectedCLI))
	cmdB := cmdBaseName(paneCmd)
	return expected != "" && cmdB != "" && !isBareShellCmd(cmdB) && !isRuntimeWrapper(cmdB) && tokenMatchesCLI(cmdB, expected)
}

func hasLiveCLIProcess(panePID int, paneCmd, expectedCLI string) bool {
	ok, _ := hasLiveCLIProcessWithList(panePID, paneCmd, expectedCLI, listSystemProcesses)
	return ok
}

func subtreeHasForeground(root int, byPID map[int]procEntry, children map[int][]int) (hasStat, fg bool) {
	seen := make(map[int]bool, 8)
	for q := []int{root}; len(q) > 0; {
		cur := q[0]
		q = q[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		if ent, ok := byPID[cur]; ok && ent.Stat != "" {
			hasStat = true
			if strings.Contains(ent.Stat, "+") && !strings.HasPrefix(ent.Stat, "T") && !strings.HasPrefix(ent.Stat, "Z") {
				fg = true
			}
		}
		q = append(q, children[cur]...)
	}
	return hasStat, fg
}

func hasLiveCLIProcessWithList(panePID int, paneCmd, expectedCLI string, lister procListFn) (bool, string) {
	expected, cmdB := strings.ToLower(strings.TrimSpace(expectedCLI)), cmdBaseName(paneCmd)
	fallback := func() (bool, string) {
		if commandMatchesCLI(paneCmd, expected) {
			return true, paneCmd
		}
		return false, ""
	}
	if panePID <= 0 {
		return fallback()
	}
	if lister == nil {
		lister = listSystemProcesses
	}
	procs, err := lister()
	if err != nil {
		return fallback()
	}
	byPID, children := make(map[int]procEntry, len(procs)), make(map[int][]int, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
		children[p.PPID] = append(children[p.PPID], p.PID)
	}
	visited := make(map[int]bool, 16)
	for queue := []int{panePID}; len(queue) > 0; {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		if ent, ok := byPID[cur]; ok && processMatchesCLI(ent.Comm, ent.Args, expected) {
			hasStat, fg := subtreeHasForeground(cur, byPID, children)
			if (!hasStat && !isBareShellCmd(cmdB)) || (hasStat && fg) {
				if ent.Args != "" {
					return true, ent.Args
				}
				return true, ent.Comm
			}
		}
		queue = append(queue, children[cur]...)
	}
	return false, ""
}

const (
	promptStateNone  = 0
	promptStateEmpty = 1
	promptStateDraft = 2
	spinnerRunes     = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◐◓◑◒⣾⣽⣻⢿⡿⣟⣯⣷"
)

var exactPromptPlaceholders = map[string]bool{
	"type a message": true, "type a message...": true, "type a message…": true, "type your message": true, "type your message...": true, "type your message…": true,
	"type here": true, "type here...": true, "type a prompt": true, "type a prompt...": true, "type /help for help": true, "placeholder": true,
	"ask anything": true, "ask anything...": true, "ask anything…": true, "ask a question": true, "ask a question...": true, "ask a follow-up": true, "ask a follow-up...": true,
	"ask codex to do anything": true, "ask codex to do anything...": true, "ask codex anything": true, "ask claude": true, "ask claude...": true, "ask grok": true, "ask grok...": true,
	"ask grok anything": true, "ask gemini": true, "ask antigravity": true, "send a message": true, "send a message...": true, "send a message…": true,
	"enter a prompt": true, "enter a prompt...": true, "enter your prompt": true, "enter message": true, "message...": true, "message…": true, "prompt...": true, "prompt…": true,
	"what can i help with?": true, "what can i help you with?": true, "what would you like to do?": true, "how can i help?": true, "how can i help you?": true,
}

func isPromptPlaceholder(rest string) bool {
	low := strings.ToLower(strings.TrimSpace(rest))
	return low == "" || exactPromptPlaceholders[low]
}

func extractPromptLineContent(line string) (string, bool) {
	s := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│┃"))
	switch {
	case s == "":
		return "", false
	case strings.HasPrefix(s, "❯"):
		return strings.TrimSpace(strings.TrimPrefix(s, "❯")), true
	case strings.HasPrefix(s, "›"):
		return strings.TrimSpace(strings.TrimPrefix(s, "›")), true
	case s[0] == '>' && (len(s) == 1 || s[1] == ' ' || s[1] == '\t'):
		return strings.TrimSpace(s[1:]), true
	}
	return "", false
}

var (
	statusChromeTokens = []string{"? for shortcuts", "← for agents", "shift+tab", "ctrl+", "tab:", "always-approve", "tok/s", "清屏线", "已用"}
	statusModelMarkers = []string{"gpt-", "grok-", "gemini-", "claude-", "· gpt-", "· grok ", "· grok-", "· gemini ", "· gemini-", "· claude ", "· claude-"}
	statusModelTiers   = []string{"sonnet", "opus", "haiku", "pro", "flash", "neon", "carbon", "medium", "high", "low", "fast", "mini"}
	statusCtxRe        = regexp.MustCompile(`(?i)(?:^|[·|•]\s*)ctx\s+\d`)
	statusPercentRe    = regexp.MustCompile(`(?i)(?:^|[·|•(]\s*)\d{1,3}%\b|\b\d{1,3}%\s*(?:left|used|context|ctx|remaining|quota|free)\b`)
	loadingBusyTokens  = []string{"loading", "thinking", "working", "connecting", "initializing", "starting", "booting", "generating", "running", "still streaming", "streaming", "waiting for response", "esc to interrupt", "ctrl+c to cancel", "ctrl-c to cancel", "加载中", "思考中", "处理中", "正在生成"}
	awaitPanePatterns  = [][2]string{
		{"do you trust the contents", "trust confirmation prompt"}, {"trust this folder", "trust folder prompt"}, {"do you want to proceed", "confirmation prompt"},
		{"please sign in", "sign-in prompt"}, {"sign in to", "sign-in prompt"}, {"sign in with", "sign-in prompt"}, {"login required", "sign-in prompt"},
		{"enter api key", "API key prompt"}, {"enter your api key", "API key prompt"}, {"paste your api key", "API key prompt"}, {"api key:", "API key prompt"}, {"api key required", "API key prompt"},
		{"allow once", "permission prompt"}, {"allow always", "permission prompt"}, {"allow for this session", "permission prompt"}, {"do you want to allow", "permission prompt"},
		{"allow this command", "permission prompt"}, {"allow this tool", "permission prompt"}, {"[y/n]", "y/N confirmation prompt"}, {"(y/n)", "y/N confirmation prompt"},
		{" y/n?", "y/N confirmation prompt"}, {"press enter to continue", "enter confirmation prompt"}, {"press enter to confirm", "enter confirmation prompt"},
	}
	busyPanePatterns = []string{"esc to interrupt", "ctrl+c to cancel", "ctrl-c to cancel", "working (", "waiting for response", "thinking...", "thinking…", "running tool", "running command", "running...", "running…", "generating...", "generating…"}
)

func isBoxBorderLine(s string) bool {
	hasRule := false
	for _, r := range strings.TrimSpace(s) {
		if r == '─' || r == '═' || r == '━' {
			hasRule = true
		} else if !strings.ContainsRune("┄┅┈┉╭╮╰╯┌┐└┘├┤┬┴┼ ", r) {
			return false
		}
	}
	return hasRule
}

func isKnownStatusChromeLine(line string) bool {
	if isBoxBorderLine(line) {
		return true
	}
	s := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│┃•●◆▸▪"))
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	for _, tok := range statusChromeTokens {
		if strings.Contains(low, tok) {
			return true
		}
	}
	if statusCtxRe.MatchString(low) || statusPercentRe.MatchString(low) {
		return true
	}
	for _, m := range statusModelMarkers {
		if (strings.HasPrefix(m, "·") && strings.Contains(low, m)) || (!strings.HasPrefix(m, "·") && strings.HasPrefix(low, m)) {
			return true
		}
	}
	for _, pfx := range []string{"grok ", "gemini ", "claude "} {
		if rest, ok := strings.CutPrefix(low, pfx); ok {
			rest = strings.TrimSpace(rest)
			if rest != "" && ((rest[0] >= '0' && rest[0] <= '9') || strings.ContainsAny(rest, "·|")) {
				return true
			}
			for _, tier := range statusModelTiers {
				if strings.HasPrefix(rest, tier) {
					return true
				}
			}
		}
	}
	return false
}

func isLoadingOrBusyLine(line string) bool {
	if strings.ContainsAny(line, spinnerRunes) {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│┃•●◆▸▪")))
	trimmed := strings.TrimRight(low, ".… ")
	for _, tok := range loadingBusyTokens {
		if trimmed == tok || strings.HasPrefix(low, tok+" ") || strings.HasPrefix(low, tok+"(") ||
			strings.HasPrefix(low, tok+"...") || strings.HasPrefix(low, tok+"…") || (len(tok) >= 10 && strings.Contains(low, tok)) {
			return true
		}
	}
	return false
}

func inspectActivePrompt(nonEmpty []string) (state int, content string, promptIdx int) {
	start := max(0, len(nonEmpty)-25)
	for i := len(nonEmpty) - 1; i >= start; i-- {
		c, ok := extractPromptLineContent(nonEmpty[i])
		if !ok {
			continue
		}
		if c != "" && !isPromptPlaceholder(c) {
			return promptStateDraft, c, i
		}
		hasUnrecognized := false
		for _, below := range nonEmpty[i+1:] {
			if isLoadingOrBusyLine(below) {
				return promptStateNone, "", -1
			}
			if !isKnownStatusChromeLine(below) {
				hasUnrecognized = true
			}
		}
		if hasUnrecognized {
			return promptStateDraft, "", i
		}
		return promptStateEmpty, "", i
	}
	return promptStateNone, "", -1
}

func classifyPaneScreen(paneText string) (status, detail string) {
	clean := ansiEscapeRe.ReplaceAllString(paneText, "")
	var nonEmpty []string
	for _, ln := range strings.Split(clean, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return seatStatusUnknown, "blank pane screen"
	}
	zone := nonEmpty[max(0, len(nonEmpty)-10):]
	zoneJoined := strings.ToLower(strings.Join(zone, "\n"))
	for _, ap := range awaitPanePatterns {
		if strings.Contains(zoneJoined, ap[0]) {
			return seatStatusAwaitingUser, ap[1]
		}
	}
	for _, bp := range busyPanePatterns {
		if strings.Contains(zoneJoined, bp) {
			return seatStatusBusy, "active indicator: " + bp
		}
	}
	for _, ln := range zone {
		low := strings.ToLower(ln)
		if low == "thinking" || strings.HasPrefix(low, "thinking ") || strings.HasPrefix(low, "thinking(") {
			return seatStatusBusy, "active indicator: thinking"
		}
		if strings.ContainsAny(ln, spinnerRunes) {
			return seatStatusBusy, "active spinner"
		}
	}
	switch st, _, _ := inspectActivePrompt(nonEmpty); st {
	case promptStateDraft:
		return seatStatusHasDraft, "uncommitted draft in input prompt"
	case promptStateEmpty:
		return seatStatusReadyIdle, ""
	default:
		return seatStatusUnknown, "no recognized input prompt in bottom screen"
	}
}

func probeTmuxSeat(tmuxPath, target, expectedSession, expectedRole, expectedCLI string) seatLiveProbe {
	return probeTmuxSeatWithDeps(tmuxPath, target, expectedSession, expectedRole, expectedCLI, nil, nil)
}

func probeTmuxSeatWithDeps(tmuxPath, target, expectedSession, expectedRole, expectedCLI string, runner tmuxExecFn, lister procListFn) seatLiveProbe {
	res := seatLiveProbe{Target: target, ExpectedCLI: strings.ToLower(strings.TrimSpace(expectedCLI)), Status: seatStatusOffline}
	if strings.TrimSpace(target) == "" || (tmuxPath == "" && runner == nil) {
		res.Detail = "missing tmux binary or target"
		return res
	}
	if runner == nil {
		runner = defaultTmuxRunner
	} else if !isDefaultTmuxRunner(runner) && lister == nil {
		lister = func() ([]procEntry, error) { return nil, fmt.Errorf("mock tmux runner without process table") }
	}
	meta, err := runner(tmuxPath, "display-message", "-p", "-t", tmuxExactPaneTarget(target), "#{pane_id}|#{pane_pid}|#{pane_current_command}|#{@tongtou_session}|#{@tongtou_role}|#{@tongtou_worktree}")
	if err != nil {
		res.Detail = "tmux target unreachable"
		return res
	}
	parts := strings.Split(strings.TrimSpace(meta), "|")
	if (len(parts) != 5 && len(parts) != 6) || !isTmuxPaneID(parts[0]) {
		res.Detail = fmt.Sprintf("unexpected tmux metadata %q", strings.TrimSpace(meta))
		return res
	}
	if isTmuxPaneID(target) && parts[0] != target {
		res.Status, res.Detail = seatStatusWatermarkMismatch, fmt.Sprintf("resolved pane %s != target %s", parts[0], target)
		return res
	}
	res.PaneID = parts[0]
	res.PanePID, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
	res.PaneCommand, res.WatermarkSess, res.WatermarkRole = strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3]), strings.TrimSpace(parts[4])
	if len(parts) == 6 {
		res.WatermarkWT = strings.TrimSpace(parts[5])
	}
	if (expectedSession != "" && res.WatermarkSess != expectedSession) || (expectedRole != "" && res.WatermarkRole != expectedRole) {
		res.Status, res.Detail = seatStatusWatermarkMismatch, fmt.Sprintf("expected %s/%s, got %s/%s", expectedSession, expectedRole, res.WatermarkSess, res.WatermarkRole)
		return res
	}
	alive, matched := hasLiveCLIProcessWithList(res.PanePID, res.PaneCommand, res.ExpectedCLI, lister)
	if !alive {
		if isBareShellCmd(res.PaneCommand) {
			res.Status, res.Detail = seatStatusShellOnly, fmt.Sprintf("bare shell %q without live %s process", res.PaneCommand, res.ExpectedCLI)
		} else {
			res.Status, res.Detail = seatStatusOffline, fmt.Sprintf("expected CLI %q not running (pane_cmd=%q)", res.ExpectedCLI, res.PaneCommand)
		}
		return res
	}
	res.MatchedProcess = matched
	capText, capErr := runner(tmuxPath, "capture-pane", "-p", "-S", "-40", "-t", res.PaneID)
	if capErr != nil {
		res.Status, res.Detail = seatStatusUnknown, "capture-pane failed"
		return res
	}
	if res.ScreenText = ansiEscapeRe.ReplaceAllString(capText, ""); strings.TrimSpace(res.ScreenText) == "" {
		res.Status, res.Detail = seatStatusUnknown, "blank pane screen"
		return res
	}
	res.Status, res.Detail = classifyPaneScreen(res.ScreenText)
	return res
}

func isSeatLiveStatus(s string) bool {
	return s == seatStatusReadyIdle || s == seatStatusBusy || s == seatStatusHasDraft || s == seatStatusAwaitingUser
}
func isSeatBootedStatus(s string) bool {
	return s == seatStatusReadyIdle || s == seatStatusBusy || s == seatStatusHasDraft
}

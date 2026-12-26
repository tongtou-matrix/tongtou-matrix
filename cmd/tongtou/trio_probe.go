package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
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
	PaneWidth      int    `json:"pane_width,omitempty"`
	PaneCommand    string `json:"pane_command,omitempty"`
	WatermarkSess  string `json:"watermark_session,omitempty"`
	WatermarkRole  string `json:"watermark_role,omitempty"`
	WatermarkWT    string `json:"watermark_worktree,omitempty"`
	ExpectedCLI    string `json:"expected_cli,omitempty"`
	Status         string `json:"status"`
	Detail         string `json:"detail,omitempty"`
	MatchedProcess string `json:"matched_process,omitempty"`
	MatchedPID     int    `json:"matched_pid,omitempty"`
	ScreenText     string `json:"-"`
}

type procEntry struct {
	PID, PPID        int
	Stat, Comm, Args string
}

type tmuxExecFn func(name string, args ...string) (string, error)
type procListFn func() ([]procEntry, error)

var (
	ansiEscapeRe              = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	trioProcLister procListFn = listSystemProcesses
)

// Only the short-lived control client belongs to the caller. The tmux
// server and interactive sessions have their own lifetime and identity.
func runTerminalControl(cmd *exec.Cmd) error {
	ctx, cancel := context.WithTimeout(context.Background(), managedExecTimeout)
	defer cancel()
	return runOwned(ctx, cmd, "")
}

func controlOutput(cmd *exec.Cmd, combined bool) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout = &out
	if combined {
		cmd.Stderr = &out
	}
	err := runTerminalControl(cmd)
	return out.Bytes(), err
}

func defaultTmuxRunner(name string, args ...string) (string, error) {
	out, err := controlOutput(exec.Command(name, args...), true)
	return strings.TrimRight(string(out), "\r\n"), err
}

func listSystemProcesses() ([]procEntry, error) {
	out, err := controlOutput(exec.Command("ps", "-eo", "pid=,ppid=,stat=,comm=,args="), false)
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
	case "node", "nodejs", "bun", "deno", "python", "python3", "uv", "uvx", "npx", "tsx", "ruby", "perl", "env":
		return true
	}
	return strings.HasPrefix(b, "python3.") || strings.HasPrefix(b, "node")
}

var cliPackageHints = map[string]string{
	"codex": "@openai/codex", "gemini": "@google/gemini-cli", "qwen": "@qwen-code/qwen-code", "agy": "antigravity",
	"kimi": "moonshot",
}

func tokenMatchesCLI(tok, expected string) bool {
	expected = strings.ToLower(strings.TrimSpace(expected))
	clean := strings.Trim(strings.TrimSpace(tok), "\"'")
	if expected == "" || clean == "" {
		return false
	}
	if expected == "kimi" {
		return isKimiEntrypoint(clean)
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
		if expected == "kimi" {
			return kimiWrapperMatches(argToks[1:])
		}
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

func probeLiveCLIProcess(panePID int, paneCmd, expectedCLI string, lister procListFn) (bool, int, string, error) {
	expected, cmdB := strings.ToLower(strings.TrimSpace(expectedCLI)), cmdBaseName(paneCmd)
	if panePID <= 0 {
		return false, 0, "", errors.New("missing pane PID for foreground process verification")
	}
	if lister == nil {
		lister = trioProcLister
		if lister == nil {
			lister = listSystemProcesses
		}
	}
	procs, err := lister()
	if err != nil {
		return false, 0, "", err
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
					return true, ent.PID, ent.Args, nil
				}
				return true, ent.PID, ent.Comm, nil
			}
		}
		queue = append(queue, children[cur]...)
	}
	return false, 0, "", nil
}

func hasLiveCLIProcessWithList(panePID int, paneCmd, expectedCLI string, lister procListFn) (bool, string) {
	alive, _, matched, err := probeLiveCLIProcess(panePID, paneCmd, expectedCLI, lister)
	if err != nil {
		return false, ""
	}
	return alive, matched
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
	}
	meta, err := runner(tmuxPath, "display-message", "-p", "-t", tmuxExactPaneTarget(target), "#{pane_id}|#{pane_pid}|#{pane_current_command}|#{@tongtou_session}|#{@tongtou_role}|#{@tongtou_worktree}|#{pane_width}")
	if err != nil {
		res.Detail = "tmux target unreachable"
		return res
	}
	parts := strings.Split(strings.TrimSpace(meta), "|")
	if (len(parts) < 5 || len(parts) > 7) || !isTmuxPaneID(parts[0]) {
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
	if len(parts) >= 6 {
		res.WatermarkWT = strings.TrimSpace(parts[5])
	}
	if len(parts) == 7 {
		if w, werr := strconv.Atoi(strings.TrimSpace(parts[6])); werr == nil && w > 0 {
			res.PaneWidth = w
		}
	}
	if (expectedSession != "" && res.WatermarkSess != expectedSession) || (expectedRole != "" && res.WatermarkRole != expectedRole) {
		res.Status, res.Detail = seatStatusWatermarkMismatch, fmt.Sprintf("expected %s/%s, got %s/%s", expectedSession, expectedRole, res.WatermarkSess, res.WatermarkRole)
		return res
	}
	alive, matchedPID, matched, listErr := probeLiveCLIProcess(res.PanePID, res.PaneCommand, res.ExpectedCLI, lister)
	if listErr != nil {
		res.Status, res.Detail = seatStatusUnknown, fmt.Sprintf("foreground process check unavailable: %v", listErr)
		return res
	}
	if !alive {
		if isBareShellCmd(res.PaneCommand) {
			res.Status, res.Detail = seatStatusShellOnly, fmt.Sprintf("bare shell %q without live %s process", res.PaneCommand, res.ExpectedCLI)
		} else {
			res.Status, res.Detail = seatStatusOffline, fmt.Sprintf("expected CLI %q not running (pane_cmd=%q)", res.ExpectedCLI, res.PaneCommand)
		}
		return res
	}
	res.MatchedProcess = matched
	res.MatchedPID = matchedPID
	capText, capErr := runner(tmuxPath, "capture-pane", "-p", "-J", "-t", res.PaneID)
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

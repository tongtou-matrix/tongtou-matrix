package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	bladeMaxDiffBytes = 18000
	bladeUsage        = `usage: tongtou blade [--mode audit|plan] [--via auto|agy|claude] [--tier sonnet|opus] [--effort medium|high]
                     [--prompt TEXT | --prompt-file FILE] [--diff] [--file REL_PATH]
                     [--worktree DIR] [--out FILE] [--session|--bus-session BUS_SID] [--dry-run] [--json]
Invoke the on-demand Left-Bottom Extension Audit Seat (Claude specialist) from the terminal:
  - --mode audit (default): Independent contract/security audit using Claude Sonnet 5.5 (medium, concise feed)
  - --mode plan:            Single-pass top-level architecture Plan using Claude Opus 5.5 (medium)
  - --via auto (default):   Prefers AGY built-in Claude quota ('agy'), falling back to standalone 'claude' CLI
  - Slim-feed discipline:   Automatically attaches confined --diff (staged+unstaged+untracked) / --file,
                            verifies verdict/evasions, seals output with Caliber-A sha256_16, and posts to 'tongtou bus'.`
)

var (
	bladeStreamRunner = runStreamCLI
	bladeLookPath     = exec.LookPath
	bladeVerdictRe    = regexp.MustCompile(`(?im)(?:^|[\s*` + "`" + `])verdict\s*[:=]\s*[*` + "`" + `]*(ACCEPT|CONTEST)(?:\s|$|[*` + "`" + `.,;)])`)
	bladeBlockersRe   = regexp.MustCompile(`(?im)(?:^|[\s*` + "`" + `])blockers\s*[:=]\s*[*` + "`" + `]*([0-9]+)\b`)
)

type bladePlan struct {
	Mode       string `json:"mode"`
	ViaCLI     string `json:"via_cli"`
	Channel    string `json:"channel"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Worktree   string `json:"worktree"`
	Installed  bool   `json:"installed"`
	BusSession string `json:"bus_session,omitempty"`
}

func resolveBladeRoute(mode, via, tier, effort string) (cliName, channel, modelSlug, eff string, installed bool, err error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "audit"
	}
	if mode != "audit" && mode != "plan" {
		return "", "", "", "", false, errors.New("--mode must be audit or plan")
	}
	tier = strings.ToLower(strings.TrimSpace(tier))
	if tier == "" {
		if mode == "plan" {
			tier = "opus"
		} else {
			tier = "sonnet"
		}
	}
	if tier != "sonnet" && tier != "opus" {
		return "", "", "", "", false, errors.New("--tier must be sonnet or opus")
	}
	eff = strings.ToLower(strings.TrimSpace(effort))
	if eff == "" {
		eff = "medium"
	}
	if validEffort(eff) == "" {
		return "", "", "", "", false, errors.New("--effort must be low, medium, high, xhigh, or max")
	}
	via = strings.ToLower(strings.TrimSpace(via))
	if via == "" {
		via = "auto"
	}
	_, agyErr := bladeLookPath("agy")
	_, claudeErr := bladeLookPath("claude")
	switch via {
	case "auto":
		if agyErr == nil {
			cliName, installed = "agy", true
		} else if claudeErr == nil {
			cliName, installed = "claude", true
		} else {
			cliName, installed = "agy", false
		}
	case "agy":
		cliName, installed = "agy", agyErr == nil
	case "claude":
		cliName, installed = "claude", claudeErr == nil
	default:
		return "", "", "", "", false, errors.New("--via must be auto, agy, or claude")
	}
	if cliName == "agy" {
		channel = "agy_builtin_claude"
		if tier == "opus" {
			modelSlug = "claude-opus-5-5"
		} else {
			modelSlug = "claude-sonnet-5-5"
		}
	} else {
		channel = "standalone_claude_cli"
		modelSlug = tier
	}
	return cliName, channel, modelSlug, eff, installed, nil
}

// truncateBladeUTF8 truncates s to at most maxBytes without ever splitting a UTF-8 rune.
func truncateBladeUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(s) > 0
	}
	if len(s) <= maxBytes {
		return s, false
	}
	cut := 0
	for i, r := range s {
		sz := utf8.RuneLen(r)
		if i+sz > maxBytes {
			break
		}
		cut = i + sz
	}
	return s[:cut], true
}

func collectBladeGitDiff(ctx context.Context, dir string, maxBytes int) (string, bool, error) {
	if strings.TrimSpace(dir) == "" {
		return "", false, errors.New("no staged, unstaged, or untracked changes found for --diff: empty worktree")
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(tctx, "git", args...)
		cmd.Dir = dir
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", err
		}
		return out.String(), nil
	}
	if inside, err := runGit("rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(inside) != "true" {
		return "", false, errors.New("no staged, unstaged, or untracked changes found for --diff: worktree is not a git repository")
	}
	staged, err := runGit("diff", "--cached", "--no-color")
	if err != nil {
		return "", false, fmt.Errorf("failed to inspect staged git diff: %w", err)
	}
	unstaged, err := runGit("diff", "--no-color")
	if err != nil {
		return "", false, fmt.Errorf("failed to inspect unstaged git diff: %w", err)
	}
	statusOut, err := runGit("status", "--porcelain=v1", "-uall")
	if err != nil {
		return "", false, fmt.Errorf("failed to inspect git status: %w", err)
	}
	var untracked []string
	for _, line := range strings.Split(statusOut, "\n") {
		if strings.HasPrefix(line, "?? ") {
			untracked = append(untracked, strings.TrimSpace(line[3:]))
		}
	}
	if strings.TrimSpace(staged) == "" && strings.TrimSpace(unstaged) == "" && len(untracked) == 0 {
		return "", false, errors.New("no staged, unstaged, or untracked changes found for --diff")
	}

	var b strings.Builder
	if strings.TrimSpace(staged) != "" {
		b.WriteString("# Staged changes (git diff --cached)\n")
		b.WriteString(redact.RedactCrashText(staged))
		if !strings.HasSuffix(staged, "\n") {
			b.WriteByte('\n')
		}
	}
	if strings.TrimSpace(unstaged) != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("# Unstaged changes (git diff)\n")
		b.WriteString(redact.RedactCrashText(unstaged))
		if !strings.HasSuffix(unstaged, "\n") {
			b.WriteByte('\n')
		}
	}
	if len(untracked) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("# Untracked files (git status --porcelain)\n")
		for _, p := range untracked {
			b.WriteString("?? ")
			b.WriteString(p)
			b.WriteByte('\n')
		}
	}
	trimmed, truncated := truncateBladeUTF8(strings.TrimRight(b.String(), "\n"), maxBytes)
	if truncated {
		trimmed += fmt.Sprintf("\n... [slim diff truncated at %d bytes; truncated=true]", maxBytes)
	}
	return trimmed, truncated, nil
}

func parseBladeVerdict(output string) (verdict string, blockers int, hasBlockers bool) {
	verdict = "UNPARSED"
	if matches := bladeVerdictRe.FindAllStringSubmatch(output, -1); len(matches) > 0 {
		verdict = strings.ToUpper(matches[len(matches)-1][1])
	}
	if matches := bladeBlockersRe.FindAllStringSubmatch(output, -1); len(matches) > 0 {
		if n, err := strconv.Atoi(matches[len(matches)-1][1]); err == nil && n >= 0 {
			blockers, hasBlockers = n, true
		}
	}
	return verdict, blockers, hasBlockers
}

func sanitizeBladeBodyForSeal(raw string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "path:") || strings.HasPrefix(ln, "path=") ||
			strings.HasPrefix(ln, "sha256_16:") || strings.HasPrefix(ln, "sha256_16=") {
			lines[i] = " " + ln
		}
	}
	return strings.Join(lines, "\n")
}

func writeCanonicalBladeOut(outPath, finalText string) (absOut, sha16 string, err error) {
	absOut, err = packAbsolute(outPath)
	if err != nil {
		return "", "", errors.New("invalid --out path")
	}
	canonical, res, serr := seal.SealBytes([]byte(sanitizeBladeBodyForSeal(finalText)), absOut)
	if serr != nil {
		return "", "", fmt.Errorf("cannot seal --out file: %w", serr)
	}
	if _, verr := seal.VerifyCanonicalBytes(canonical, absOut); verr != nil {
		return "", "", fmt.Errorf("canonical verification failed for --out file: %w", verr)
	}
	if werr := os.WriteFile(absOut, canonical, 0o600); werr != nil {
		return "", "", fmt.Errorf("cannot write --out file: %w", werr)
	}
	return absOut, res.SHA256_16, nil
}

func runBlade(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, bladeUsage)
		return nil
	}
	fs := flag.NewFlagSet("blade", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mode := fs.String("mode", "audit", "audit or plan")
	via := fs.String("via", "auto", "auto, agy (AGY built-in Claude), or claude (standalone Claude CLI)")
	tier := fs.String("tier", "", "sonnet or opus")
	effort := fs.String("effort", "medium", "reasoning effort")
	promptText := fs.String("prompt", "", "inline prompt or review brief")
	promptFile := fs.String("prompt-file", "", "read brief from file")
	attachDiff := fs.Bool("diff", false, "attach slim uncommitted Git diff from worktree")
	attachFile := fs.String("file", "", "attach a single confined relative file from worktree")
	worktree := fs.String("worktree", "", "project directory")
	outPath := fs.String("out", "", "optional path to write Caliber-A sealed markdown output")
	session := fs.String("session", "", "optional tongtou bus session ID")
	busSession := fs.String("bus-session", "", "alias for --session")
	stateDir := fs.String("state-dir", "", "optional state dir override")
	dryRun := fs.Bool("dry-run", false, "inspect resolved blade route & quota tier without calling LLM")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(bladeUsage)
	}

	cliName, channel, modelSlug, eff, installed, err := resolveBladeRoute(*mode, *via, *tier, *effort)
	if err != nil {
		return err
	}
	root := strings.TrimSpace(*worktree)
	if root == "" {
		if wd, werr := os.Getwd(); werr == nil {
			root = wd
		}
	}
	if abs, aerr := filepath.Abs(root); aerr == nil {
		root = abs
	}
	s1, s2 := strings.TrimSpace(*session), strings.TrimSpace(*busSession)
	if s1 != "" && s2 != "" && s1 != s2 {
		return errors.New("--session and --bus-session conflict")
	}
	busSID := s2
	if busSID == "" {
		busSID = s1
	}
	if busSID == "" {
		busSID = strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
	}
	plan := bladePlan{
		Mode: strings.ToLower(*mode), ViaCLI: cliName, Channel: channel,
		Model: modelSlug, Effort: eff, Worktree: root, Installed: installed, BusSession: busSID,
	}
	if *dryRun {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(plan)
		}
		fmt.Fprintf(os.Stdout, "Tongtou 4th Blade Plan: mode=%s via=%s (%s) model=%s effort=%s installed=%t worktree=%s\n",
			plan.Mode, plan.ViaCLI, plan.Channel, plan.Model, plan.Effort, plan.Installed, plan.Worktree)
		return nil
	}
	if !installed {
		return fmt.Errorf("neither 'agy' nor 'claude' CLI is installed for --via=%s", *via)
	}

	rawBrief := strings.TrimSpace(*promptText)
	if *promptFile != "" {
		loaded, rerr := readPrompt(*promptFile)
		if rerr != nil {
			return errors.New("cannot read --prompt-file")
		}
		rawBrief = strings.TrimSpace(loaded)
	}
	if rawBrief == "" && *attachDiff {
		if plan.Mode == "plan" {
			rawBrief = "请基于所附 Git Diff 变更上下文，单次成稿输出高内聚低耦合、边界清晰、可分步验证的顶层工程实施方案（含模块切分、契约边界与验证清单）。"
		} else {
			rawBrief = "请对所附 Git Diff 执行独立安全与契约终审：聚焦排查安全边界漏洞、契约漂移、竞态与异常回退隐患，无阻塞性缺陷请明确给出 VERDICT: ACCEPT 与 BLOCKERS: 0。"
		}
	}
	if rawBrief == "" {
		return errors.New("provide --prompt, --prompt-file, or --diff")
	}

	sdir, _ := resolveStateDir(*stateDir)
	cleanBrief := redact.RedactCrashText(rawBrief)
	if *attachFile != "" && root != "" {
		content, ferr := readSafeWorkspaceFile(root, sdir, *attachFile)
		if ferr != nil {
			return fmt.Errorf("cannot attach --file: %w", ferr)
		}
		cleanBrief += "\n\n[Confined File: " + *attachFile + "]\n```\n" + redact.RedactCrashText(content) + "\n```"
	}
	diffTruncated := false
	if *attachDiff {
		diffText, truncated, derr := collectBladeGitDiff(context.Background(), root, bladeMaxDiffBytes)
		if derr != nil {
			return derr
		}
		diffTruncated = truncated
		cleanBrief += "\n\n[Slim Git Diff]\n```diff\n" + diffText + "\n```"
	}

	sysPrompt := "【扩展终审专席规范 · 按需唤起 · 实事求是严禁盲从】仅基于提供的精炼上下文直击核心，避免无差别全仓扫描或重复执行耗时全量测试；对方案中的安全漏洞、过度设计或关键缺陷必须直言指出。"
	if plan.Mode == "plan" {
		sysPrompt += "\n当前任务为【正式顶层方案首稿】：请以精炼上下文单次成稿，输出高内聚低耦合、边界清晰、可分步验证的工程实施方案。"
	} else {
		sysPrompt += "\n当前任务为【独立安全与契约终审】：请直列真实缺陷（file:line + 修复建议），末尾明确给出 VERDICT: ACCEPT|CONTEST 与 BLOCKERS: <数量>。"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var outBuf strings.Builder
	err = bladeStreamRunner(ctx, cliName, seatExecSpec{
		Role: "blade", Route: "cli:" + cliName, Model: modelSlug, Effort: eff,
		System: sysPrompt, Prompt: cleanBrief, Permission: "read_only", WorkDir: root, Locale: "zh-CN",
	}, func(chunk string, reasoning bool) {
		if !reasoning {
			outBuf.WriteString(chunk)
			if !*asJSON {
				fmt.Fprint(os.Stdout, chunk)
			}
		}
	})
	if err != nil {
		return err
	}

	finalText := strings.TrimSpace(outBuf.String())
	sha16, evasions := sealCaliberASynthesis("blade", finalText)
	if evasions == nil {
		evasions = []string{}
	}
	verdict, blockers, hasBlockers := parseBladeVerdict(finalText)
	sealed := finalText != "" && len(evasions) == 0 && blockers == 0
	if plan.Mode == "audit" {
		sealed = sealed && verdict == "ACCEPT"
	} else {
		sealed = sealed && verdict != "CONTEST"
	}

	declaredPath := "/tongtou/verdict/blade.md"
	if *outPath != "" {
		absOut, outSHA, werr := writeCanonicalBladeOut(*outPath, finalText)
		if werr != nil {
			return werr
		}
		declaredPath, sha16 = absOut, outSHA
	}
	if busSID != "" {
		busPath, berr := resolveBusFile(*stateDir, busSID)
		if berr != nil {
			return fmt.Errorf("cannot publish blade result to bus: %w", berr)
		}
		kind := "critique"
		if plan.Mode == "plan" {
			kind = "proposal"
		} else if verdict == "ACCEPT" || verdict == "CONTEST" {
			kind = "vote"
		}
		env, ok := mintBusEnvelope(busSID, "review", "blade", "*", kind, "sha256_16="+sha16+" "+finalText)
		if !ok {
			return errors.New("cannot publish blade result to bus: envelope rejected by pkg/protocol validation")
		}
		bRec := busRecord{Envelope: env, SHA16: sha16, Provider: "anthropic"}
		if verdict == "ACCEPT" || verdict == "CONTEST" {
			bRec.Verdict = verdict
			if hasBlockers {
				b := blockers
				bRec.Blockers = &b
			} else if verdict == "ACCEPT" {
				zero := 0
				bRec.Blockers = &zero
			}
		}
		if _, aerr := appendBusRecord(busPath, bRec); aerr != nil {
			return fmt.Errorf("cannot publish blade result to bus: %w", aerr)
		}
	}

	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"exec_ok": true, "ok": sealed, "sealed": sealed,
			"mode": plan.Mode, "channel": channel, "model": modelSlug, "effort": eff,
			"verdict": verdict, "blockers": blockers, "evasions": evasions, "evasions_count": len(evasions),
			"diff_truncated": diffTruncated, "sha256_16": sha16, "declared_path": declaredPath,
			"output": finalText,
		})
	}
	banner := "4th Blade Unsealed/Flagged"
	if sealed {
		banner = "4th Blade Sealed"
	}
	truncNote := ""
	if diffTruncated {
		truncNote = " · diff_truncated=true"
	}
	fmt.Fprintf(os.Stdout, "\n\n── %s (%s · %s · %s) · verdict=%s blockers=%d evasions=%d%s · sha256_16: %s ──\n",
		banner, channel, modelSlug, eff, verdict, blockers, len(evasions), truncNote, sha16)
	return nil
}

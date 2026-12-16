package main

import (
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
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	bladeMaxDiffBytes          = 18000
	bladeMaxUntrackedFileBytes = 6144
	bladeUsage                 = `usage: tongtou blade [--mode audit|plan] [--via auto|agy|claude] [--tier sonnet|opus] [--effort medium|high]
                     [--prompt TEXT | --prompt-file FILE] [--diff] [--file REL_PATH] [--target-sha16 HEX16] [--task-id ID]
                     [--worktree DIR] [--out FILE] [--session|--bus-session BUS_SID] [--dry-run] [--json]`
)

var (
	bladeStreamRunner = runStreamCLI
	bladeLookPath     = exec.LookPath
	bladeVerdictRe    = regexp.MustCompile(`(?im)(?:^|[\s*` + "`" + `])verdict\s*[:=]\s*[*` + "`" + `]*(ACCEPT|CONTEST)(?:\s|$|[*` + "`" + `.,;)])`)
	bladeBlockersRe   = regexp.MustCompile(`(?im)(?:^|[\s*` + "`" + `])blockers\s*[:=]\s*[*` + "`" + `]*([+-]?[0-9]+)\b`)
)

type bladePlan struct {
	Mode          string   `json:"mode"`
	ViaCLI        string   `json:"via_cli"`
	Channel       string   `json:"channel"`
	Model         string   `json:"model"`
	Effort        string   `json:"effort"`
	Worktree      string   `json:"worktree"`
	Installed     bool     `json:"installed"`
	BusSession    string   `json:"bus_session,omitempty"`
	TargetSHA16   string   `json:"target_sha16,omitempty"`
	Coverage      string   `json:"coverage"`
	IncludedFiles []string `json:"included_files"`
	OmittedFiles  []string `json:"omitted_files"`
	DiffTruncated bool     `json:"diff_truncated"`
}

type bladeDiffMaterial struct {
	Text, Coverage              string
	IncludedFiles, OmittedFiles []string
	DiffTruncated               bool
}

func normalizeBladeMode(raw string) (string, error) {
	if m := strings.ToLower(strings.TrimSpace(raw)); m == "" {
		return "audit", nil
	} else if m == "audit" || m == "plan" {
		return m, nil
	}
	return "", errors.New("--mode must be audit or plan")
}

func resolveBladeRoute(mode, via, tier, effort string) (cliName, channel, modelSlug, eff string, installed bool, err error) {
	if mode, err = normalizeBladeMode(mode); err != nil {
		return
	}
	if tier = strings.ToLower(strings.TrimSpace(tier)); tier == "" {
		tier = map[string]string{"plan": "opus", "audit": "sonnet"}[mode]
	}
	if tier != "sonnet" && tier != "opus" {
		return "", "", "", "", false, errors.New("--tier must be sonnet or opus")
	}
	if eff = strings.ToLower(strings.TrimSpace(effort)); eff == "" {
		eff = "medium"
	}
	if validEffort(eff) == "" {
		return "", "", "", "", false, errors.New("--effort must be low, medium, high, xhigh, or max")
	}
	if via = strings.ToLower(strings.TrimSpace(via)); via == "" {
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
			cliName = "agy"
		}
	case "agy":
		cliName, installed = "agy", agyErr == nil
	case "claude":
		cliName, installed = "claude", claudeErr == nil
	default:
		return "", "", "", "", false, errors.New("--via must be auto, agy, or claude")
	}
	channel, modelSlug = "standalone_claude_cli", tier
	if cliName == "agy" {
		channel, modelSlug = "agy_builtin_claude", map[string]string{"opus": "claude-opus-5-5", "sonnet": "claude-sonnet-5-5"}[tier]
	}
	return
}

func truncateBladeUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", len(s) > 0
	}
	if len(s) <= maxBytes {
		return s, false
	}
	cut := 0
	for i, r := range s {
		if sz := utf8.RuneLen(r); i+sz > maxBytes {
			break
		} else {
			cut = i + sz
		}
	}
	return s[:cut], true
}

func readBladeUntrackedText(workDir, stateDir, rel string, maxBytes int) (string, string) {
	content, err := readSafeWorkspaceFile(workDir, stateDir, rel)
	if err != nil {
		switch msg := strings.ToLower(err.Error()); {
		case strings.Contains(msg, "binary"):
			return "", "binary"
		case strings.Contains(msg, "limit") || strings.Contains(msg, "large"):
			return "", "oversized"
		case strings.Contains(msg, "forbidden") || strings.Contains(msg, "escapes"):
			return "", "sensitive"
		default:
			return "", "omitted"
		}
	}
	if len(content) > maxBytes {
		return "", "oversized"
	}
	return redact.RedactCrashText(content), ""
}

func collectBladeGitDiff(ctx context.Context, dir, stateDir string, maxBytes int) (bladeDiffMaterial, error) {
	if strings.TrimSpace(dir) == "" {
		return bladeDiffMaterial{}, errors.New("no staged, unstaged, or untracked changes found for --diff: empty worktree")
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(tctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}
	if inside, err := runGit("rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(inside) != "true" {
		return bladeDiffMaterial{}, errors.New("no staged, unstaged, or untracked changes found for --diff: worktree is not a git repository")
	}
	staged, err := runGit("diff", "--cached", "--no-color")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to inspect staged git diff: %w", err)
	}
	unstaged, err := runGit("diff", "--no-color")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to inspect unstaged git diff: %w", err)
	}
	statusOut, err := runGit("status", "--porcelain=v1", "-uall", "-z")
	if err != nil {
		return bladeDiffMaterial{}, fmt.Errorf("failed to inspect git status: %w", err)
	}
	var untracked []string
	for _, entry := range strings.Split(statusOut, "\x00") {
		if strings.HasPrefix(entry, "?? ") && len(entry) > 3 {
			untracked = append(untracked, entry[3:])
		}
	}
	if strings.TrimSpace(staged) == "" && strings.TrimSpace(unstaged) == "" && len(untracked) == 0 {
		return bladeDiffMaterial{}, errors.New("no staged, unstaged, or untracked changes found for --diff")
	}
	includedSet, omittedSet := map[string]bool{}, map[string]bool{}
	for _, args := range [][]string{{"diff", "--cached", "--numstat"}, {"diff", "--numstat"}} {
		ns, _ := runGit(args...)
		for _, line := range strings.Split(ns, "\n") {
			if p := strings.SplitN(line, "\t", 3); len(p) == 3 && strings.TrimSpace(p[2]) != "" {
				if p[0] == "-" && p[1] == "-" {
					omittedSet[strings.TrimSpace(p[2])+" (binary)"] = true
				} else {
					includedSet[strings.TrimSpace(p[2])] = true
				}
			}
		}
	}
	var b strings.Builder
	for _, sec := range [][2]string{{"# Staged changes (git diff --cached)", staged}, {"# Unstaged changes (git diff)", unstaged}} {
		if strings.TrimSpace(sec[1]) != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(sec[0] + "\n" + strings.TrimRight(redact.RedactCrashText(sec[1]), "\n") + "\n")
		}
	}
	if len(untracked) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("# Untracked files\n")
		for _, rel := range untracked {
			if text, reason := readBladeUntrackedText(dir, stateDir, rel, bladeMaxUntrackedFileBytes); reason != "" {
				omittedSet[rel+" ("+reason+")"] = true
				fmt.Fprintf(&b, "?? %s [omitted: %s]\n", rel, reason)
			} else {
				includedSet[rel] = true
				fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n%s\n", rel, strings.TrimRight(text, "\n"))
			}
		}
	}
	trimmed, truncated := truncateBladeUTF8(strings.TrimRight(b.String(), "\n"), maxBytes)
	if truncated {
		trimmed += fmt.Sprintf("\n... [slim diff truncated at %d bytes; truncated=true]", maxBytes)
	}
	keys := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	mat := bladeDiffMaterial{Text: trimmed, Coverage: "full", IncludedFiles: keys(includedSet), OmittedFiles: keys(omittedSet), DiffTruncated: truncated}
	if mat.DiffTruncated || len(mat.OmittedFiles) > 0 {
		mat.Coverage = "partial"
	}
	return mat, nil
}

func parseBladeVerdict(output string) (verdict string, blockers int, hasBlockers bool) {
	vMatches, bMatches := bladeVerdictRe.FindAllStringSubmatch(output, -1), bladeBlockersRe.FindAllStringSubmatch(output, -1)
	verdict = "UNPARSED"
	if len(vMatches) == 1 {
		verdict = strings.ToUpper(vMatches[0][1])
	} else if len(vMatches) > 1 {
		verdict = "CONFLICTING"
	}
	if len(bMatches) == 0 {
		return verdict, 0, false
	}
	if len(bMatches) > 1 {
		return "CONFLICTING", 0, false
	}
	if n, err := strconv.Atoi(bMatches[0][1]); err == nil && n >= 0 {
		return verdict, n, true
	}
	return "UNPARSED", 0, false
}

func sanitizeBladeBodyForSeal(raw string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n"), "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "path:") || strings.HasPrefix(ln, "path=") ||
			strings.HasPrefix(ln, "sha256_16:") || strings.HasPrefix(ln, "sha256_16=") {
			lines[i] = " " + ln
		}
	}
	return strings.Join(lines, "\n")
}

func writeCanonicalBladeOut(outPath, finalText string) (absOut, sha16 string, err error) {
	if absOut, err = packAbsolute(outPath); err != nil {
		return "", "", errors.New("invalid --out path")
	}
	canonical, res, serr := seal.SealBytes([]byte(sanitizeBladeBodyForSeal(finalText)), absOut)
	if serr != nil {
		return "", "", fmt.Errorf("cannot seal --out file: %w", serr)
	}
	if _, verr := seal.VerifyCanonicalBytes(canonical, absOut); verr != nil {
		return "", "", fmt.Errorf("canonical verification failed for --out file: %w", verr)
	}
	if werr := writeAtomicFile(absOut, canonical); werr != nil {
		return "", "", fmt.Errorf("cannot write --out file: %w", werr)
	}
	if verified, verr := seal.VerifyFileTwice(absOut, filepath.Dir(absOut)); verr != nil || verified.SHA256_16 != res.SHA256_16 {
		return "", "", fmt.Errorf("post-write double verification failed for --out file: %w", verr)
	}
	return absOut, res.SHA256_16, nil
}

func publishBladeToBus(stateDir, busSID, taskID, mode, targetSHA16, artifactSHA16, verdict string, blockers int, hasBlockers, coverageFull bool, evasions []string, finalText string) (string, error) {
	busPath, err := resolveBusFile(stateDir, busSID)
	if err != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", err)
	}
	bRec := busRecord{TaskID: taskID, SHA16: artifactSHA16, Provider: "anthropic"}
	prefix, kind := "artifact_sha256_16="+artifactSHA16+" ", "critique"
	if mode == "plan" {
		kind = "proposal"
	} else if targetSHA16 != "" && coverageFull && verdict == "ACCEPT" && hasBlockers && blockers == 0 && len(evasions) == 0 {
		zero := 0
		kind, bRec.Verdict, bRec.Blockers, bRec.SHA16 = "vote", "ACCEPT", &zero, targetSHA16
		prefix = fmt.Sprintf("sha256_16=%s artifact_sha256_16=%s ", targetSHA16, artifactSHA16)
	} else if targetSHA16 != "" && verdict == "CONTEST" {
		kind, bRec.Verdict, bRec.SHA16 = "vote", "CONTEST", targetSHA16
		if hasBlockers {
			b := blockers
			bRec.Blockers = &b
		}
		prefix = fmt.Sprintf("sha256_16=%s artifact_sha256_16=%s ", targetSHA16, artifactSHA16)
	}
	env, ok := mintBusEnvelope(busSID, "review", "blade", "*", kind, prefix+finalText)
	if !ok {
		return "", errors.New("cannot publish blade result to bus: envelope rejected by pkg/protocol validation")
	}
	bRec.Envelope = env
	if _, err := appendBusRecord(busPath, bRec); err != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", err)
	}
	return kind, nil
}

func runBlade(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, bladeUsage)
		return nil
	}
	fs := flag.NewFlagSet("blade", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mode, via := fs.String("mode", "audit", ""), fs.String("via", "auto", "")
	tier, effort := fs.String("tier", "", ""), fs.String("effort", "medium", "")
	promptText, promptFile := fs.String("prompt", "", ""), fs.String("prompt-file", "", "")
	attachDiff, attachFile := fs.Bool("diff", false, ""), fs.String("file", "", "")
	targetSHA16Flag, taskIDFlag := fs.String("target-sha16", "", ""), fs.String("task-id", "", "")
	worktree, outPath := fs.String("worktree", "", ""), fs.String("out", "", "")
	session, busSession := fs.String("session", "", ""), fs.String("bus-session", "", "")
	stateDir, dryRun, asJSON := fs.String("state-dir", "", ""), fs.Bool("dry-run", false, ""), fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(bladeUsage)
	}

	normMode, err := normalizeBladeMode(*mode)
	if err != nil {
		return err
	}
	targetSHA16, err := normalizeBusSHA16(*targetSHA16Flag)
	if err != nil {
		return err
	}
	cliName, channel, modelSlug, eff, installed, err := resolveBladeRoute(normMode, *via, *tier, *effort)
	if err != nil {
		return err
	}
	root := strings.TrimSpace(*worktree)
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, aerr := filepath.Abs(root); aerr == nil {
		root = abs
	}
	s1, s2 := strings.TrimSpace(*session), strings.TrimSpace(*busSession)
	if s1 != "" && s2 != "" && s1 != s2 {
		return errors.New("--session and --bus-session conflict")
	}
	busSID := strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
	if s1 != "" {
		busSID = s1
	}
	if s2 != "" {
		busSID = s2
	}

	sdir, _ := resolveStateDir(*stateDir)
	coverage, includedFiles, omittedFiles, diffTruncated := "full", []string{}, []string{}, false
	attachedFileText, diffText := "", ""
	if *attachFile != "" && root != "" {
		content, ferr := readSafeWorkspaceFile(root, sdir, *attachFile)
		if ferr != nil {
			return fmt.Errorf("cannot attach --file: %w", ferr)
		}
		attachedFileText = redact.RedactCrashText(content)
		includedFiles = append(includedFiles, *attachFile)
	}
	if *attachDiff {
		mat, derr := collectBladeGitDiff(context.Background(), root, sdir, bladeMaxDiffBytes)
		if derr != nil {
			return derr
		}
		diffText, coverage, diffTruncated, omittedFiles = mat.Text, mat.Coverage, mat.DiffTruncated, mat.OmittedFiles
		includedFiles = append(includedFiles, mat.IncludedFiles...)
	}

	plan := bladePlan{
		Mode: normMode, ViaCLI: cliName, Channel: channel, Model: modelSlug, Effort: eff,
		Worktree: root, Installed: installed, BusSession: busSID, TargetSHA16: targetSHA16,
		Coverage: coverage, IncludedFiles: includedFiles, OmittedFiles: omittedFiles, DiffTruncated: diffTruncated,
	}
	if *dryRun {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(plan)
		}
		fmt.Fprintf(os.Stdout, "Tongtou 4th Blade Plan: mode=%s via=%s (%s) model=%s effort=%s installed=%t coverage=%s diff_truncated=%t included=%d omitted=%d worktree=%s\n",
			plan.Mode, plan.ViaCLI, plan.Channel, plan.Model, plan.Effort, plan.Installed, plan.Coverage, plan.DiffTruncated, len(plan.IncludedFiles), len(plan.OmittedFiles), plan.Worktree)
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
		rawBrief = "请对所附 Git Diff 执行独立安全与契约终审：聚焦排查安全边界漏洞、契约漂移、竞态与异常回退隐患，无阻塞性缺陷请明确给出 VERDICT: ACCEPT 与 BLOCKERS: 0。"
		if plan.Mode == "plan" {
			rawBrief = "请基于所附 Git Diff 变更上下文，单次成稿输出高内聚低耦合、边界清晰、可分步验证的顶层工程实施方案（含模块切分、契约边界与验证清单）。"
		}
	}
	if rawBrief == "" {
		return errors.New("provide --prompt, --prompt-file, or --diff")
	}
	cleanBrief := redact.RedactCrashText(rawBrief)
	if attachedFileText != "" {
		cleanBrief += "\n\n[Confined File: " + *attachFile + "]\n```\n" + attachedFileText + "\n```"
	}
	if diffText != "" {
		cleanBrief += "\n\n[Slim Git Diff]\n```diff\n" + diffText + "\n```"
	}
	sysPrompt := "【扩展终审专席规范 · 按需唤起 · 实事求是严禁盲从】仅基于提供的精炼上下文直击核心，避免无差别全仓扫描或重复执行耗时全量测试；对方案中的安全漏洞、过度设计或关键缺陷必须直言指出。\n" +
		map[string]string{
			"plan":  "当前任务为【正式顶层方案首稿】：请以精炼上下文单次成稿，输出高内聚低耦合、边界清晰、可分步验证的工程实施方案。",
			"audit": "当前任务为【独立安全与契约终审】：请直列真实缺陷（file:line + 修复建议），末尾明确给出 VERDICT: ACCEPT|CONTEST 与 BLOCKERS: <数量>。",
		}[plan.Mode]

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var outBuf strings.Builder
	if err = bladeStreamRunner(ctx, cliName, seatExecSpec{
		Role: "blade", Route: "cli:" + cliName, Model: modelSlug, Effort: eff,
		System: sysPrompt, Prompt: cleanBrief, Permission: "read_only", WorkDir: root, Locale: "zh-CN",
	}, func(chunk string, reasoning bool) {
		if !reasoning {
			outBuf.WriteString(chunk)
			if !*asJSON {
				fmt.Fprint(os.Stdout, chunk)
			}
		}
	}); err != nil {
		return err
	}
	finalText := strings.TrimSpace(outBuf.String())
	artifactSHA16, evasions := sealCaliberASynthesis("blade", finalText)
	if evasions == nil {
		evasions = []string{}
	}
	verdict, blockers, hasBlockers := parseBladeVerdict(finalText)
	coverageFull := coverage == "full" && !diffTruncated && len(omittedFiles) == 0
	sealed := finalText != "" && len(evasions) == 0 && coverageFull &&
		((plan.Mode == "audit" && verdict == "ACCEPT" && hasBlockers && blockers == 0) ||
			(plan.Mode == "plan" && verdict != "CONTEST" && verdict != "CONFLICTING"))
	declaredPath := "/tongtou/verdict/blade.md"
	if *outPath != "" {
		if declaredPath, artifactSHA16, err = writeCanonicalBladeOut(*outPath, finalText); err != nil {
			return err
		}
	}
	publishedKind := ""
	if busSID != "" {
		if publishedKind, err = publishBladeToBus(*stateDir, busSID, strings.TrimSpace(*taskIDFlag), plan.Mode, targetSHA16, artifactSHA16, verdict, blockers, hasBlockers, coverageFull, evasions, finalText); err != nil {
			return err
		}
	}

	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"exec_ok": true, "ok": sealed, "sealed": sealed, "mode": plan.Mode, "channel": channel, "model": modelSlug, "effort": eff,
			"verdict": verdict, "blockers": blockers, "has_blockers": hasBlockers, "evasions": evasions, "evasions_count": len(evasions),
			"coverage": coverage, "included_files": includedFiles, "omitted_files": omittedFiles, "diff_truncated": diffTruncated,
			"sha256_16": artifactSHA16, "artifact_sha256_16": artifactSHA16, "target_sha16": targetSHA16,
			"declared_path": declaredPath, "bus_kind": publishedKind, "output": finalText,
		})
	}
	banner, covNote := map[bool]string{true: "4th Blade Sealed", false: "4th Blade Unsealed/Flagged"}[sealed], ""
	if !coverageFull {
		covNote = fmt.Sprintf(" · coverage=%s diff_truncated=%t omitted=%d", coverage, diffTruncated, len(omittedFiles))
	}
	fmt.Fprintf(os.Stdout, "\n\n── %s (%s · %s · %s) · verdict=%s blockers=%d evasions=%d%s · sha256_16: %s ──\n",
		banner, channel, modelSlug, eff, verdict, blockers, len(evasions), covNote, artifactSHA16)
	return nil
}

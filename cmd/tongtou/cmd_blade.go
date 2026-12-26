package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	bladeMaxDiffBytes          = 18000
	bladeMaxUntrackedFileBytes = 6144
	bladeUsage                 = `usage: tongtou blade [--mode audit|plan] --via agy|claude [--tier sonnet|opus] [--effort low|medium|high|xhigh|max]
                     [--prompt TEXT | --prompt-file FILE] [--diff] [--file REL_PATH] [--target-file FILE] [--target-sha16 HEX16] [--task-id ID]
                     [--worktree DIR] [--out FILE] [--session|--bus-session BUS_SID] [--dry-run] [--json]`
)

var (
	bladeStreamRunner = runStreamCLI
	bladeLookPath     = func(name string) (string, error) {
		cli, err := adapter.ResolveCLI(name)
		return cli.Path, err
	}
	bladeAGYSubProbe    = probeAGYStatus
	bladeClaudeSubProbe = probeClaudeStatus
)

type bladePlan struct {
	effortReceipt
	Mode               string   `json:"mode"`
	Route              string   `json:"route,omitempty"`
	ViaCLI             string   `json:"via_cli"`
	Channel            string   `json:"channel"`
	SubscriptionStatus string   `json:"subscription_status,omitempty"`
	Model              string   `json:"model"`
	Effort             string   `json:"effort"`
	Worktree           string   `json:"worktree"`
	Installed          bool     `json:"installed"`
	BusSession         string   `json:"bus_session,omitempty"`
	TargetFile         string   `json:"target_file,omitempty"`
	TargetSHA16        string   `json:"target_sha16,omitempty"`
	TargetVisibleSHA16 string   `json:"target_visible_sha16,omitempty"`
	TargetBound        bool     `json:"target_bound"`
	TargetRedacted     bool     `json:"target_redacted,omitempty"`
	Coverage           string   `json:"coverage"`
	IncludedFiles      []string `json:"included_files"`
	OmittedFiles       []string `json:"omitted_files"`
	DiffTruncated      bool     `json:"diff_truncated"`
}

func normalizeBladeMode(raw string) (string, error) {
	if m := strings.ToLower(strings.TrimSpace(raw)); m == "" {
		return "audit", nil
	} else if m == "audit" || m == "plan" {
		return m, nil
	}
	return "", errors.New("--mode must be audit or plan")
}

func bladeRouteForChannel(channel, cliName string) string {
	if channel == "agy_builtin_claude" {
		return "cli:agy-claude"
	}
	return "cli:" + cliName
}

func resolveBladeRoute(mode, via, tier, effort string, roots ...string) (cliName, channel, modelSlug, eff, subStatus string, installed bool, err error) {
	if mode, err = normalizeBladeMode(mode); err != nil {
		return
	}
	if tier = strings.ToLower(strings.TrimSpace(tier)); tier == "" {
		tier = map[string]string{"plan": "opus", "audit": "sonnet"}[mode]
	}
	if tier != "sonnet" && tier != "opus" {
		return "", "", "", "", "", false, errors.New("--tier must be sonnet or opus")
	}
	if eff = strings.ToLower(strings.TrimSpace(effort)); eff == "" {
		eff = "medium"
	}
	if validEffort(eff) == "" {
		return "", "", "", "", "", false, errors.New("--effort must be low, medium, high, xhigh, or max")
	}
	via = strings.ToLower(strings.TrimSpace(via))
	if via == "" || via == "auto" {
		return "", "", "", "", "", false, evidenceGapErr("blade --via must be agy or claude")
	}
	_, agyErr := bladeLookPath("agy")
	_, claudeErr := bladeLookPath("claude")
	root := ""
	if len(roots) > 0 {
		root = roots[0]
	}
	switch via {
	case "agy":
		cliName, installed = "agy", agyErr == nil
		if !installed {
			subStatus = "unverified"
		}
	case "claude":
		cliName, installed, subStatus = "claude", claudeErr == nil, "unverified"
		if installed {
			subStatus = claudeLocalBlock(root)
		}
	default:
		return "", "", "", "", "", false, errors.New("--via must be agy or claude")
	}
	channel, modelSlug = "standalone_claude_cli", tier
	if cliName == "agy" {
		channel, modelSlug = "agy_builtin_claude", map[string]string{"opus": agyDefaultOpusModel, "sonnet": agyDefaultSonnetModel}[tier]
	}
	return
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

func bladeSystemPrompt(mode, locale string) string {
	if locale != "zh-CN" {
		task := "Task [Independent Security & Contract Final Audit]: list real defects directly (file:line + fix) and end with VERDICT: ACCEPT|CONTEST and BLOCKERS: <count>."
		if mode == "plan" {
			task = "Task [Top-Level Engineering Plan First Draft]: produce a modular, boundary-clear, step-verifiable implementation plan in a single pass from the provided context."
		}
		return "[Extension Final Audit Specialist · On-Demand · Candid Evidence Only] Focus on the provided slim context without redundant full-repo scans or full test reruns; call out security flaws, over-engineering, or critical defects candidly.\n" +
			singlePassReviewRuleEN + "\n" + task
	}
	task := "当前任务为【独立安全与契约终审】：请直列真实缺陷（file:line + 修复建议），末尾明确给出 VERDICT: ACCEPT|CONTEST 与 BLOCKERS: <数量>。"
	if mode == "plan" {
		task = "当前任务为【正式顶层方案首稿】：请以精炼上下文单次成稿，输出高内聚低耦合、边界清晰、可分步验证的工程实施方案。"
	}
	return "【扩展终审专席规范 · 按需唤起 · 实事求是严禁盲从】仅基于提供的精炼上下文直击核心，避免无差别全仓扫描或重复执行耗时全量测试；对方案中的安全漏洞、过度设计或关键缺陷必须直言指出。\n" +
		singlePassReviewRuleZH + "\n" + task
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
	targetFileFlag, targetSHA16Flag, taskIDFlag := fs.String("target-file", "", ""), fs.String("target-sha16", "", ""), fs.String("task-id", "", "")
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
	cliName, channel, modelSlug, eff, subStatus, installed, err := resolveBladeRoute(normMode, *via, *tier, *effort, strings.TrimSpace(*worktree))
	if err != nil {
		return err
	}
	execRoute := bladeRouteForChannel(channel, cliName)
	root := strings.TrimSpace(*worktree)
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, aerr := filepath.Abs(root); aerr == nil {
		root = abs
	}
	if *dryRun && installed && subStatus != "unapproved_relay" {
		if cliName == "agy" {
			subStatus = refreshAGYStatus(context.Background(), root, resolveAGYModelSlug(modelSlug, eff))
		} else if cliName == "claude" {
			subStatus = refreshClaudeStatus(context.Background(), root)
		}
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

	rawPromptInput := *promptText
	if *promptFile != "" {
		loaded, rerr := readPrompt(*promptFile)
		if rerr != nil {
			return errors.New("cannot read --prompt-file")
		}
		rawPromptInput = loaded
	}
	hasPromptInput := strings.TrimSpace(rawPromptInput) != ""
	visiblePromptInput := ""
	if hasPromptInput {
		visiblePromptInput = redact.RedactCrashText(rawPromptInput)
	}

	sdir, stateErr := resolveStateDir(*stateDir)
	if stateErr != nil && *stateDir != "" {
		return stateErr
	}
	coverage, includedFiles, omittedFiles, diffTruncated := "full", []string{}, []string{}, false
	attachedFileRaw, attachedFileText, diffText := "", "", ""
	if *attachFile != "" && root != "" {
		content, ferr := readRawWorkspaceFile(root, sdir, *attachFile, 48<<10)
		if ferr != nil {
			return fmt.Errorf("cannot attach --file: %w", ferr)
		}
		attachedFileRaw = content
		attachedFileText = redact.RedactCrashText(content)
		includedFiles = append(includedFiles, *attachFile)
	}
	binding, err := resolveBladeTargetBinding(*targetFileFlag, targetSHA16, attachedFileRaw, attachedFileText, rawPromptInput, visiblePromptInput)
	if err != nil {
		return err
	}
	targetSHA16 = binding.TargetSHA16
	targetVisibleSHA16 := binding.VisibleSHA16
	targetSynthesisText := binding.SynthesisText
	targetBound := binding.Bound
	targetRedactedAltered := binding.RedactedAltered
	if *attachDiff {
		mat, derr := collectBladeGitDiff(context.Background(), root, sdir, bladeMaxDiffBytes)
		if derr != nil {
			return derr
		}
		diffText, coverage, diffTruncated, omittedFiles = mat.Text, mat.Coverage, mat.DiffTruncated, mat.OmittedFiles
		includedFiles = append(includedFiles, mat.IncludedFiles...)
	}

	strength := streamEffort(execRoute, modelSlug, eff)
	eff = strength.EffectiveEffort
	plan := bladePlan{
		effortReceipt: strength,
		Mode:          normMode, Route: execRoute, ViaCLI: cliName, Channel: channel, SubscriptionStatus: subStatus,
		Model: modelSlug, Effort: eff, Worktree: root, Installed: installed, BusSession: busSID,
		TargetFile: strings.TrimSpace(*targetFileFlag), TargetSHA16: targetSHA16, TargetVisibleSHA16: targetVisibleSHA16,
		TargetBound: targetBound, TargetRedacted: targetRedactedAltered, Coverage: coverage,
		IncludedFiles: includedFiles, OmittedFiles: omittedFiles, DiffTruncated: diffTruncated,
	}
	if *dryRun {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(plan)
		}
		fmt.Fprintf(os.Stdout, "Tongtou 4th Blade Plan: mode=%s route=%s via=%s (%s, sub=%s) model=%s requested_effort=%s effective_effort=%s installed=%t coverage=%s diff_truncated=%t included=%d omitted=%d worktree=%s\n",
			plan.Mode, plan.Route, plan.ViaCLI, plan.Channel, plan.SubscriptionStatus, plan.Model, plan.RequestedEffort, plan.Effort, plan.Installed, plan.Coverage, plan.DiffTruncated, len(plan.IncludedFiles), len(plan.OmittedFiles), plan.Worktree)
		return nil
	}
	if !installed {
		return evidenceGapErr(cliName + " CLI not installed")
	}
	if subStatus != "" {
		if err := requireSubscription(cliName, subStatus); err != nil {
			return err
		}
	}
	cleanBrief := visiblePromptInput
	if !hasPromptInput && (*attachDiff || targetBound || targetRedactedAltered) {
		defaultBrief := "请对所附材料与目标综合稿执行独立安全与契约终审：聚焦排查安全边界漏洞、契约漂移、竞态与异常回退隐患，无阻塞性缺陷请明确给出 VERDICT: ACCEPT 与 BLOCKERS: 0。"
		if plan.Mode == "plan" {
			defaultBrief = "请基于所附变更上下文，单次成稿输出高内聚低耦合、边界清晰、可分步验证的顶层工程实施方案（含模块切分、契约边界与验证清单）。"
		}
		cleanBrief = redact.RedactCrashText(defaultBrief)
	}
	if strings.TrimSpace(cleanBrief) == "" {
		return errors.New("provide --prompt, --prompt-file, --target-file, or --diff")
	}
	if targetSynthesisText != "" {
		if targetRedactedAltered {
			cleanBrief += "\n\n[Target Synthesis (redacted_sha256_16=" + targetVisibleSHA16 + ", altered_from=" + targetSHA16 + "; advisory only)]\n" + targetSynthesisText
		} else {
			cleanBrief += "\n\n[Target Synthesis (sha256_16=" + targetSHA16 + ")]\n" + targetSynthesisText
		}
	}
	if attachedFileText != "" {
		cleanBrief += "\n\n[Confined File: " + *attachFile + "]\n```\n" + attachedFileText + "\n```"
	}
	if diffText != "" {
		cleanBrief += "\n\n[Slim Git Diff]\n```diff\n" + diffText + "\n```"
	}
	// Single-source-of-truth invariant: verify the exact embedded target body inside the
	// final model prompt still matches targetSHA16; any mismatch downgrades to unsealed critique.
	if targetSHA16 != "" {
		recomputedCaliber, _, serr := sealCaliberASynthesis("bus-verdict", binding.EmbeddedBody)
		recomputedVisSHA := wholeFileSHA16(binding.EmbeddedBody)
		if serr != nil || recomputedCaliber == "" || recomputedVisSHA == "" {
			targetBound = false
			targetRedactedAltered = true
			recomputedVisSHA = ""
		}
		targetVisibleSHA16 = recomputedVisSHA
		if binding.EmbeddedBody == "" || !strings.Contains(cleanBrief, binding.EmbeddedBody) || recomputedVisSHA != targetSHA16 {
			targetBound = false
			targetRedactedAltered = true
		}
	}
	sysPrompt := bladeSystemPrompt(plan.Mode, "zh-CN")

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var outBuf strings.Builder
	ctx = b02Context(ctx, "blade", busSID, strings.TrimSpace(*taskIDFlag))
	if err = bladeStreamRunner(ctx, cliName, seatExecSpec{
		stateDir: sdir,
		Role:     "blade", Route: execRoute, Model: modelSlug, Effort: eff,
		System: sysPrompt, Prompt: cleanBrief, Permission: "read_only", WorkDir: root, Locale: "zh-CN",
		OnSubscriptionVerified: func(st string) { subStatus = st },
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
	finalText := outBuf.String()
	artifactSHA16, evasions, serr := sealCaliberASynthesis("blade", finalText)
	if serr != nil || artifactSHA16 == "" {
		return evidenceGapErr("caliber seal failed")
	}
	if evasions == nil {
		evasions = []string{}
	}
	verdict, blockers, hasBlockers := parseBladeVerdict(finalText)
	coverageFull := coverage == "full" && !diffTruncated && len(omittedFiles) == 0
	sealed := strings.TrimSpace(finalText) != "" && len(evasions) == 0 && coverageFull && !targetRedactedAltered &&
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
		if publishedKind, err = publishBladeToBus(*stateDir, busSID, strings.TrimSpace(*taskIDFlag), plan.Mode, cliName, channel, modelSlug, targetSHA16, artifactSHA16, verdict, blockers, hasBlockers, coverageFull, targetBound, targetRedactedAltered, evasions, finalText, plan.effortReceipt); err != nil {
			return err
		}
	}

	if *asJSON {
		advisoryNote := ""
		if targetRedactedAltered {
			advisoryNote = "target content changed under redaction; downgraded to advisory critique"
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"exec_ok": true, "ok": sealed, "sealed": sealed, "mode": plan.Mode, "route": execRoute, "channel": channel, "subscription_status": subStatus, "model": modelSlug, "effort": eff,
			"requested_effort": strength.RequestedEffort, "effective_effort": eff, "effort_note": strength.EffortNote,
			"verdict": verdict, "blockers": blockers, "has_blockers": hasBlockers, "evasions": evasions, "evasions_count": len(evasions),
			"coverage": coverage, "included_files": includedFiles, "omitted_files": omittedFiles, "diff_truncated": diffTruncated,
			"sha256_16": artifactSHA16, "artifact_sha256_16": artifactSHA16, "target_sha16": targetSHA16, "target_visible_sha16": targetVisibleSHA16,
			"target_file": plan.TargetFile, "target_bound": targetBound, "target_redacted": targetRedactedAltered, "advisory_note": advisoryNote,
			"declared_path": declaredPath, "bus_kind": publishedKind, "output": finalText,
		})
	}
	banner, covNote := map[bool]string{true: "4th Blade Sealed", false: "4th Blade Unsealed/Flagged"}[sealed], ""
	if !coverageFull {
		covNote = fmt.Sprintf(" · coverage=%s diff_truncated=%t omitted=%d", coverage, diffTruncated, len(omittedFiles))
	}
	fmt.Fprintf(os.Stdout, "\n\n── %s (%s · %s · requested_effort=%s effective_effort=%s) · verdict=%s blockers=%d evasions=%d%s · sha256_16: %s ──\n",
		banner, channel, modelSlug, strength.RequestedEffort, eff, verdict, blockers, len(evasions), covNote, artifactSHA16)
	return nil
}

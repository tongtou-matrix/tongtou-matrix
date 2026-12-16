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
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	bladeMaxDiffBytes          = 18000
	bladeMaxUntrackedFileBytes = 6144
	bladeUsage                 = `usage: tongtou blade [--mode audit|plan] [--via auto|agy|claude] [--tier sonnet|opus] [--effort medium|high]
                     [--prompt TEXT | --prompt-file FILE] [--diff] [--file REL_PATH] [--target-file FILE] [--target-sha16 HEX16] [--task-id ID]
                     [--worktree DIR] [--out FILE] [--session|--bus-session BUS_SID] [--dry-run] [--json]`
)

var (
	bladeStreamRunner = runStreamCLI
	bladeLookPath     = exec.LookPath
)

type bladePlan struct {
	Mode               string   `json:"mode"`
	ViaCLI             string   `json:"via_cli"`
	Channel            string   `json:"channel"`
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

type bladeSeatReceipt struct {
	Session    string    `json:"session"`
	Role       string    `json:"role"`
	CLI        string    `json:"cli"`
	Provider   string    `json:"provider"`
	Via        string    `json:"via"`
	Model      string    `json:"model"`
	TaskID     string    `json:"task_id,omitempty"`
	TaskIDs    []string  `json:"task_ids,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

func saveBladeSeatReceipt(stateDirOverride string, rec bladeSeatReceipt) error {
	if !validTrioSessionRe.MatchString(rec.Session) || strings.TrimSpace(rec.Provider) == "" {
		return errors.New("invalid blade seat receipt metadata")
	}
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return err
	}
	trioDir := filepath.Join(sdir, "trio")
	if err := os.MkdirAll(trioDir, 0o700); err != nil {
		return err
	}
	unlock, err := acquireFileLock(filepath.Join(trioDir, rec.Session+"-blade.lock"), 5*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	receiptPath := filepath.Join(trioDir, rec.Session+"-blade.json")
	rec.Role = "blade"
	rec.Provider = strings.ToLower(strings.TrimSpace(rec.Provider))
	rec.TaskID = strings.TrimSpace(rec.TaskID)
	var taskIDs []string
	if prev, perr := loadBladeSeatReceipt(stateDirOverride, rec.Session); perr == nil && strings.EqualFold(prev.Provider, rec.Provider) {
		for _, id := range append([]string{prev.TaskID}, prev.TaskIDs...) {
			if t := strings.TrimSpace(id); t != "" && !slices.Contains(taskIDs, t) {
				taskIDs = append(taskIDs, t)
			}
		}
	}
	if rec.TaskID != "" && !slices.Contains(taskIDs, rec.TaskID) {
		taskIDs = append(taskIDs, rec.TaskID)
	}
	rec.TaskIDs = taskIDs
	rec.RecordedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(receiptPath, append(raw, '\n'))
}

func loadBladeSeatReceipt(stateDirOverride, session string) (bladeSeatReceipt, error) {
	if !validTrioSessionRe.MatchString(session) {
		return bladeSeatReceipt{}, errors.New("invalid blade session ID")
	}
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return bladeSeatReceipt{}, err
	}
	raw, err := os.ReadFile(filepath.Join(sdir, "trio", session+"-blade.json"))
	if err != nil {
		return bladeSeatReceipt{}, err
	}
	var rec bladeSeatReceipt
	if err := json.Unmarshal(raw, &rec); err != nil {
		return bladeSeatReceipt{}, err
	}
	if rec.Session != session || !strings.EqualFold(strings.TrimSpace(rec.Role), "blade") || strings.TrimSpace(rec.Provider) == "" {
		return bladeSeatReceipt{}, errors.New("invalid blade seat receipt")
	}
	return rec, nil
}

func bladeReceiptMatchesTask(rec bladeSeatReceipt, taskID string) bool {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return true
	}
	return strings.TrimSpace(rec.TaskID) == tid || slices.Contains(rec.TaskIDs, tid)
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

func resolveBladeTargetBinding(targetFilePath, targetSHA16, attachedFileRaw, attachedFileVisible, promptRaw string) (boundSHA16, visibleSHA16, synthesisText string, bound, redactedAltered bool, err error) {
	if strings.TrimSpace(targetFilePath) != "" {
		raw, rerr := readPrompt(targetFilePath)
		if rerr != nil {
			return "", "", "", false, false, errors.New("ERR_TARGET_SYNTHESIS_INVALID: cannot read --target-file")
		}
		if strings.TrimSpace(raw) == "" {
			return "", "", "", false, false, errors.New("ERR_TARGET_SYNTHESIS_INVALID: --target-file is empty or whitespace-only")
		}
		rawSHA, _ := sealCaliberASynthesis("bus-verdict", raw)
		if targetSHA16 != "" && rawSHA != targetSHA16 {
			return "", "", "", false, false, fmt.Errorf("ERR_TARGET_SHA16_MISMATCH: --target-file Caliber-A sha256_16=%s does not match --target-sha16=%s", rawSHA, targetSHA16)
		}
		visible := redact.RedactCrashText(raw)
		visSHA, _ := sealCaliberASynthesis("bus-verdict", visible)
		if visSHA != rawSHA {
			return rawSHA, visSHA, visible, false, true, nil
		}
		return rawSHA, visSHA, visible, true, false, nil
	}
	if targetSHA16 != "" {
		if attachedFileRaw != "" {
			if rawSHA, _ := sealCaliberASynthesis("bus-verdict", attachedFileRaw); rawSHA == targetSHA16 {
				visSHA, _ := sealCaliberASynthesis("bus-verdict", attachedFileVisible)
				return targetSHA16, visSHA, "", visSHA == rawSHA, visSHA != rawSHA, nil
			}
			if visSHA, _ := sealCaliberASynthesis("bus-verdict", attachedFileVisible); visSHA == targetSHA16 {
				return targetSHA16, visSHA, "", true, false, nil
			}
		}
		if promptRaw != "" {
			visPrompt := redact.RedactCrashText(promptRaw)
			if rawSHA, _ := sealCaliberASynthesis("bus-verdict", promptRaw); rawSHA == targetSHA16 {
				visSHA, _ := sealCaliberASynthesis("bus-verdict", visPrompt)
				return targetSHA16, visSHA, "", visSHA == rawSHA, visSHA != rawSHA, nil
			}
			if visSHA, _ := sealCaliberASynthesis("bus-verdict", visPrompt); visSHA == targetSHA16 {
				return targetSHA16, visSHA, "", true, false, nil
			}
		}
		return "", "", "", false, false, fmt.Errorf("ERR_TARGET_SYNTHESIS_REQUIRED: --target-sha16=%s requires --target-file (or matching --file/--prompt-file) whose Caliber-A sha256_16 matches", targetSHA16)
	}
	return "", "", "", false, false, nil
}

func publishBladeToBus(stateDir, busSID, taskID, mode, cliName, channel, modelSlug, targetSHA16, artifactSHA16, verdict string, blockers int, hasBlockers, coverageFull, targetBound, targetRedactedAltered bool, evasions []string, finalText string) (string, error) {
	busPath, err := resolveBusFile(stateDir, busSID)
	if err != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", err)
	}
	bRec := busRecord{TaskID: taskID, SHA16: artifactSHA16, Provider: "anthropic"}
	prefix, kind := "artifact_sha256_16="+artifactSHA16+" ", "critique"
	if mode == "plan" {
		kind = "proposal"
	} else if targetBound && targetSHA16 != "" && coverageFull && verdict == "ACCEPT" && hasBlockers && blockers == 0 && len(evasions) == 0 {
		zero := 0
		kind, bRec.Verdict, bRec.Blockers, bRec.SHA16 = "vote", "ACCEPT", &zero, targetSHA16
		prefix = fmt.Sprintf("sha256_16=%s artifact_sha256_16=%s ", targetSHA16, artifactSHA16)
	} else if targetBound && targetSHA16 != "" && verdict == "CONTEST" {
		kind, bRec.Verdict, bRec.SHA16 = "vote", "CONTEST", targetSHA16
		if hasBlockers {
			b := blockers
			bRec.Blockers = &b
		}
		prefix = fmt.Sprintf("sha256_16=%s artifact_sha256_16=%s ", targetSHA16, artifactSHA16)
	}
	if targetRedactedAltered {
		prefix = "target content changed under redaction; downgraded to advisory critique. " + prefix
	}
	env, ok := mintBusEnvelope(busSID, "review", "blade", "*", kind, prefix+finalText)
	if !ok {
		return "", errors.New("cannot publish blade result to bus: envelope rejected by pkg/protocol validation")
	}
	if serr := saveBladeSeatReceipt(stateDir, bladeSeatReceipt{
		Session: busSID, Role: "blade", CLI: cliName, Provider: "anthropic",
		Via: channel, Model: modelSlug, TaskID: taskID,
	}); serr != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", serr)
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

	rawPromptInput := *promptText
	if *promptFile != "" {
		loaded, rerr := readPrompt(*promptFile)
		if rerr != nil {
			return errors.New("cannot read --prompt-file")
		}
		rawPromptInput = loaded
	}

	sdir, _ := resolveStateDir(*stateDir)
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
	targetSHA16, targetVisibleSHA16, targetSynthesisText, targetBound, targetRedactedAltered, err := resolveBladeTargetBinding(*targetFileFlag, targetSHA16, attachedFileRaw, attachedFileText, rawPromptInput)
	if err != nil {
		return err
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
		Worktree: root, Installed: installed, BusSession: busSID, TargetFile: strings.TrimSpace(*targetFileFlag),
		TargetSHA16: targetSHA16, TargetVisibleSHA16: targetVisibleSHA16, TargetBound: targetBound, TargetRedacted: targetRedactedAltered,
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
	rawBrief := strings.TrimSpace(rawPromptInput)
	if rawBrief == "" && (*attachDiff || targetBound || targetRedactedAltered) {
		rawBrief = "请对所附材料与目标综合稿执行独立安全与契约终审：聚焦排查安全边界漏洞、契约漂移、竞态与异常回退隐患，无阻塞性缺陷请明确给出 VERDICT: ACCEPT 与 BLOCKERS: 0。"
		if plan.Mode == "plan" {
			rawBrief = "请基于所附变更上下文，单次成稿输出高内聚低耦合、边界清晰、可分步验证的顶层工程实施方案（含模块切分、契约边界与验证清单）。"
		}
	}
	if rawBrief == "" {
		return errors.New("provide --prompt, --prompt-file, --target-file, or --diff")
	}
	cleanBrief := redact.RedactCrashText(rawBrief)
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
	sealed := finalText != "" && len(evasions) == 0 && coverageFull && !targetRedactedAltered &&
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
		if publishedKind, err = publishBladeToBus(*stateDir, busSID, strings.TrimSpace(*taskIDFlag), plan.Mode, cliName, channel, modelSlug, targetSHA16, artifactSHA16, verdict, blockers, hasBlockers, coverageFull, targetBound, targetRedactedAltered, evasions, finalText); err != nil {
			return err
		}
	}

	if *asJSON {
		advisoryNote := ""
		if targetRedactedAltered {
			advisoryNote = "target content changed under redaction; downgraded to advisory critique"
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"exec_ok": true, "ok": sealed, "sealed": sealed, "mode": plan.Mode, "channel": channel, "model": modelSlug, "effort": eff,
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
	fmt.Fprintf(os.Stdout, "\n\n── %s (%s · %s · %s) · verdict=%s blockers=%d evasions=%d%s · sha256_16: %s ──\n",
		banner, channel, modelSlug, eff, verdict, blockers, len(evasions), covNote, artifactSHA16)
	return nil
}

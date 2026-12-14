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
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const bladeUsage = `usage: tongtou blade [--mode audit|plan] [--via auto|agy|claude] [--tier sonnet|opus] [--effort medium|high]
                     [--prompt TEXT | --prompt-file FILE] [--diff] [--file REL_PATH]
                     [--worktree DIR] [--out FILE] [--session BUS_SID] [--dry-run] [--json]
Invoke the on-demand 4th Challenger Blade (Claude specialist) from the terminal ("good steel on the blade edge"):
  - --mode audit (default): Cold-eye contract/security review using Claude Sonnet 5.5 (medium, slim feed)
  - --mode plan:            One-shot top-level architecture Plan using Claude Opus 5.5 (medium)
  - --via auto (default):   Prefers AGY built-in Claude quota ('agy'), falling back to standalone 'claude' CLI
  - Slim-feed discipline:   Automatically attaches confined --diff / --file without blind full-repo scans,
                            seals output with Caliber-A sha256_16, and posts verdict to 'tongtou bus' if active.`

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
	_, agyErr := exec.LookPath("agy")
	_, claudeErr := exec.LookPath("claude")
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
	busSID := strings.TrimSpace(*session)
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
		rawBrief = "请对所附 Git Diff 执行第 4 屏冷眼复核：重点抓安全边界漏洞、契约漂移、竞态与异常回退隐患，无致命阻塞明确给出 BLOCKERS: 0。"
	}
	if rawBrief == "" {
		return errors.New("provide --prompt, --prompt-file, or --diff")
	}

	sdir, _ := resolveStateDir(*stateDir)
	cleanBrief := redact.RedactCrashText(rawBrief)
	if *attachFile != "" && root != "" {
		if content, ferr := readSafeWorkspaceFile(root, sdir, *attachFile); ferr == nil {
			cleanBrief += "\n\n[Confined File: " + *attachFile + "]\n```\n" + redact.RedactCrashText(content) + "\n```"
		} else {
			return fmt.Errorf("cannot attach --file: %w", ferr)
		}
	}
	if *attachDiff && root != "" {
		gitInfo := inspectWorkspaceGit(context.Background(), root)
		if diff, _ := gitInfo["diff"].(string); strings.TrimSpace(diff) != "" {
			if len(diff) > 18000 {
				diff = diff[:18000] + "\n... [slim diff truncated at 18 KB]"
			}
			cleanBrief += "\n\n[Slim Git Diff]\n```diff\n" + diff + "\n```"
		}
	}

	sysPrompt := "【第 4 屏刀刃铁律 · 好钢用在刀刃 · 实事求是严禁盲从】你仅根据用户提供的浓缩材料直击核心，严禁盲扫全仓无关文件或重复跑耗时全量测试；对方案中的安全漏洞、过度设计或逻辑硬伤必须直言不讳指出。"
	if plan.Mode == "plan" {
		sysPrompt += "\n当前任务为【正式顶层 Plan 首稿】：请一枪成稿输出高内聚低耦合、边界清晰、可分步验证的工程实施方案。"
	} else {
		sysPrompt += "\n当前任务为【冷眼安全与契约终审】：请直列真实缺陷（file:line + 修复建议），末尾明确给出 VERDICT: ACCEPT|CONTEST 与 BLOCKERS: <数量>。"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	var outBuf strings.Builder
	err = runStreamCLI(ctx, cliName, seatExecSpec{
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
	sha16, _ := sealCaliberASynthesis("blade", finalText)
	if !*asJSON {
		fmt.Fprintf(os.Stdout, "\n\n── 4th Blade Sealed (%s · %s · %s) · sha256_16: %s ──\n", channel, modelSlug, eff, sha16)
	}
	if *outPath != "" {
		absOut, aerr := packAbsolute(*outPath)
		if aerr != nil {
			return errors.New("invalid --out path")
		}
		doc := finalText + "\n\n---\nchannel: " + channel + "\nmodel: " + modelSlug + "\nsha256_16: " + sha16 + "\n"
		if werr := os.WriteFile(absOut, []byte(doc), 0o600); werr != nil {
			return errors.New("cannot write --out file")
		}
	}
	if busSID != "" {
		if busPath, berr := resolveBusFile(*stateDir, busSID); berr == nil {
			kind := "critique"
			if plan.Mode == "plan" {
				kind = "proposal"
			}
			if env, ok := mintBusEnvelope(busSID, "review", "blade", "*", kind, "sha256_16="+sha16+" "+finalText); ok {
				_, _ = appendBusEnvelope(busPath, env)
			}
		}
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"ok": true, "mode": plan.Mode, "channel": channel, "model": modelSlug,
			"effort": eff, "sha256_16": sha16, "output": finalText,
		})
	}
	return nil
}

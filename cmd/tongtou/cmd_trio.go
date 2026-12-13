package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const trioUsage = `usage: tongtou trio [--lead agy] [--deputy-a grok] [--deputy-b codex] [--worktree DIR] [--session NAME] [--dry-run] [--json]
Launch an interactive 1-Window 3-Pane terminal workspace via tmux:
  - Left pane (52%):         Lead seat (default agy with AGY_CLI_AUTO_COMPACT_OVERRIDE=60%)
  - Right-Top pane (48%):    Architecture Reviewer A (default grok -m grok-4.6)
  - Right-Bottom pane (48%): Security Reviewer B (default codex --no-alt-screen)
Ordinary CLI commands remain single-seat and non-blocking; only 'tongtou trio' splits a terminal.`

var validTrioSessionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{1,47}$`)

type trioPanePlan struct {
	Role           string `json:"role"`
	CLI            string `json:"cli"`
	Provider       string `json:"provider"`
	Installed      bool   `json:"installed"`
	BinaryPath     string `json:"binary_path,omitempty"`
	Command        string `json:"command"`
	InstallCommand string `json:"install_command,omitempty"`
}

type trioPlan struct {
	Session           string         `json:"session"`
	Worktree          string         `json:"worktree"`
	TmuxInstalled     bool           `json:"tmux_installed"`
	TmuxPath          string         `json:"tmux_path,omitempty"`
	IndependenceGrade string         `json:"independence_grade"`
	Ready             bool           `json:"ready"`
	Panes             []trioPanePlan `json:"panes"`
}

func trioSeatCommand(cliName string) (provider, launchCmd, installCmd string, err error) {
	switch cliName {
	case "agy":
		return "google", "env AGY_CLI_AUTO_COMPACT_OVERRIDE=60% agy", "curl -fsSL https://antigravity.google/cli/install.sh | bash", nil
	case "grok":
		return "xai", "grok -m grok-4.6", "curl -fsSL https://x.ai/cli/install.sh | bash", nil
	case "codex":
		return "openai", "codex --no-alt-screen", "npm install -g @openai/codex", nil
	case "claude":
		return "anthropic", "claude", "curl -fsSL https://claude.ai/install.sh | bash", nil
	case "gemini":
		return "google", "gemini", "npm install -g @google/gemini-cli", nil
	case "qwen":
		return "qwen", "qwen", "npm install -g @qwen-code/qwen-code", nil
	case "kimi":
		return "kimi", "kimi", "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash", nil
	default:
		return "", "", "", fmt.Errorf("unsupported CLI seat %q (choose agy, grok, codex, claude, gemini, qwen, or kimi)", cliName)
	}
}

func buildTrioPlan(session, worktree, lead, depA, depB string) (trioPlan, error) {
	if session == "" {
		session = fmt.Sprintf("tongtou-%s", time.Now().Format("0102-150405"))
	}
	if !validTrioSessionRe.MatchString(session) {
		return trioPlan{}, errors.New("invalid --session name (use 2-48 alphanumeric, '-' or '_' characters)")
	}
	root := worktree
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return trioPlan{}, errors.New("cannot determine current directory")
		}
		root = wd
	}
	cleanRoot, err := cleanWorktree(root)
	if err != nil || cleanRoot == "" {
		abs, aerr := filepath.Abs(root)
		if aerr != nil {
			return trioPlan{}, errors.New("invalid --worktree directory")
		}
		info, serr := os.Stat(abs)
		if serr != nil || !info.IsDir() {
			return trioPlan{}, errors.New("--worktree must be an existing directory")
		}
		cleanRoot = abs
	}

	tmuxPath, tmuxErr := exec.LookPath("tmux")
	specs := []struct{ role, cli string }{
		{"lead", strings.ToLower(strings.TrimSpace(lead))},
		{"deputy_a", strings.ToLower(strings.TrimSpace(depA))},
		{"deputy_b", strings.ToLower(strings.TrimSpace(depB))},
	}
	panes := make([]trioPanePlan, 0, 3)
	provs := make(map[string]bool)
	allInstalled := tmuxErr == nil
	for _, sp := range specs {
		prov, cmdStr, instCmd, cerr := trioSeatCommand(sp.cli)
		if cerr != nil {
			return trioPlan{}, cerr
		}
		provs[prov] = true
		binPath, berr := exec.LookPath(sp.cli)
		installed := berr == nil
		if !installed {
			allInstalled = false
		}
		panes = append(panes, trioPanePlan{
			Role:           sp.role,
			CLI:            sp.cli,
			Provider:       prov,
			Installed:      installed,
			BinaryPath:     binPath,
			Command:        cmdStr,
			InstallCommand: instCmd,
		})
	}
	grade := "cross_vendor_independent"
	if len(provs) < 3 {
		grade = "same_vendor_warning"
	}
	return trioPlan{
		Session:           session,
		Worktree:          cleanRoot,
		TmuxInstalled:     tmuxErr == nil,
		TmuxPath:          tmuxPath,
		IndependenceGrade: grade,
		Ready:             allInstalled,
		Panes:             panes,
	}, nil
}

func runTrio(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, trioUsage)
		return nil
	}
	fs := flag.NewFlagSet("trio", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	lead := fs.String("lead", "agy", "left lead CLI")
	depA := fs.String("deputy-a", "grok", "right-top reviewer CLI")
	depB := fs.String("deputy-b", "codex", "right-bottom reviewer CLI")
	worktree := fs.String("worktree", "", "project directory")
	session := fs.String("session", "", "tmux session name")
	dryRun := fs.Bool("dry-run", false, "verify binaries and print layout plan without launching tmux")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(trioUsage)
	}

	plan, err := buildTrioPlan(*session, *worktree, *lead, *depA, *depB)
	if err != nil {
		return err
	}
	if *dryRun {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(plan)
		}
		fmt.Fprintf(os.Stdout, "Tongtou Matrix Terminal Trio Plan (%s)\n", plan.Session)
		fmt.Fprintf(os.Stdout, "Worktree: %s | Independence: %s | tmux: %t\n", plan.Worktree, plan.IndependenceGrade, plan.TmuxInstalled)
		for _, p := range plan.Panes {
			fmt.Fprintf(os.Stdout, "  - %-8s %-6s (%s) installed=%t cmd=%q\n", p.Role, p.CLI, p.Provider, p.Installed, p.Command)
		}
		return nil
	}

	if !plan.TmuxInstalled {
		return errors.New("tmux is required for terminal 3-pane mode (install via: brew install tmux, or use 'tongtou web --open')")
	}
	for _, p := range plan.Panes {
		if !p.Installed {
			return fmt.Errorf("missing CLI %q for %s; install manually (%s) or choose another CLI flag", p.CLI, p.Role, p.InstallCommand)
		}
	}

	// Create 3-pane layout: Left 52% (pane 0), Right-Top 48% (pane 1), Right-Bottom 48% (pane 2)
	if out, err := exec.Command(plan.TmuxPath, "new-session", "-d", "-s", plan.Session, "-c", plan.Worktree, plan.Panes[0].Command).CombinedOutput(); err != nil {
		return fmt.Errorf("tmux new-session failed: %s", strings.TrimSpace(string(out)))
	}
	rollback := func(reason string) error {
		_ = exec.Command(plan.TmuxPath, "kill-session", "-t", plan.Session).Run()
		return errors.New(reason)
	}
	if _, err := exec.Command(plan.TmuxPath, "split-window", "-h", "-p", "48", "-t", plan.Session+":0.0", "-c", plan.Worktree, plan.Panes[1].Command).CombinedOutput(); err != nil {
		return rollback("failed to split right-top reviewer pane")
	}
	if _, err := exec.Command(plan.TmuxPath, "split-window", "-v", "-p", "50", "-t", plan.Session+":0.1", "-c", plan.Worktree, plan.Panes[2].Command).CombinedOutput(); err != nil {
		return rollback("failed to split right-bottom reviewer pane")
	}

	// Fail-closed post-split verification: ensure exact 3 live panes exist before attaching.
	panesOut, err := exec.Command(plan.TmuxPath, "list-panes", "-t", plan.Session).Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(panesOut)), "\n")) != 3 {
		return rollback("post-launch verification failed: expected exact 3 panes")
	}
	_ = exec.Command(plan.TmuxPath, "select-pane", "-t", plan.Session+":0.0").Run()

	var attach *exec.Cmd
	if os.Getenv("TMUX") != "" {
		attach = exec.Command(plan.TmuxPath, "switch-client", "-t", plan.Session)
	} else {
		attach = exec.Command(plan.TmuxPath, "attach-session", "-t", plan.Session)
	}
	attach.Stdin = os.Stdin
	attach.Stdout = os.Stdout
	attach.Stderr = os.Stderr
	return attach.Run()
}

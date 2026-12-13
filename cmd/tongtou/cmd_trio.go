package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const trioUsage = `usage: tongtou trio [--backend auto|iterm2|tmux] [--lead agy] [--deputy-a grok] [--deputy-b codex] [--worktree DIR] [--session NAME] [--dry-run] [--json]
Launch an interactive 1-Window 3-Pane terminal workspace connected to the 'tongtou bus' multi-directional protocol bus:
  - Auto backend: uses native iTerm2 3-pane split on macOS iTerm2 (per-pane ⌘+/- zoom), or universal tmux elsewhere
  - Left pane (52%):         Lead seat (default agy with AGY_CLI_AUTO_COMPACT_OVERRIDE=60%)
  - Right-Top pane (48%):    Architecture Reviewer A (default grok -m grok-4.6)
  - Right-Bottom pane (48%): Security Reviewer B (default codex --no-alt-screen)
Ordinary CLI commands remain single-seat and non-blocking; only 'tongtou trio' splits a terminal.`

var (
	validTrioSessionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{1,47}$`)
	validITermUUIDRe   = regexp.MustCompile(`^[A-Fa-f0-9-]{8,64}$`)
)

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
	Backend           string         `json:"backend"` // "iterm2" | "tmux"
	Worktree          string         `json:"worktree"`
	TmuxInstalled     bool           `json:"tmux_installed"`
	TmuxPath          string         `json:"tmux_path,omitempty"`
	ITermAvailable    bool           `json:"iterm2_available"`
	IndependenceGrade string         `json:"independence_grade"`
	Ready             bool           `json:"ready"`
	Panes             []trioPanePlan `json:"panes"`
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appleScriptEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func detectITermSessionUUID() string {
	if runtime.GOOS != "darwin" || os.Getenv("TMUX") != "" {
		return ""
	}
	if os.Getenv("TERM_PROGRAM") != "iTerm.app" {
		return ""
	}
	raw := strings.TrimSpace(os.Getenv("ITERM_SESSION_ID"))
	if idx := strings.IndexByte(raw, ':'); idx >= 0 {
		raw = raw[idx+1:]
	}
	if validITermUUIDRe.MatchString(raw) {
		return raw
	}
	return ""
}

func trioSeatCommand(cliName, session, role string) (provider, launchCmd, installCmd string, err error) {
	busEnv := fmt.Sprintf("TONGTOU_BUS_SESSION=%s TONGTOU_SEAT=%s", shellSingleQuote(session), shellSingleQuote(role))
	switch cliName {
	case "agy":
		return "google", "env AGY_CLI_AUTO_COMPACT_OVERRIDE=60% " + busEnv + " agy", "curl -fsSL https://antigravity.google/cli/install.sh | bash", nil
	case "grok":
		return "xai", "env " + busEnv + " grok -m grok-4.6", "curl -fsSL https://x.ai/cli/install.sh | bash", nil
	case "codex":
		return "openai", "env " + busEnv + " codex --no-alt-screen", "npm install -g @openai/codex", nil
	case "claude":
		return "anthropic", "env " + busEnv + " claude", "curl -fsSL https://claude.ai/install.sh | bash", nil
	case "gemini":
		return "google", "env " + busEnv + " gemini", "npm install -g @google/gemini-cli", nil
	case "qwen":
		return "qwen", "env " + busEnv + " qwen", "npm install -g @qwen-code/qwen-code", nil
	case "kimi":
		return "kimi", "env " + busEnv + " kimi", "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash", nil
	default:
		return "", "", "", fmt.Errorf("unsupported CLI seat %q (choose agy, grok, codex, claude, gemini, qwen, or kimi)", cliName)
	}
}

func buildTrioPlan(backendReq, session, worktree, lead, depA, depB string) (trioPlan, error) {
	if session == "" {
		session = fmt.Sprintf("tongtou-%s", time.Now().Format("0102-150405"))
	}
	if !validTrioSessionRe.MatchString(session) {
		return trioPlan{}, errors.New("invalid --session name (use 2-48 alphanumeric, '-' or '_' characters)")
	}
	backendReq = strings.ToLower(strings.TrimSpace(backendReq))
	if backendReq == "" {
		backendReq = "auto"
	}
	if backendReq != "auto" && backendReq != "iterm2" && backendReq != "tmux" {
		return trioPlan{}, errors.New("--backend must be auto, iterm2, or tmux")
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
	itermUUID := detectITermSessionUUID()
	itermOK := itermUUID != ""

	resolvedBackend := "tmux"
	switch backendReq {
	case "iterm2":
		resolvedBackend = "iterm2"
	case "tmux":
		resolvedBackend = "tmux"
	default:
		if itermOK {
			resolvedBackend = "iterm2"
		}
	}

	specs := []struct{ role, cli string }{
		{"lead", strings.ToLower(strings.TrimSpace(lead))},
		{"deputy_a", strings.ToLower(strings.TrimSpace(depA))},
		{"deputy_b", strings.ToLower(strings.TrimSpace(depB))},
	}
	panes := make([]trioPanePlan, 0, 3)
	provs := make(map[string]bool)
	backendReady := (resolvedBackend == "iterm2" && itermOK) || (resolvedBackend == "tmux" && tmuxErr == nil)
	allInstalled := backendReady
	for _, sp := range specs {
		prov, cmdStr, instCmd, cerr := trioSeatCommand(sp.cli, session, sp.role)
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
			Role: sp.role, CLI: sp.cli, Provider: prov, Installed: installed,
			BinaryPath: binPath, Command: cmdStr, InstallCommand: instCmd,
		})
	}
	grade := "cross_vendor_independent"
	if len(provs) < 3 {
		grade = "same_vendor_warning"
	}
	return trioPlan{
		Session: session, Backend: resolvedBackend, Worktree: cleanRoot,
		TmuxInstalled: tmuxErr == nil, TmuxPath: tmuxPath, ITermAvailable: itermOK,
		IndependenceGrade: grade, Ready: allInstalled, Panes: panes,
	}, nil
}

func runTrio(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, trioUsage)
		return nil
	}
	fs := flag.NewFlagSet("trio", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	backend := fs.String("backend", "auto", "auto, iterm2, or tmux")
	lead := fs.String("lead", "agy", "left lead CLI")
	depA := fs.String("deputy-a", "grok", "right-top reviewer CLI")
	depB := fs.String("deputy-b", "codex", "right-bottom reviewer CLI")
	worktree := fs.String("worktree", "", "project directory")
	session := fs.String("session", "", "session name")
	dryRun := fs.Bool("dry-run", false, "verify binaries and print layout plan without splitting")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(trioUsage)
	}

	plan, err := buildTrioPlan(*backend, *session, *worktree, *lead, *depA, *depB)
	if err != nil {
		return err
	}
	if *dryRun {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(plan)
		}
		fmt.Fprintf(os.Stdout, "Tongtou Matrix Terminal Trio Plan (%s | backend=%s)\n", plan.Session, plan.Backend)
		fmt.Fprintf(os.Stdout, "Worktree: %s | Independence: %s | iTerm2: %t | tmux: %t\n",
			plan.Worktree, plan.IndependenceGrade, plan.ITermAvailable, plan.TmuxInstalled)
		for _, p := range plan.Panes {
			fmt.Fprintf(os.Stdout, "  - %-8s %-6s (%s) installed=%t cmd=%q\n", p.Role, p.CLI, p.Provider, p.Installed, p.Command)
		}
		return nil
	}

	for _, p := range plan.Panes {
		if !p.Installed {
			return fmt.Errorf("missing CLI %q for %s; install manually (%s) or choose another CLI flag", p.CLI, p.Role, p.InstallCommand)
		}
	}

	if plan.Backend == "iterm2" {
		return launchITerm2NativeTrio(plan)
	}
	return launchTmuxTrio(plan)
}

func launchITerm2NativeTrio(plan trioPlan) error {
	uuid := detectITermSessionUUID()
	if uuid == "" {
		return errors.New("native iTerm2 session not detected; open a fresh iTerm2 tab or pass --backend tmux")
	}
	cdPrefix := "cd " + shellSingleQuote(plan.Worktree) + " && "
	cmdRightTop := appleScriptEscape(cdPrefix + plan.Panes[1].Command)
	cmdRightBot := appleScriptEscape(cdPrefix + plan.Panes[2].Command)

	// Strictly match ONLY the exact iTerm2 session UUID where 'tongtou trio' was typed,
	// and refuse if that tab already has >1 panes so existing multi-pane tabs are NEVER touched!
	script := fmt.Sprintf(`tell application "iTerm2"
	repeat with w in windows
		repeat with t in tabs of w
			repeat with s in sessions of t
				if unique ID of s is "%s" then
					if (count of sessions of t) > 1 then
						error "ALREADY_SPLIT"
					end if
					tell s
						set rightTop to (split vertically with default profile)
					end tell
					tell rightTop
						write text "%s"
						set rightBot to (split horizontally with default profile)
					end tell
					tell rightBot
						write text "%s"
					end tell
					if (count of sessions of t) is not 3 then
						error "VERIFY_3_PANES_FAILED"
					end if
					tell s to select
					return "OK"
				end if
			end repeat
		end repeat
	end repeat
	error "SESSION_NOT_FOUND"
end tell`, appleScriptEscape(uuid), cmdRightTop, cmdRightBot)

	out, err := exec.Command("/usr/bin/osascript", "-e", script).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "ALREADY_SPLIT") {
			return errors.New("current iTerm2 tab already has multiple panes; press ⌘T to open a fresh empty tab and run 'tongtou trio' (or use --backend tmux)")
		}
		return fmt.Errorf("iTerm2 native split failed (%s); try 'tongtou trio --backend tmux'", msg)
	}

	// Run Lead seat directly in the current left native pane!
	leadBin := plan.Panes[0].BinaryPath
	var leadArgs []string
	switch plan.Panes[0].CLI {
	case "grok":
		leadArgs = []string{"-m", "grok-4.6"}
	case "codex":
		leadArgs = []string{"--no-alt-screen"}
	}
	cmd := exec.Command(leadBin, leadArgs...)
	cmd.Dir = plan.Worktree
	cmd.Env = append(os.Environ(),
		"AGY_CLI_AUTO_COMPACT_OVERRIDE=60%",
		"TONGTOU_BUS_SESSION="+plan.Session,
		"TONGTOU_SEAT=lead",
	)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func launchTmuxTrio(plan trioPlan) error {
	if !plan.TmuxInstalled {
		return errors.New("tmux is required for --backend tmux (install via: brew install tmux, or use 'tongtou web --open')")
	}
	// Capture immutable #{pane_id} (%N) and use '-l 48%' / '-l 50%' so tmux 3.4+/3.6+ and custom base-index=1 always work!
	newOut, err := exec.Command(plan.TmuxPath, "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", plan.Session, "-c", plan.Worktree, plan.Panes[0].Command).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux new-session failed: %s", strings.TrimSpace(string(newOut)))
	}
	p0 := strings.TrimSpace(string(newOut))
	rollback := func(reason string) error {
		_ = exec.Command(plan.TmuxPath, "kill-session", "-t", plan.Session).Run()
		return errors.New(reason)
	}

	var stderr bytes.Buffer
	split1 := exec.Command(plan.TmuxPath, "split-window", "-h", "-l", "48%", "-P", "-F", "#{pane_id}", "-t", p0, "-c", plan.Worktree, plan.Panes[1].Command)
	split1.Stderr = &stderr
	p1Raw, err := split1.Output()
	if err != nil {
		return rollback("failed to split right-top reviewer pane: " + strings.TrimSpace(stderr.String()))
	}
	p1 := strings.TrimSpace(string(p1Raw))

	stderr.Reset()
	split2 := exec.Command(plan.TmuxPath, "split-window", "-v", "-l", "50%", "-P", "-F", "#{pane_id}", "-t", p1, "-c", plan.Worktree, plan.Panes[2].Command)
	split2.Stderr = &stderr
	if _, err := split2.Output(); err != nil {
		return rollback("failed to split right-bottom reviewer pane: " + strings.TrimSpace(stderr.String()))
	}

	// Fail-closed post-split verification: ensure exact 3 live panes exist before attaching.
	panesOut, err := exec.Command(plan.TmuxPath, "list-panes", "-t", plan.Session).Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(panesOut)), "\n")) != 3 {
		return rollback("post-launch verification failed: expected exact 3 panes")
	}
	_ = exec.Command(plan.TmuxPath, "select-pane", "-t", p0).Run()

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

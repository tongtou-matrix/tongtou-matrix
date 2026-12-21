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

const trioUsage = `usage: tongtou trio [-c|--continue] [--backend auto|iterm2|tmux] [--lead agy] [--deputy-a grok] [--deputy-b codex] [--pick] [--raw] [--verify SESSION] [--send --to ROLE (--message TEXT | --reset-idle)] [--worktree DIR] [--session NAME] [--dry-run] [--json] [initial prompt...]
Launch an interactive 1-Window 3-Pane terminal workspace connected to the 'tongtou bus' multi-directional protocol bus:
  - Auto backend: native iTerm2 3-pane split on macOS iTerm2 (per-pane ⌘+/- zoom + live bottom quota bars), or tmux elsewhere
  - Default Trio lineup & division of labor (--pick to choose any custom 3-CLI combination):
      Left pane (52%):         Lead Coordinator (default: agy Gemini 4 Neon · high — decomposition, frontend UI/UX single-writer, bus orchestration, sha256_16 synthesis, host auto-compact)
      Right-Top pane (48%):    Architecture Reviewer A (default: grok 4.7 · medium — independent blind review, architecture/protocol edge-case scrutiny, cross-exam & voting, session usage meter)
      Right-Bottom pane (48%): Backend & Security Reviewer B (default: codex GPT-6.3-Astra · high — backend core/race single-writer handoff, independent security & race audit, idle /new session reset)
  - Built-in 0-token startup readiness check & single-pass full-element review discipline: supports optional [initial prompt...], 'tongtou trio --verify <session>', and guarded '--send --reset-idle'.`

var (
	validTrioSessionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{1,47}$`)
	validITermUUIDRe   = regexp.MustCompile(`^[A-Fa-f0-9-]{8,64}$`)
)

type trioPanePlan struct {
	trioRosterInfo
	Role           string `json:"role"`
	CLI            string `json:"cli"`
	Provider       string `json:"provider"`
	Installed      bool   `json:"installed"`
	BinaryPath     string `json:"binary_path,omitempty"`
	Command        string `json:"command"`
	InstallCommand string `json:"install_command,omitempty"`
}

type trioPlan struct {
	rosterStateDir    string
	Session           string         `json:"session"`
	Title             string         `json:"title,omitempty"`
	Backend           string         `json:"backend"` // "iterm2" | "tmux"
	Worktree          string         `json:"worktree"`
	TmuxInstalled     bool           `json:"tmux_installed"`
	TmuxPath          string         `json:"tmux_path,omitempty"`
	ITermAvailable    bool           `json:"iterm2_available"`
	IndependenceGrade string         `json:"independence_grade"`
	Ready             bool           `json:"ready"`
	Panes             []trioPanePlan `json:"panes"`
}

func agyTrioModelArgs(model, effort string) []string {
	resolved := resolveAGYModelSlug(model, effort)
	if resolved == "" {
		return nil
	}
	if effort != "" && !agySlugHasEffort(resolved) {
		return []string{"--model", resolved, "--effort", effort}
	}
	return []string{"--model", resolved}
}

func trioSeatDefaultArgs(cliName string) (args []string, modeBadge string) {
	switch cliName {
	case "agy":
		return agyTrioModelArgs("gemini-4-neon", "high"), "Gemini 4 Neon · high"
	case "grok":
		return []string{"-m", "grok-4.7", "--effort", "medium"}, "Grok 4.7 · medium"
	case "codex":
		return []string{"--no-alt-screen", "-m", "gpt-6.3-astra", "-c", `model_reasoning_effort="high"`}, "GPT-6.3-Astra · high"
	case "claude":
		return []string{"--model", "sonnet", "--effort", "high", "--autocompact", "auto"}, "Claude Sonnet 5.5 · high"
	case "gemini":
		return []string{"-m", "gemini-2.5-pro"}, "Gemini 2.5 Pro"
	case "qwen":
		return []string{"-m", "qwen3-coder-plus"}, "Qwen3-Coder-Plus"
	case "kimi":
		return nil, "Kimi K3.1 Pro"
	default:
		return nil, cliName
	}
}

func trioSeatCommand(cliName, session, role string) (provider, launchCmd, installCmd string, err error) {
	busEnv := fmt.Sprintf("TONGTOU_BUS_SESSION=%s TONGTOU_SEAT=%s", shellSingleQuote(session), shellSingleQuote(role))
	defArgs, _ := trioSeatDefaultArgs(cliName)
	cliCall := formatShellArgs(cliName, defArgs)
	switch cliName {
	case "agy":
		return "google", "env AGY_CLI_AUTO_COMPACT_OVERRIDE=60% " + busEnv + " " + cliCall, "curl -fsSL https://antigravity.google/cli/install.sh | bash", nil
	case "grok":
		return "xai", "env " + busEnv + " " + cliCall, "curl -fsSL https://x.ai/cli/install.sh | bash", nil
	case "codex":
		return "openai", "env " + busEnv + " " + cliCall, "npm install -g @openai/codex", nil
	case "claude":
		return "anthropic", "env " + busEnv + " " + cliCall, "curl -fsSL https://claude.ai/install.sh | bash", nil
	case "gemini":
		return "google", "env " + busEnv + " " + cliCall, "npm install -g @google/gemini-cli", nil
	case "qwen":
		return "qwen", "env " + busEnv + " " + cliCall, "npm install -g @qwen-code/qwen-code", nil
	case "kimi":
		return "kimi", "env " + busEnv + " " + cliCall, "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash", nil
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
	backendReady := (resolvedBackend == "iterm2" && itermOK && tmuxErr == nil) || (resolvedBackend == "tmux" && tmuxErr == nil)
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
	winTitle := fs.String("title", "", "custom terminal tab/window project title")
	session := fs.String("session", "", "session name")
	verifySID := fs.String("verify", "", "verify live readiness & division-of-labor of an active trio session")
	watchID := fs.String("watch-lease", "", "reconcile an inbound dispatch")
	sendMode := fs.Bool("send", false, "guarded cross-pane dispatch with anti-cross-window watermark verification")
	sendTo := fs.String("to", "", "target role for --send (lead, deputy_a or deputy_b)")
	sendMsg := fs.String("message", "", "prompt text for --send")
	resetIdle := fs.Bool("reset-idle", false, "safely reset an idle seat (/new or /clear) with READY_IDLE gate")
	stateDir := fs.String("state-dir", "", "optional state dir override")
	pick := fs.Bool("pick", false, "interactively choose trio seats before opening")
	contLong := fs.Bool("continue", false, "resume the last 3-seat conversation in this worktree")
	contShort := fs.Bool("c", false, "shorthand for --continue")
	rawMode := fs.Bool("raw", false, "open blank CLIs without injecting the coordinator team brief")
	autonomous := fs.Bool("autonomous", false, "persist per-worktree opt-in for guarded autonomous watchdog mode")
	dryRun := fs.Bool("dry-run", false, "verify binaries and print layout plan without splitting")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return errors.New(trioUsage)
	}
	explicitFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicitFlags[f.Name] = true })
	initialPrompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if explicitFlags["watch-lease"] {
		if *watchID == "" || *sendMode || *resetIdle || *verifySID != "" || initialPrompt != "" || *dryRun {
			return errors.New(trioUsage)
		}
		return watchTrioLease(*stateDir, *session, *sendTo, *watchID)
	}
	if *sendMode {
		if initialPrompt != "" {
			return errors.New(trioUsage)
		}
		if strings.TrimSpace(*verifySID) != "" {
			return errors.New("ERR_CONFLICTING_FLAGS: --send and --verify cannot be combined")
		}
		if *resetIdle && (explicitFlags["message"] || strings.TrimSpace(*sendMsg) != "") {
			return errors.New("ERR_CONFLICTING_FLAGS: --message and --reset-idle are mutually exclusive")
		}
		if *dryRun {
			return errors.New("--dry-run cannot be combined with --send")
		}
		return runExternalTrioSend(*stateDir, *session, *sendTo, *sendMsg, *resetIdle)
	}
	if strings.TrimSpace(*verifySID) != "" {
		if initialPrompt != "" {
			return errors.New(trioUsage)
		}
		return runTrioVerifyLiveWithState(*stateDir, strings.TrimSpace(*verifySID), *asJSON)
	}
	// A managed seat must never re-enter the launcher's hop-zero path.
	if !*dryRun && initialPrompt != "" && (os.Getenv("TONGTOU_SEAT") != "" || os.Getenv("TONGTOU_BUS_SESSION") != "") {
		return errors.New("ERR_NESTED_DISPATCH_FORBIDDEN: use peer --to for a managed seat")
	}
	if *pick && interactiveTerminal(os.Stdin) && interactiveTerminal(os.Stdout) {
		if l, a, b, perr := interactivePickTrioSeats(*lead, *depA, *depB); perr == nil {
			*lead, *depA, *depB = l, a, b
			explicitFlags["lead"], explicitFlags["deputy-a"], explicitFlags["deputy-b"] = true, true, true
		}
	}

	plan, err := buildTrioPlan(*backend, *session, *worktree, *lead, *depA, *depB)
	if err != nil {
		return err
	}
	plan.Title = strings.TrimSpace(*winTitle)
	contMode := *contLong || *contShort
	reusedLive := false
	if contMode {
		var cerr error
		reusedLive, cerr = applyContinueToPlanWithOpts(*stateDir, &plan, trioContinueOpts{
			ExplicitSession: explicitFlags["session"],
			ExplicitLead:    explicitFlags["lead"],
			ExplicitDepA:    explicitFlags["deputy-a"],
			ExplicitDepB:    explicitFlags["deputy-b"],
		})
		if cerr != nil {
			return cerr
		}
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

	// If any requested CLI is missing on an interactive terminal, offer the universal lineup picker automatically!
	if !*pick && interactiveTerminal(os.Stdin) && interactiveTerminal(os.Stdout) {
		missing := false
		for _, p := range plan.Panes {
			if !p.Installed {
				missing = true
			}
		}
		if missing {
			if l, a, b, perr := interactivePickTrioSeats(*lead, *depA, *depB); perr == nil {
				if p2, err2 := buildTrioPlan(*backend, plan.Session, *worktree, l, a, b); err2 == nil {
					plan = p2
				}
			}
		}
	}

	for _, p := range plan.Panes {
		if !p.Installed {
			return fmt.Errorf("missing CLI %q for %s; install manually (%s) or run 'tongtou trio --pick' to choose installed CLIs", p.CLI, p.Role, p.InstallCommand)
		}
	}

	if *autonomous && !*dryRun {
		if _, err := saveAutonomousPrefWithState(*stateDir, plan.Worktree, true, "cli-trio"); err != nil {
			return fmt.Errorf("persist autonomous preference: %w", err)
		}
	}
	if plan.Backend != "tmux" || !reusedLive {
		defer plan.removeUnpublishedRosters(*stateDir)
		if err := plan.prepareRosters(*stateDir, *rawMode, initialPrompt); err != nil {
			return err
		}
	}
	if *stateDir != "" && plan.rosterStateDir == "" {
		plan.rosterStateDir, err = resolveStateDir(*stateDir)
		if err != nil {
			return err
		}
	}
	if plan.Backend == "iterm2" {
		return launchITerm2NativeTrio(plan, *stateDir, *rawMode, contMode, reusedLive, initialPrompt)
	}
	return launchTmuxTrio(plan, *stateDir, *rawMode, contMode, reusedLive, initialPrompt)
}

// preparePerSeatQuotaTmux creates a dedicated 1-pane tmux session for a seat with
// immutable @tongtou_session watermarks and a live 10-second bottom quota status bar.
func preparePerSeatQuotaTmux(tmuxPath, parentSession, subSession, worktree string, pane trioPanePlan, deferLaunch bool) error {
	args := []string{"new-session", "-d", "-s", subSession, "-c", worktree}
	if !deferLaunch {
		args = append(args, pane.Command)
	}
	out, err := exec.Command(tmuxPath, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux seat %s init failed: %s", pane.Role, strings.TrimSpace(string(out)))
	}
	selfQ := shellSingleQuote(selfBinaryPath())
	_, modeBadge := trioSeatDefaultArgs(pane.CLI)
	since := fmt.Sprintf("%d", time.Now().Unix())
	leftFmt := fmt.Sprintf("#(%s bus quota-line --tmux --seat %s --worktree %s --since %s)",
		selfQ, shellSingleQuote(pane.CLI), shellSingleQuote(worktree), since)
	rightFmt := fmt.Sprintf("#[fg=#94a3b8]%s ", modeBadge)
	projName := filepath.Base(worktree)
	if projName == "" || projName == "." || projName == "/" {
		projName = "tongtou"
	}
	opts := [][2]string{
		{"@tongtou_session", parentSession},
		{"@tongtou_role", pane.Role},
		{"@tongtou_worktree", worktree},
		{"set-titles", "on"},
		{"set-titles-string", projName + " · " + modeBadge},
		{"status", "on"},
		{"status-position", "bottom"},
		{"status-interval", "10"},
		{"mouse", "on"},
		{"status-style", "bg=#141722,fg=#cbd5e1"},
		{"window-status-format", ""},
		{"window-status-current-format", ""},
		{"status-left-length", "110"},
		{"status-right-length", "48"},
		{"status-left", leftFmt},
		{"status-right", rightFmt},
	}
	for _, kv := range opts {
		if out, err := exec.Command(tmuxPath, "set-option", "-t", tmuxExactPaneTarget(subSession), kv[0], kv[1]).CombinedOutput(); err != nil && strings.HasPrefix(kv[0], "@tongtou_") {
			_ = exec.Command(tmuxPath, "kill-session", "-t", "="+subSession).Run()
			return fmt.Errorf("tmux %s watermark %s: %w (%s)", pane.Role, kv[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func launchITerm2NativeTrio(plan trioPlan, stateDirOverride string, rawMode, contMode, reusedLive bool, initialPrompt string) error {
	uuid := detectITermSessionUUID()
	if uuid == "" {
		return errors.New("native iTerm2 session not detected; open a fresh iTerm2 tab or pass --backend tmux")
	}
	canTmux := plan.TmuxInstalled && plan.TmuxPath != "" && !strings.ContainsAny(plan.TmuxPath, " \"'")
	if !canTmux {
		return errors.New("iTerm2 3-pane coordination requires tmux (brew install tmux), or use 'tongtou web'")
	}
	// Verify current iTerm2 tab is a single unsplit pane BEFORE creating or touching any tmux session.
	if err := checkITerm2TabSinglePane(uuid); err != nil {
		return err
	}

	setup := newITermSetup(plan, stateDirOverride, contMode)
	defer setup.rollback()
	rightTopExec, err := setup.prepare(1)
	if err != nil {
		return err
	}
	rightBotExec, err := setup.prepare(2)
	if err != nil {
		return err
	}
	if _, err = setup.prepare(0); err != nil {
		return err
	}
	if err = splitITermSeats(uuid, rightTopExec, rightBotExec); err != nil {
		return err
	}
	if err = waitAndLaunchTmuxSeats(plan.TmuxPath, setup.deputies); err != nil {
		return err
	}
	pending, err := setup.startLead(rawMode, initialPrompt)
	if err != nil {
		return err
	}
	if err = setup.publish(); err != nil {
		return err
	}
	sessLead := setup.targets["lead"]
	showITermTitle(plan)
	if err := deliverTrioLead(plan, stateDirOverride, sessLead, pending); err != nil {
		return err
	}
	checks, verifyErr := runTrioVerifyLiveReport(stateDirOverride, plan.Session, false)
	if verifyErr != nil || (!contMode && !rawMode && strings.TrimSpace(initialPrompt) == "") {
		fmt.Fprintln(os.Stdout, formatTrioStartupBanner(plan, checks, nil))
	}
	return attachTmuxSession(plan.TmuxPath, sessLead)
}

func splitITermSeats(uuid, rightTopExec, rightBotExec string) error {
	cmdRightTop := appleScriptEscape(rightTopExec)
	cmdRightBot := appleScriptEscape(rightBotExec)

	script := fmt.Sprintf(`tell application "iTerm2"
	repeat with w in windows
		repeat with t in tabs of w
			repeat with s in sessions of t
				if unique ID of s is "%s" then
					if (count of sessions of t) > 1 then
						error "ALREADY_SPLIT"
					end if
					tell s
						set rightTop to (split vertically with same profile command "%s")
					end tell
					tell rightTop
						set rightBot to (split horizontally with same profile command "%s")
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
	return nil
}

func showITermTitle(plan trioPlan) {
	projTitle := plan.Title
	if projTitle == "" {
		projTitle = filepath.Base(plan.Worktree)
	}
	if projTitle != "" && projTitle != "." && projTitle != "/" {
		projTitle = strings.NewReplacer("\x1b", "", "\a", "", "\n", " ", "\r", " ").Replace(projTitle)
		fmt.Fprintf(os.Stdout, "\033]1;%s · 三席\007\033]2;%s · Tongtou Trio\007", projTitle, projTitle)
	}
}

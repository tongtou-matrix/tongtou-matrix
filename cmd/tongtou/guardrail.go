package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	guardrailPhraseDenies = []struct {
		needle string
		reason string
	}{
		{"rm -rf", "destructive rm -rf"},
		{"| sh", "piped shell execution"},
		{"| bash", "piped bash execution"},
		{"git push", "git push requires human"},
		{"git reset", "git reset requires human"},
		{"git clean", "git clean requires human"},
		{"git rebase", "git rebase requires human"},
		{"git commit", "git commit requires human"},
		{"git add", "git add requires human"},
		{"tmux kill-session", "tmux kill-session blocked"},
		{"kill -9", "forced kill -9 blocked"},
		{"trust this folder", "folder trust prompt requires human"},
		{"do you trust", "trust prompt requires human"},
		{"sign in", "sign-in prompt requires human"},
		{"log in", "login prompt requires human"},
		{"oauth", "oauth flow requires human"},
		{"api key", "API key prompt requires human"},
		{"token", "token/credential reference requires human"},
		{".env", ".env access requires human"},
		{"drop table", "destructive SQL drop table"},
		{"production", "production environment reference"},
		{"生产库", "production database reference"},
		{"billing", "billing action requires human"},
		{"付费", "paid/billing action requires human"},
	}

	guardrailWordDenies = []struct {
		re     *regexp.Regexp
		reason string
	}{
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])sudo($|[^a-z0-9_])`), "privileged sudo command"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])chmod($|[^a-z0-9_])`), "permission change chmod"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])chown($|[^a-z0-9_])`), "ownership change chown"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])curl($|[^a-z0-9_])`), "network fetch curl"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])wget($|[^a-z0-9_])`), "network fetch wget"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])ssh($|[^a-z0-9_])`), "remote ssh command"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])docker($|[^a-z0-9_])`), "container command docker"},
		{regexp.MustCompile(`(?i)(^|[^a-z0-9_])kubectl($|[^a-z0-9_])`), "cluster command kubectl"},
	}

	compoundShellOps = []string{"&&", "||", ";", "|", ">", "$(", "`"}

	alwaysAllowPhrases = []string{"don't ask again", "dont ask again", "allow always", "以后都允许"}

	safeReadOnlyPrefixes = []string{
		"git status",
		"git diff",
		"git log",
		"go test",
		"gofmt",
		"ls",
		"rg",
		"grep",
		"cat",
		"head",
		"tail",
	}
)

// checkGuardrailDeny enforces the hard deny-list for destructive commands, git mutations,
// trust/auth flows, secrets, production references, and billing prompts.
func checkGuardrailDeny(text string) (bool, string) {
	low := strings.ToLower(normalizeScreenText(text))
	for _, item := range guardrailPhraseDenies {
		if strings.Contains(low, item.needle) {
			return true, item.reason
		}
	}
	for _, item := range guardrailWordDenies {
		if item.re.MatchString(low) {
			return true, item.reason
		}
	}
	return false, ""
}

func containsAlwaysAllowPhrase(s string) bool {
	low := strings.ToLower(s)
	for _, p := range alwaysAllowPhrases {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

func containsCompoundShellOp(s string) bool {
	for _, op := range compoundShellOps {
		if strings.Contains(s, op) {
			return true
		}
	}
	return false
}

func stripCommandFraming(line string) string {
	s, _ := unwrapBoxFrame(line)
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "•●◆▸▪$ ")
	s = strings.TrimSpace(s)
	for _, pfx := range []string{"Bash(", "bash(", "Command:", "command:", "Run command:", "run command:", "Run:", "run:", "cmd:"} {
		if strings.HasPrefix(s, pfx) {
			s = strings.TrimSpace(strings.TrimPrefix(s, pfx))
			if strings.HasSuffix(pfx, "(") && strings.HasSuffix(s, ")") {
				s = strings.TrimSpace(strings.TrimSuffix(s, ")"))
			}
		}
	}
	return strings.TrimSpace(s)
}

func matchSafeReadOnlyCommand(cmd string) (string, bool) {
	if cmd == "" || containsCompoundShellOp(cmd) {
		return "", false
	}
	low := strings.ToLower(strings.TrimSpace(cmd))
	for _, pfx := range safeReadOnlyPrefixes {
		if low == pfx || strings.HasPrefix(low, pfx+" ") || strings.HasPrefix(low, pfx+"\t") {
			if pfx == "gofmt" {
				// Reject in-place write flag (-w).
				for _, tok := range strings.Fields(low)[1:] {
					if tok == "-w" || (strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && strings.ContainsRune(tok[1:], 'w')) {
						return "", false
					}
				}
			}
			return pfx, true
		}
	}
	return "", false
}

// evaluateSafeAutoApproval decides whether a confirmation prompt can be safely approved
// once under --autonomous mode. Never approves destructive/sensitive prompts, never picks
// option "2" or "always allow", never allows compound shell operators, and only supports
// strict Claude and Codex single-allow framing.
func evaluateSafeAutoApproval(cli, fullScreen string) (keySeq []string, reason string, ok bool) {
	clean := normalizeScreenText(fullScreen)
	if blocked, denyReason := checkGuardrailDeny(clean); blocked {
		return nil, "guardrail denied: " + denyReason, false
	}

	cli = strings.ToLower(strings.TrimSpace(cli))
	lines := strings.Split(clean, "\n")

	var promptLineIdx = -1
	var candidateKeys []string

	switch cli {
	case "claude":
		hasProceed := false
		hasSafeOne := false
		for i, raw := range lines {
			ln := strings.TrimSpace(raw)
			low := strings.ToLower(ln)
			if strings.Contains(low, "do you want to proceed?") {
				hasProceed = true
				if promptLineIdx < 0 {
					promptLineIdx = i
				}
			}
			if strings.Contains(low, "1. yes") {
				if containsAlwaysAllowPhrase(low) {
					return nil, "option 1 is persistent allow; refusing", false
				}
				hasSafeOne = true
			}
		}
		if !hasProceed || !hasSafeOne {
			if containsAlwaysAllowPhrase(clean) {
				return nil, "persistent allow prompt without safe single-allow option", false
			}
			return nil, "claude confirmation framing not matched", false
		}
		candidateKeys = []string{"1"}

	case "codex":
		hasSafeY := false
		for i, raw := range lines {
			ln := strings.TrimSpace(raw)
			low := strings.ToLower(ln)
			if strings.Contains(low, "yes, proceed (y)") {
				if containsAlwaysAllowPhrase(low) {
					return nil, "codex option is persistent allow; refusing", false
				}
				hasSafeY = true
				if promptLineIdx < 0 {
					promptLineIdx = i
				}
			}
		}
		if !hasSafeY {
			if containsAlwaysAllowPhrase(clean) {
				return nil, "persistent allow prompt without safe single-allow option", false
			}
			return nil, "codex confirmation framing not matched", false
		}
		candidateKeys = []string{"y", "Enter"}

	default:
		return nil, "auto-approval disabled for CLI " + cli, false
	}

	// Inspect command lines preceding the confirmation prompt.
	scanEnd := promptLineIdx
	if scanEnd <= 0 {
		scanEnd = len(lines)
	}
	scanStart := max(0, scanEnd-20)
	matchedCmd := ""
	for i := scanStart; i < scanEnd; i++ {
		cand := stripCommandFraming(lines[i])
		if cand == "" || isHorizontalSeparatorLine(cand) {
			continue
		}
		if containsCompoundShellOp(cand) {
			return nil, "compound shell operator blocked in command", false
		}
		if m, mok := matchSafeReadOnlyCommand(cand); mok {
			matchedCmd = m
		}
	}
	if matchedCmd == "" {
		return nil, "no whitelisted read-only/local-test command detected", false
	}
	return candidateKeys, "safe single-allow (" + cli + "): " + matchedCmd, true
}

// Per-Worktree Autonomous Preference Store (~/.tongtou/autonomous.json)

type autonomousPrefEntry struct {
	Enabled   bool      `json:"enabled"`
	Worktree  string    `json:"worktree"`
	AckNote   string    `json:"ack_note,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type autonomousPrefStore struct {
	Version   int                            `json:"version"`
	Worktrees map[string]autonomousPrefEntry `json:"worktrees"`
}

func canonicalWorktreeKey(worktree string) (string, error) {
	wt := strings.TrimSpace(worktree)
	if wt == "" {
		return "", errors.New("empty worktree path")
	}
	abs, err := filepath.Abs(wt)
	if err != nil {
		return "", err
	}
	if realPath, rerr := filepath.EvalSymlinks(abs); rerr == nil && realPath != "" {
		abs = realPath
	}
	return filepath.Clean(abs), nil
}

func autonomousPrefPath(stateDirOverride string) (string, error) {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return "", err
	}
	return filepath.Join(sdir, "autonomous.json"), nil
}

func readAutonomousPrefStore(p string) (autonomousPrefStore, error) {
	store := autonomousPrefStore{Version: 1, Worktrees: map[string]autonomousPrefEntry{}}
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return store, nil
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		return autonomousPrefStore{Version: 1, Worktrees: map[string]autonomousPrefEntry{}}, err
	}
	if store.Worktrees == nil {
		store.Worktrees = map[string]autonomousPrefEntry{}
	}
	if store.Version == 0 {
		store.Version = 1
	}
	return store, nil
}

func loadAutonomousPref(worktree string) (autonomousPrefEntry, bool, error) {
	return loadAutonomousPrefWithState("", worktree)
}

func loadAutonomousPrefWithState(stateDirOverride, worktree string) (autonomousPrefEntry, bool, error) {
	key, err := canonicalWorktreeKey(worktree)
	if err != nil {
		return autonomousPrefEntry{}, false, err
	}
	p, err := autonomousPrefPath(stateDirOverride)
	if err != nil {
		return autonomousPrefEntry{}, false, err
	}
	store, err := readAutonomousPrefStore(p)
	if err != nil {
		return autonomousPrefEntry{}, false, err
	}
	ent, ok := store.Worktrees[key]
	if !ok {
		return autonomousPrefEntry{Enabled: false, Worktree: key}, false, nil
	}
	return ent, true, nil
}

func saveAutonomousPref(worktree string, enabled bool, ackNote string) (autonomousPrefEntry, error) {
	return saveAutonomousPrefWithState("", worktree, enabled, ackNote)
}

func saveAutonomousPrefWithState(stateDirOverride, worktree string, enabled bool, ackNote string) (autonomousPrefEntry, error) {
	key, err := canonicalWorktreeKey(worktree)
	if err != nil {
		return autonomousPrefEntry{}, err
	}
	p, err := autonomousPrefPath(stateDirOverride)
	if err != nil {
		return autonomousPrefEntry{}, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return autonomousPrefEntry{}, err
	}
	unlock, lerr := acquireFileLock(filepath.Join(filepath.Dir(p), "autonomous.lock"), 5*time.Second)
	if lerr != nil {
		return autonomousPrefEntry{}, fmt.Errorf("lock autonomous prefs: %w", lerr)
	}
	defer unlock()
	store, err := readAutonomousPrefStore(p)
	if err != nil {
		store = autonomousPrefStore{Version: 1, Worktrees: map[string]autonomousPrefEntry{}}
	}
	ent := autonomousPrefEntry{
		Enabled:   enabled,
		Worktree:  key,
		AckNote:   strings.TrimSpace(ackNote),
		UpdatedAt: time.Now().UTC(),
	}
	store.Worktrees[key] = ent
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return autonomousPrefEntry{}, err
	}
	if err := writeAtomicFile(p, raw); err != nil {
		return autonomousPrefEntry{}, err
	}
	return ent, nil
}

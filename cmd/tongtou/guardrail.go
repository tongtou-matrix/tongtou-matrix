package main

import (
	"errors"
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

// Screen contents can explain a denial, never supply approval keys.
func evaluateSafeAutoApproval(_, screen string) ([]string, string, bool) {
	if blocked, reason := checkGuardrailDeny(screen); blocked {
		return nil, reason, false
	}
	return nil, manualApprovalDetail, false
}

// Per-Worktree Autonomous Preference Store (~/.tongtou/autonomous.json)

type autonomousPrefEntry struct {
	LegacyDowngraded bool      `json:"legacy_downgraded,omitempty"`
	MigrationNotice  string    `json:"migration_notice,omitempty"`
	Enabled          bool      `json:"enabled"`
	Worktree         string    `json:"worktree"`
	AckNote          string    `json:"ack_note,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type autonomousPrefStore struct {
	StopGeneration     uint64                         `json:"stop_generation,omitempty"`
	PrivilegedDisabled bool                           `json:"privileged_disabled,omitempty"`
	Version            int                            `json:"version"`
	Worktrees          map[string]autonomousPrefEntry `json:"worktrees"`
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

func loadAutonomousPref(worktree string) (autonomousPrefEntry, bool, error) {
	return loadAutonomousPrefWithState("", worktree)
}

func loadAutonomousPrefWithState(stateDirOverride, worktree string) (autonomousPrefEntry, bool, error) {
	ent, found, _, err := autonomousPreference(stateDirOverride, worktree)
	return ent, found, err
}

func saveAutonomousPref(worktree string, enabled bool, ackNote string) (autonomousPrefEntry, error) {
	return saveAutonomousPrefWithState("", worktree, enabled, ackNote)
}

func saveAutonomousPrefWithState(stateDirOverride, worktree string, enabled bool, ackNote string) (autonomousPrefEntry, error) {
	if enabled && isPrivilegedDisabledEnv() {
		return autonomousPrefEntry{}, errPrivilegedDisabled
	}
	key, err := canonicalWorktreeKey(worktree)
	if err != nil {
		return autonomousPrefEntry{}, err
	}
	store, err := updateAutonomousPrefs(stateDirOverride, func(store *autonomousPrefStore) {
		if enabled {
			store.PrivilegedDisabled = false
		}
		store.Worktrees[key] = autonomousPrefEntry{
			Enabled: enabled, Worktree: key, AckNote: strings.TrimSpace(ackNote), UpdatedAt: time.Now().UTC(),
		}
	})
	if err != nil {
		return autonomousPrefEntry{}, err
	}
	return store.Worktrees[key], nil
}

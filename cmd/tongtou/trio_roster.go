package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Immutable once published. A failed passive start signals fallback via a
// launch-specific marker, never by editing the manifest or a seat lease.
type trioRosterInfo struct {
	RosterMode string `json:"roster_mode,omitempty"`
	RosterID   string `json:"roster_id,omitempty"`
}

func trioStateFlag(dir string) string {
	if dir == "" {
		return ""
	}
	return " --state-dir " + shellSingleQuote(dir)
}

func buildTrioRoster(dir, role string) string {
	return buildTrioMeshLine(dir, role) + " Only when assigned an implementation task with actual write access, " +
		"edit affected source modules incrementally in place (no fragment-only or manual coding handoffs) " +
		"and report actual checks; in discussion, review, read-only, or unauthorized turns, do not edit files or claim writes."
}

func buildTrioMeshLine(dir, role string) string {
	var peers []string
	for _, other := range []string{"lead", "deputy_a", "deputy_b"} {
		if role != other {
			peers = append(peers, other)
		}
	}
	return fmt.Sprintf("[Peer Mesh] Teammates: %s. For a user request: %s peer%s --to <teammate> [--wait-reply] [--timeout 2m] \"<message>\". On an inbound dispatch use its reply command only.",
		strings.Join(peers, ", "), shellSingleQuote(selfBinaryPath()), trioStateFlag(dir))
}

func passiveRosterArgs(cli, roster string) []string {
	switch cli {
	case "grok":
		return []string{"--rules", roster}
	case "codex":
		return []string{"-c", "developer_instructions=" + strconv.Quote(roster)}
	case "claude":
		return []string{"--append-system-prompt", roster}
	}
	return nil
}

// Never copy private instructions into argv or silently shadow configured ones.
func codexHasInstructions(worktree string) bool {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return true
		}
		home = filepath.Join(user, ".codex")
	}
	dirs := []string{home}
	for dir := worktree; dir != "" && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		dirs = append(dirs, filepath.Join(dir, ".codex"))
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, "config.toml")
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return true
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return true
		}
		for _, line := range strings.Split(string(data), "\n") {
			key, _, found := strings.Cut(line, "=")
			if found && !strings.HasPrefix(strings.TrimSpace(key), "#") && strings.Contains(key, "developer_instructions") {
				return true
			}
		}
	}
	return false
}

// Only retry an immediate startup error. Never replay a prompt or restart
// an interactive session on normal exit, signal or late failure.
func passiveSeatCommand(base string, args []string, path string) string {
	notice := shellSingleQuote("Tier-1 启动拒参，已回退 Tier-2；首问不保证发现队友，首次受控消息携带花名册 " + path)
	marker := shellSingleQuote(path + ".fallback")
	body := fmt.Sprintf(`if [ -f %[1]s ]; then exec %[2]s; fi; `+
		`started=$(date +%%s); %[3]s; rc=$?; `+
		`case "$rc" in 1|2|64) if [ $(($(date +%%s)-started)) -le 5 ]; then `+
		`(umask 077; set -C; : > %[1]s) || exit 1; printf '%%s\n' %[4]s >&2; `+
		`exec %[2]s; fi;; esac; exit "$rc"`, marker, base, formatShellArgs(base, args), notice)
	return "/bin/sh -c " + shellSingleQuote(body)
}

func (plan *trioPlan) prepareRosters(dir string, raw bool, task string) error {
	root, err := resolveStateDir(dir)
	if err != nil {
		return err
	}
	if dir != "" {
		plan.rosterStateDir = root
	}
	folder := filepath.Join(root, "trio")
	if err := privateDirectory(folder); err != nil {
		return err
	}
	for i := range plan.Panes {
		p := &plan.Panes[i]
		switch {
		case raw:
			p.RosterMode = "raw"
			continue
		case p.Role == "lead" && strings.TrimSpace(task) != "":
			p.RosterMode = "brief"
			continue
		}
		roster := buildTrioRoster(plan.rosterStateDir, p.Role)
		p.RosterID = rand.Text()
		path := filepath.Join(folder, p.RosterID+".roster")
		if err = writeAtomicFile(path, []byte(roster)); err != nil {
			return err
		}
		args := passiveRosterArgs(p.CLI, roster)
		if args == nil || (p.CLI == "codex" && codexHasInstructions(plan.Worktree)) {
			p.RosterMode = "tier2"
			fmt.Fprintf(os.Stderr, "%s (%s) Tier-2 首问不保证发现队友，首次受控消息携带花名册 %q\n", p.Role, p.CLI, path)
			continue
		}
		p.RosterMode = "tier1"
		p.Command = passiveSeatCommand(p.Command, args, path)
	}
	return nil
}

func trioDispatchRoster(dir string, m trioSessionManifest, role string) (string, bool, error) {
	for _, p := range m.Panes {
		if p.Role != role {
			continue
		}
		if p.RosterMode == "raw" {
			return "", false, nil
		}
		root, err := resolveStateDir(dir)
		if err != nil {
			return "", false, err
		}
		if dir != "" {
			dir = root
		}
		roster := buildTrioRoster(dir, role)
		switch p.RosterMode {
		case "brief":
			return roster, false, nil
		case "tier2":
			return roster, true, nil
		case "tier1":
			if !validTrioSessionRe.MatchString(p.RosterID) {
				return "", false, errors.New("invalid roster identity")
			}
			_, err := os.Lstat(filepath.Join(root, "trio", p.RosterID+".roster.fallback"))
			if os.IsNotExist(err) {
				return roster, false, nil
			}
			return roster, true, err
		case "":
			return roster, true, nil // A legacy manifest cannot attest to passive delivery.
		}
	}
	return "", false, errors.New("invalid roster role or mode")
}

// Never unlink a roster belonging to a previous launch or a live manifest.
func (plan *trioPlan) removeUnpublishedRosters(dir string) {
	root, err := resolveStateDir(dir)
	if err != nil {
		return
	}
	m, _ := loadTrioManifestFromState(dir, plan.Session)
	for _, p := range plan.Panes {
		if p.RosterID == "" || p.RosterID == trioTargetPane(m, p.Role).RosterID {
			continue
		}
		path := filepath.Join(root, "trio", p.RosterID+".roster")
		_ = os.Remove(path)
		_ = os.Remove(path + ".fallback")
	}
}

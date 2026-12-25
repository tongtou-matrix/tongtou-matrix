package main

import (
	"context"
	"strings"
	"sync"
	"time"
)

const cliSubTTL = 120 * time.Second

type cliSubSnap struct {
	status string
	at     time.Time
}

var (
	cliSubMu    sync.Mutex
	cliSubCache = map[string]cliSubSnap{}
	cliSubNow   = time.Now
)

func readCLISubSnapshot(name string) (string, bool) {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	snap, ok := cliSubCache[name]
	if !ok || snap.at.IsZero() || cliSubNow().Sub(snap.at) >= cliSubTTL || snap.status == "" {
		return "", false
	}
	return snap.status, true
}

func writeCLISubSnapshot(name, status string) {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	cliSubCache[name] = cliSubSnap{status: status, at: cliSubNow()}
}

func resetCLISubSnapshots() {
	cliSubMu.Lock()
	cliSubCache = map[string]cliSubSnap{}
	cliSubMu.Unlock()
}

func cliSnapshotAllows(name string) bool {
	st, ok := readCLISubSnapshot(name)
	if !ok {
		return false
	}
	switch name {
	case "agy":
		return st == "agy_signed_in" || st == "agy_builtin"
	case "agy-claude":
		return st == "agy_builtin"
	case "claude":
		return st == "verified"
	default:
		return false
	}
}

func storeAGYProbeStatus(status string) string {
	switch status {
	case "verified", "agy_builtin":
		writeCLISubSnapshot("agy", "agy_signed_in")
		writeCLISubSnapshot("agy-claude", "agy_builtin")
		return "agy_builtin"
	case "agy_signed_in":
		writeCLISubSnapshot("agy", "agy_signed_in")
		writeCLISubSnapshot("agy-claude", "unverified")
		return "agy_signed_in"
	default:
		if status == "" {
			status = "unverified"
		}
		writeCLISubSnapshot("agy", "unverified")
		writeCLISubSnapshot("agy-claude", "unverified")
		return status
	}
}

func refreshClaudeStatus(ctx context.Context, worktree string) string {
	if blocked := claudeLocalBlock(worktree); blocked != "" {
		writeCLISubSnapshot("claude", blocked)
		return blocked
	}
	var status string
	withCLIProbeScope(ctx, worktree, "", func() {
		status = bladeClaudeSubProbe()
	})
	if status == "" {
		status = "unverified"
	}
	writeCLISubSnapshot("claude", status)
	return status
}

func refreshAGYStatus(ctx context.Context, tier string) string {
	var status string
	withCLIProbeScope(ctx, "", tier, func() {
		status = bladeAGYSubProbe()
	})
	return storeAGYProbeStatus(status)
}

func refreshOfficialCLISnapshots(ctx context.Context, tier string) {
	refreshClaudeStatus(ctx, "")
	refreshAGYStatus(ctx, tier)
}

func agyTierFromModel(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "claude-opus-"):
		return "opus"
	case strings.Contains(m, "claude-sonnet-"):
		return "sonnet"
	default:
		return ""
	}
}

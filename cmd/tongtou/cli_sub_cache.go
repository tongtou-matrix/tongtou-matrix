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
	if name == "agy-claude" {
		if sonnet, ok := readCLISubSnapshot("agy-claude:sonnet"); ok && sonnet == "agy_builtin" {
			return true
		}
	}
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
		writeCLISubSnapshot("agy-claude:sonnet", "agy_builtin")
		writeCLISubSnapshot("agy-claude:opus", "agy_builtin")
		writeCLISubSnapshot("agy-claude", "agy_builtin")
		return "agy_builtin"
	case "agy_signed_in":
		writeCLISubSnapshot("agy", "agy_signed_in")
		return "agy_signed_in"
	default:
		if status == "" {
			status = "unverified"
		}
		writeCLISubSnapshot("agy", "unverified")
		return status
	}
}

func applyAGYModelTiers(sonnet, opus bool, tier string) string {
	writeCLISubSnapshot("agy", "agy_signed_in")
	writeTier := func(name string, ok bool) {
		state := "unverified"
		if ok {
			state = "agy_builtin"
		}
		writeCLISubSnapshot(name, state)
	}
	if tier == "" || tier == "sonnet" {
		writeTier("agy-claude:sonnet", sonnet)
	}
	if tier == "" || tier == "opus" {
		writeTier("agy-claude:opus", opus)
	}
	want := tier
	if want == "" {
		want = "sonnet"
	}
	if (want == "sonnet" && sonnet) || (want == "opus" && opus) {
		return "agy_builtin"
	}
	return "agy_signed_in"
}

func refreshClaudeStatus(ctx context.Context, worktree string) string {
	if blocked := claudeLocalBlock(worktree); blocked != "" {
		writeCLISubSnapshot("claude", blocked)
		return blocked
	}
	status := bladeClaudeSubProbe(ctx, worktree)
	if status == "" {
		status = "unverified"
	}
	writeCLISubSnapshot("claude", status)
	return status
}

func refreshAGYStatus(ctx context.Context, workdir, tier string) string {
	status := bladeAGYSubProbe(ctx, workdir, tier)
	if status == "verified" {
		return storeAGYProbeStatus(status)
	}
	return status
}

func refreshOfficialCLISnapshots(ctx context.Context, tier string) {
	refreshClaudeStatus(ctx, "")
	refreshAGYStatus(ctx, "", tier)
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

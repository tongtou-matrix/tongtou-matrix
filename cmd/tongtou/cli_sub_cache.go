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
	cliSubMu           sync.Mutex
	cliSubCache        = map[string]cliSubSnap{}
	agyVerifiedModels  = map[string]string{}
	cliSubNow          = time.Now
	cliSubSeq          uint64
	agyCommittedSeq    uint64
	claudeCommittedSeq uint64
)

var agyEffortSuffixes = []string{"xhigh", "medium", "high", "low", "max"}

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
	agyVerifiedModels = map[string]string{}
	cliSubMu.Unlock()
}

func beginCLISubOp() uint64 {
	cliSubMu.Lock()
	cliSubSeq++
	op := cliSubSeq
	cliSubMu.Unlock()
	return op
}

func commitClaudeStatus(op uint64, status string) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	if op < claudeCommittedSeq {
		return false
	}
	claudeCommittedSeq = op
	cliSubCache["claude"] = cliSubSnap{status: status, at: cliSubNow()}
	return true
}

func commitAGY(op uint64, apply func()) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	if op < agyCommittedSeq {
		return false
	}
	agyCommittedSeq = op
	apply()
	return true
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

func agySplitEffort(id string) (string, string) {
	for _, eff := range agyEffortSuffixes {
		sfx := "-" + eff
		if strings.HasSuffix(id, sfx) {
			return strings.TrimSuffix(id, sfx), eff
		}
	}
	return id, ""
}

func agyFamilyPresent(listed map[string]bool, base string) bool {
	if listed[base] {
		return true
	}
	for _, eff := range agyEffortSuffixes {
		if listed[base+"-"+eff] {
			return true
		}
	}
	return false
}

func agyTargetPresent(listed map[string]bool, target string) bool {
	if target == "" || !agyClaudeModelRE.MatchString(target) {
		return false
	}
	if listed[target] {
		return true
	}
	if _, eff := agySplitEffort(target); eff != "" {
		return false
	}
	return agyFamilyPresent(listed, target)
}

func setAGYTierLocked(name string, ok bool) {
	state := "unverified"
	if ok {
		state = "agy_builtin"
	}
	cliSubCache[name] = cliSubSnap{status: state, at: cliSubNow()}
}

func noteAGYModelLocked(id, state string) {
	if !agyClaudeModelRE.MatchString(id) {
		return
	}
	if agyVerifiedModels == nil {
		agyVerifiedModels = map[string]string{}
	}
	agyVerifiedModels[id] = state
}

func noteAGYTargetLocked(target, state string, listed map[string]bool) {
	noteAGYModelLocked(target, state)
	if _, eff := agySplitEffort(target); eff != "" {
		return
	}
	for _, eff := range agyEffortSuffixes {
		id := target + "-" + eff
		if state == "agy_builtin" && listed[id] {
			noteAGYModelLocked(id, state)
			continue
		}
		if state != "agy_builtin" {
			noteAGYModelLocked(id, "unverified")
		}
	}
}

func invalidateAGYLocked() {
	now := cliSubNow()
	for _, name := range []string{"agy", "agy-claude", "agy-claude:sonnet", "agy-claude:opus"} {
		cliSubCache[name] = cliSubSnap{status: "unverified", at: now}
	}
	agyVerifiedModels = map[string]string{}
}

func failAGYModelsLocked(target string) string {
	cliSubCache["agy"] = cliSubSnap{status: "agy_signed_in", at: cliSubNow()}
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		setAGYTierLocked("agy-claude:sonnet", false)
		setAGYTierLocked("agy-claude:opus", false)
		setAGYTierLocked("agy-claude", false)
		agyVerifiedModels = map[string]string{}
		return "agy_signed_in"
	}
	base, _ := agySplitEffort(target)
	if base == agyDefaultSonnetModel {
		setAGYTierLocked("agy-claude:sonnet", false)
		setAGYTierLocked("agy-claude", false)
	} else if base == agyDefaultOpusModel {
		setAGYTierLocked("agy-claude:opus", false)
	}
	noteAGYTargetLocked(target, "unverified", nil)
	return "unverified"
}

func publishAGYModelsLocked(target string, listed map[string]bool) string {
	cliSubCache["agy"] = cliSubSnap{status: "agy_signed_in", at: cliSubNow()}
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		sonnetOK := agyFamilyPresent(listed, agyDefaultSonnetModel)
		opusOK := agyFamilyPresent(listed, agyDefaultOpusModel)
		setAGYTierLocked("agy-claude:sonnet", sonnetOK)
		setAGYTierLocked("agy-claude:opus", opusOK)
		setAGYTierLocked("agy-claude", sonnetOK)
		agyVerifiedModels = map[string]string{}
		for id := range listed {
			base, _ := agySplitEffort(id)
			if base == agyDefaultSonnetModel || base == agyDefaultOpusModel {
				agyVerifiedModels[id] = "agy_builtin"
			}
		}
		if sonnetOK {
			return "agy_builtin"
		}
		return "agy_signed_in"
	}
	ok := agyTargetPresent(listed, target)
	base, _ := agySplitEffort(target)
	state := "unverified"
	if ok {
		state = "agy_builtin"
	}
	if base == agyDefaultSonnetModel {
		setAGYTierLocked("agy-claude:sonnet", ok)
		setAGYTierLocked("agy-claude", ok)
	} else if base == agyDefaultOpusModel {
		setAGYTierLocked("agy-claude:opus", ok)
	}
	noteAGYTargetLocked(target, state, listed)
	if ok {
		return "agy_builtin"
	}
	return "unverified"
}

func agyObserved(target string) string {
	target = strings.ToLower(strings.TrimSpace(target))
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	if target == "" {
		if snap := cliSubCache["agy-claude:sonnet"]; snap.status == "agy_builtin" {
			return "agy_builtin"
		}
		if snap := cliSubCache["agy"]; snap.status != "" {
			return snap.status
		}
		return "unverified"
	}
	if agyVerifiedModels[target] == "agy_builtin" {
		return "agy_builtin"
	}
	if _, eff := agySplitEffort(target); eff == "" {
		for _, e := range agyEffortSuffixes {
			if agyVerifiedModels[target+"-"+e] == "agy_builtin" {
				return "agy_builtin"
			}
		}
	}
	return "unverified"
}

func refreshClaudeStatus(ctx context.Context, worktree string) string {
	op := beginCLISubOp()
	status := ""
	if blocked := claudeLocalBlock(worktree); blocked != "" {
		status = blocked
	} else {
		status = bladeClaudeSubProbe(ctx, worktree)
		if status == "" {
			status = "unverified"
		}
	}
	if !commitClaudeStatus(op, status) {
		if st, ok := readCLISubSnapshot("claude"); ok {
			return st
		}
		return "unverified"
	}
	return status
}

func refreshAGYStatus(ctx context.Context, workdir, targetModel string) string {
	status := bladeAGYSubProbe(ctx, workdir, targetModel)
	if status == "verified" {
		return storeAGYProbeStatus(status)
	}
	return status
}

func refreshOfficialCLISnapshots(ctx context.Context, targetModel string) {
	refreshClaudeStatus(ctx, "")
	refreshAGYStatus(ctx, "", targetModel)
}

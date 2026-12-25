package main

import (
	"context"
	"path/filepath"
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
	agyVerifiedModels  = map[string]time.Time{}
	cliSubNow          = time.Now
	cliSubSeq          uint64
	agyLoginSeq        uint64
	agySonnetSeq       uint64
	agyOpusSeq         uint64
	claudeCommittedSeq = map[string]uint64{}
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
	agyVerifiedModels = map[string]time.Time{}
	claudeCommittedSeq = map[string]uint64{}
	agyLoginSeq, agySonnetSeq, agyOpusSeq = 0, 0, 0
	cliSubMu.Unlock()
}

func beginCLISubOp() uint64 {
	cliSubMu.Lock()
	cliSubSeq++
	op := cliSubSeq
	cliSubMu.Unlock()
	return op
}

func claudeCacheKey(worktree string) string {
	worktree = strings.TrimSpace(worktree)
	if worktree == "" {
		return "claude"
	}
	if abs, err := filepath.Abs(worktree); err == nil {
		worktree = filepath.Clean(abs)
	}
	return "claude@" + worktree
}

func commitClaudeStatus(op uint64, key, status string) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	if op < claudeCommittedSeq[key] {
		return false
	}
	claudeCommittedSeq[key] = op
	cliSubCache[key] = cliSubSnap{status: status, at: cliSubNow()}
	return true
}

// commitAGYLane publishes one lane. "all" is login failure or a full rescan.
// A single tier cannot block the other tier.
func commitAGYLane(op uint64, lane string, apply func()) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	switch lane {
	case "all":
		if op < agyLoginSeq || op < agySonnetSeq || op < agyOpusSeq {
			return false
		}
		agyLoginSeq, agySonnetSeq, agyOpusSeq = op, op, op
	case "sonnet":
		if op < agyLoginSeq || op < agySonnetSeq {
			return false
		}
		agySonnetSeq = op
	case "opus":
		if op < agyLoginSeq || op < agyOpusSeq {
			return false
		}
		agyOpusSeq = op
	default:
		if op < agyLoginSeq {
			return false
		}
	}
	apply()
	return true
}

func agyCommitLane(target string) string {
	if target == "" {
		return "all"
	}
	base, _ := agySplitEffort(target)
	switch base {
	case agyDefaultSonnetModel:
		return "sonnet"
	case agyDefaultOpusModel:
		return "opus"
	default:
		return "model"
	}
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
	if state != "agy_builtin" {
		delete(agyVerifiedModels, id)
		return
	}
	agyVerifiedModels[id] = cliSubNow()
}

func agyModelVerified(id string) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	at, ok := agyVerifiedModels[strings.ToLower(strings.TrimSpace(id))]
	return ok && !at.IsZero() && cliSubNow().Sub(at) < cliSubTTL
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
	agyVerifiedModels = map[string]time.Time{}
}

func failAGYModelsLocked(target string) string {
	cliSubCache["agy"] = cliSubSnap{status: "agy_signed_in", at: cliSubNow()}
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		setAGYTierLocked("agy-claude:sonnet", false)
		setAGYTierLocked("agy-claude:opus", false)
		setAGYTierLocked("agy-claude", false)
		agyVerifiedModels = map[string]time.Time{}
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
		agyVerifiedModels = map[string]time.Time{}
		now := cliSubNow()
		for id := range listed {
			base, _ := agySplitEffort(id)
			if base == agyDefaultSonnetModel || base == agyDefaultOpusModel {
				agyVerifiedModels[id] = now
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

func agyProbeVerdict(target string, listed map[string]bool) string {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		if agyFamilyPresent(listed, agyDefaultSonnetModel) {
			return "agy_builtin"
		}
		return "agy_signed_in"
	}
	if agyTargetPresent(listed, target) {
		return "agy_builtin"
	}
	return "unverified"
}

func refreshClaudeStatus(ctx context.Context, worktree string) string {
	op := beginCLISubOp()
	key := claudeCacheKey(worktree)
	status := "unverified"
	if ctx != nil && ctx.Err() != nil {
		status = "unverified"
	} else if blocked := claudeLocalBlock(worktree); blocked != "" {
		status = blocked
	} else {
		status = bladeClaudeSubProbe(ctx, worktree)
		if status == "" {
			status = "unverified"
		}
	}
	if !commitClaudeStatus(op, key, status) && status == "verified" {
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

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
	agyCommittedSeq    = map[string]uint64{}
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
	agyCommittedSeq = map[string]uint64{}
	agyLoginSeq = 0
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

func agyAdvance(key string, op uint64) {
	if op >= agyCommittedSeq[key] {
		agyCommittedSeq[key] = op
	}
}

func agyTierAllowed(op uint64, key string) bool {
	return op >= agyLoginSeq && op >= agyCommittedSeq[key]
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

func agyDropFamilyLocked(op uint64, base string, listed map[string]bool, keep bool) {
	now := cliSubNow()
	var drop []string
	for id := range agyVerifiedModels {
		got, _ := agySplitEffort(id)
		if got != base {
			continue
		}
		if keep && listed[id] {
			agyAdvance("model:"+id, op)
			agyVerifiedModels[id] = now
			continue
		}
		drop = append(drop, id)
	}
	for _, id := range drop {
		agyAdvance("model:"+id, op)
		delete(agyVerifiedModels, id)
	}
	if !keep || listed == nil {
		return
	}
	for id := range listed {
		got, _ := agySplitEffort(id)
		if got != base || op < agyCommittedSeq["model:"+id] {
			continue
		}
		agyCommittedSeq["model:"+id] = op
		agyVerifiedModels[id] = now
	}
}

func applyAGYLoginFailure(op uint64) {
	if op >= agyLoginSeq {
		agyLoginSeq = op
		cliSubCache["agy"] = cliSubSnap{status: "unverified", at: cliSubNow()}
	}
	if agyTierAllowed(op, "agy-claude:sonnet") {
		agyCommittedSeq["agy-claude:sonnet"] = op
		setAGYTierLocked("agy-claude:sonnet", false)
		setAGYTierLocked("agy-claude", false)
	}
	if agyTierAllowed(op, "agy-claude:opus") {
		agyCommittedSeq["agy-claude:opus"] = op
		setAGYTierLocked("agy-claude:opus", false)
	}
	keys := map[string]struct{}{}
	for id := range agyVerifiedModels {
		keys["model:"+id] = struct{}{}
	}
	for key := range agyCommittedSeq {
		if strings.HasPrefix(key, "model:") {
			keys[key] = struct{}{}
		}
	}
	for key := range keys {
		if op >= agyCommittedSeq[key] {
			agyCommittedSeq[key] = op
			delete(agyVerifiedModels, strings.TrimPrefix(key, "model:"))
		}
	}
}

func applyAGYFullRescan(op uint64, listed map[string]bool, modelsOK bool) bool {
	if op >= agyLoginSeq {
		agyLoginSeq = op
		cliSubCache["agy"] = cliSubSnap{status: "agy_signed_in", at: cliSubNow()}
	}
	wroteSonnet := false
	if agyTierAllowed(op, "agy-claude:sonnet") {
		agyCommittedSeq["agy-claude:sonnet"] = op
		sonnetOK := modelsOK && agyFamilyPresent(listed, agyDefaultSonnetModel)
		setAGYTierLocked("agy-claude:sonnet", sonnetOK)
		setAGYTierLocked("agy-claude", sonnetOK)
		agyDropFamilyLocked(op, agyDefaultSonnetModel, listed, sonnetOK)
		wroteSonnet = true
	}
	if agyTierAllowed(op, "agy-claude:opus") {
		agyCommittedSeq["agy-claude:opus"] = op
		opusOK := modelsOK && agyFamilyPresent(listed, agyDefaultOpusModel)
		setAGYTierLocked("agy-claude:opus", opusOK)
		agyDropFamilyLocked(op, agyDefaultOpusModel, listed, opusOK)
	}
	return wroteSonnet
}

func applyAGYTarget(op uint64, target string, listed map[string]bool, ok bool) bool {
	base, eff := agySplitEffort(target)
	mkey := "model:" + target
	limit := agyLoginSeq
	if agyCommittedSeq[mkey] > limit {
		limit = agyCommittedSeq[mkey]
	}
	tkey := ""
	switch base {
	case agyDefaultSonnetModel:
		tkey = "agy-claude:sonnet"
	case agyDefaultOpusModel:
		tkey = "agy-claude:opus"
	}
	if tkey != "" && agyCommittedSeq[tkey] > limit {
		limit = agyCommittedSeq[tkey]
	}
	if op < limit {
		return false
	}
	agyCommittedSeq[mkey] = op
	if eff == "" {
		agyAdvance("model:"+base, op)
	}
	state := "unverified"
	if ok {
		state = "agy_builtin"
	}
	noteAGYTargetLocked(target, state, listed)
	if eff == "" {
		for _, effort := range agyEffortSuffixes {
			agyAdvance("model:"+target+"-"+effort, op)
		}
	}
	if tkey == "" {
		return true
	}
	agyCommittedSeq[tkey] = op
	setAGYTierLocked(tkey, ok)
	if tkey == "agy-claude:sonnet" {
		setAGYTierLocked("agy-claude", ok)
	}
	return true
}

func commitAGYLoginFailure(op uint64) {
	cliSubMu.Lock()
	applyAGYLoginFailure(op)
	cliSubMu.Unlock()
}

func commitAGYFullRescan(op uint64, listed map[string]bool, modelsOK bool) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	return applyAGYFullRescan(op, listed, modelsOK)
}

func commitAGYTarget(op uint64, target string, listed map[string]bool, ok bool) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	return applyAGYTarget(op, target, listed, ok)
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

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
	identity   string
	status     string
	generation uint64
	at         time.Time
}

var (
	cliSubMu           sync.Mutex
	cliSubCache        = map[string]cliSubSnap{}
	agyVerifiedModels  = map[string]time.Time{}
	cliSubNow          = time.Now
	cliSubSeq          uint64
	agyLoginFailSeq    uint64
	agyCommittedSeq    = map[string]uint64{}
	claudeCommittedSeq = map[string]uint64{}
)

var agyEffortSuffixes = []string{"xhigh", "medium", "high", "low", "max"}

func readCLISubSnapshot(name string) (string, bool) {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	snap := cliSubCache[name]
	if !snap.fresh() {
		return "", false
	}
	return snap.status, true
}

func (s cliSubSnap) fresh() bool {
	return s.status != "" && !s.at.IsZero() && cliSubNow().Sub(s.at) < cliSubTTL
}

func writeCLISubSnapshot(name, status string) {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	cliSubSeq++
	cliSubCache[name] = cliSubSnap{status: status, at: cliSubNow(), generation: cliSubSeq}
}

func resetCLISubSnapshots() {
	cliSubMu.Lock()
	cliSubCache = map[string]cliSubSnap{}
	agyVerifiedModels = map[string]time.Time{}
	claudeCommittedSeq = map[string]uint64{}
	agyCommittedSeq = map[string]uint64{}
	agyLoginFailSeq = 0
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

func commitClaudeStatus(op uint64, key, status string, identity ...string) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	if op < claudeCommittedSeq[key] {
		return false
	}
	claudeCommittedSeq[key] = op
	cliSubCache[key] = cliSubSnap{identity: strings.Join(identity, ""), status: status, at: cliSubNow(), generation: op}
	return true
}

func agySetModelLocked(op uint64, id string, valid bool) bool {
	if !agyClaudeModelRE.MatchString(id) {
		return false
	}
	key := "model:" + id
	if op < agyLoginFailSeq || op < agyCommittedSeq[key] {
		return false
	}
	agyCommittedSeq[key] = op
	if valid {
		agyVerifiedModels[id] = cliSubNow()
	} else {
		delete(agyVerifiedModels, id)
	}
	return true
}

func agyNoteSignedInLocked(op uint64) {
	if op >= agyCommittedSeq["agy"] && op >= agyLoginFailSeq {
		agyCommittedSeq["agy"] = op
		cliSubCache["agy"] = cliSubSnap{status: "agy_signed_in", at: cliSubNow(), generation: op}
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

func setAGYTierLocked(op uint64, name string, ok bool) {
	state := "unverified"
	if ok {
		state = "agy_builtin"
	}
	cliSubCache[name] = cliSubSnap{status: state, at: cliSubNow(), generation: op}
}

func agyModelVerified(id string) bool {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	at, ok := agyVerifiedModels[strings.ToLower(strings.TrimSpace(id))]
	return ok && !at.IsZero() && cliSubNow().Sub(at) < cliSubTTL
}

func agyTierKey(base string) string {
	switch base {
	case agyDefaultSonnetModel:
		return "agy-claude:sonnet"
	case agyDefaultOpusModel:
		return "agy-claude:opus"
	default:
		return ""
	}
}

func agyWriteTierLocked(op uint64, tkey string, ok bool) bool {
	if tkey == "" || op < agyLoginFailSeq || op < agyCommittedSeq[tkey] {
		return false
	}
	agyCommittedSeq[tkey] = op
	setAGYTierLocked(op, tkey, ok)
	if tkey == "agy-claude:sonnet" {
		setAGYTierLocked(op, "agy-claude", ok)
	}
	return true
}

func agyWriteFamilyLocked(op uint64, base string, listed map[string]bool, keep bool) {
	if keep && listed != nil {
		for id := range listed {
			if got, _ := agySplitEffort(id); got == base {
				agySetModelLocked(op, id, true)
			}
		}
	}
	var drop []string
	for id := range agyVerifiedModels {
		got, _ := agySplitEffort(id)
		if got == base && (!keep || listed == nil || !listed[id]) {
			drop = append(drop, id)
		}
	}
	for _, id := range drop {
		agySetModelLocked(op, id, false)
	}
}

func applyAGYLoginFailure(op uint64) {
	if op > agyLoginFailSeq {
		agyLoginFailSeq = op
	}
	if op >= agyCommittedSeq["agy"] {
		agyCommittedSeq["agy"] = op
		cliSubCache["agy"] = cliSubSnap{status: "unverified", at: cliSubNow(), generation: op}
	}
	for _, key := range []string{"agy-claude:sonnet", "agy-claude:opus"} {
		if op < agyCommittedSeq[key] {
			continue
		}
		agyCommittedSeq[key] = op
		setAGYTierLocked(op, key, false)
		if key == "agy-claude:sonnet" {
			setAGYTierLocked(op, "agy-claude", false)
		}
	}
	ids := map[string]struct{}{}
	for id := range agyVerifiedModels {
		ids[id] = struct{}{}
	}
	for key := range agyCommittedSeq {
		if strings.HasPrefix(key, "model:") {
			ids[strings.TrimPrefix(key, "model:")] = struct{}{}
		}
	}
	for id := range ids {
		agySetModelLocked(op, id, false)
	}
}

func applyAGYFullRescan(op uint64, listed map[string]bool, modelsOK bool) bool {
	agyNoteSignedInLocked(op)
	wroteSonnet := false
	if op >= agyLoginFailSeq && op >= agyCommittedSeq["agy-claude:sonnet"] {
		agyCommittedSeq["agy-claude:sonnet"] = op
		sonnetOK := modelsOK && agyFamilyPresent(listed, agyDefaultSonnetModel)
		setAGYTierLocked(op, "agy-claude:sonnet", sonnetOK)
		setAGYTierLocked(op, "agy-claude", sonnetOK)
		agyWriteFamilyLocked(op, agyDefaultSonnetModel, listed, sonnetOK)
		wroteSonnet = true
	}
	if op >= agyLoginFailSeq && op >= agyCommittedSeq["agy-claude:opus"] {
		agyCommittedSeq["agy-claude:opus"] = op
		opusOK := modelsOK && agyFamilyPresent(listed, agyDefaultOpusModel)
		setAGYTierLocked(op, "agy-claude:opus", opusOK)
		agyWriteFamilyLocked(op, agyDefaultOpusModel, listed, opusOK)
	}
	return wroteSonnet
}

func applyAGYTarget(op uint64, target string, listed map[string]bool, ok bool) bool {
	base, eff := agySplitEffort(target)
	tkey := agyTierKey(base)
	if eff != "" {
		if op < agyLoginFailSeq || op < agyCommittedSeq["model:"+base] || op < agyCommittedSeq["model:"+target] || (tkey != "" && op < agyCommittedSeq[tkey]) {
			return false
		}
		if !agySetModelLocked(op, target, ok) {
			return false
		}
		agyNoteSignedInLocked(op)
		agyWriteTierLocked(op, tkey, ok)
		return true
	}
	if op < agyLoginFailSeq || op < agyCommittedSeq["model:"+base] || (tkey != "" && op < agyCommittedSeq[tkey]) {
		return false
	}
	if !ok {
		agySetModelLocked(op, base, false)
		for _, effort := range agyEffortSuffixes {
			agySetModelLocked(op, base+"-"+effort, false)
		}
		agyCommittedSeq["model:"+base] = op
		agyNoteSignedInLocked(op)
		agyWriteTierLocked(op, tkey, false)
		return true
	}
	accepted := 0
	seen := map[string]struct{}{}
	var miss []string
	note := func(id string) {
		if _, done := seen[id]; done {
			return
		}
		seen[id] = struct{}{}
		if listed[id] {
			if agySetModelLocked(op, id, true) {
				accepted++
			}
			return
		}
		miss = append(miss, id)
	}
	note(base)
	for _, effort := range agyEffortSuffixes {
		note(base + "-" + effort)
	}
	for id := range listed {
		if got, _ := agySplitEffort(id); got == base {
			note(id)
		}
	}
	if accepted == 0 {
		return false
	}
	for _, id := range miss {
		agySetModelLocked(op, id, false)
	}
	agyCommittedSeq["model:"+base] = op
	agyNoteSignedInLocked(op)
	agyWriteTierLocked(op, tkey, true)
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

func probeClaudeSnapshot(ctx context.Context, worktree string) string {
	identity := cliIdentity("claude", worktree)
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
	if ctx != nil && ctx.Err() != nil {
		return "unverified"
	}
	if identity != cliIdentity("claude", worktree) {
		return "unverified"
	}
	if !commitClaudeStatus(op, key, status, identity) && status == "verified" {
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

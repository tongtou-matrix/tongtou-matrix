package main

import (
	"context"
	"strings"
)

// A reply proves that the seat just worked. It must never authorize a dispatch,
// certify a model family, or change the subscription result of another request.
func recordCLIReply(route string) uint64 { return saveCLIReply(route, "") }
func (e *execution) recordBoundReply() uint64 {
	if e.replyInstallation != "" && e.replyInstallation != cliIdentity(e.replyRoute, e.replyDir) {
		return 0
	}
	return saveCLIReply(e.replyRoute, e.replyInstallation)
}
func saveCLIReply(route, identity string) uint64 {
	name, ok := strings.CutPrefix(route, "cli:")
	if _, known := cliCatalog[name]; !ok || !known {
		return 0
	}
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	cliSubSeq++
	cliSubCache["live:"+name] = cliSubSnap{identity: identity, status: "ready", generation: cliSubSeq, at: cliSubNow()}
	return cliSubSeq
}

// Read the evidence and its generation under one lock, including when expired.
// A delayed rescan cannot give an old result a newer generation.
func cliDisplayHealth(name string) (string, uint64) { return installationHealth(name, "", "") }
func installationHealth(name, identity, dir string) (status string, generation uint64) {
	cliSubMu.Lock()
	defer cliSubMu.Unlock()
	key := name
	if name == "claude" {
		key = claudeCacheKey(dir)
	}
	live, probe := cliSubCache["live:"+name], cliSubCache[key]
	if identity != "" {
		if live.identity != "" && live.identity != identity {
			live = cliSubSnap{}
		}
		if probe.identity != "" && probe.identity != identity {
			probe = cliSubSnap{}
		}
	}
	if live.generation > probe.generation {
		if live.fresh() {
			return "ready", live.generation
		}
		return "", live.generation
	}
	if !probe.fresh() {
		return "", probe.generation
	}
	switch name {
	case "claude":
		if probe.status == "verified" {
			return "ready", probe.generation
		}
	case "agy":
		if probe.status == "agy_signed_in" || probe.status == "agy_builtin" {
			return "ready", probe.generation
		}
	case "agy-claude":
		if probe.status == "agy_builtin" {
			return "ready", probe.generation
		}
	}
	return probe.status, probe.generation
}

// Only the completed execution can attest its own reply. Never infer success
// from a role, a partial delta, a persisted turn, or a concurrent seat.
func (s *sseWriter) seatDone(ctx context.Context, payload map[string]any) {
	if e := currentExecution(ctx); e != nil && payload["status"] == "done" && e.healthGeneration != 0 {
		payload["route"] = e.replyRoute
		payload["installation_id"] = e.replyInstallation
		payload["health_generation"] = e.healthGeneration
	}
	s.send("seat_done", payload)
}

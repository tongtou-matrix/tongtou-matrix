package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type autonomousGuardrailsView struct {
	ClaudeKey   string   `json:"claude_key"`
	CodexKey    string   `json:"codex_key"`
	MaxRestarts int      `json:"max_restarts"`
	DenySummary []string `json:"deny_summary"`
}

type autonomousStatusResponse struct {
	ScreenTextAutoApprove bool                     `json:"screen_text_auto_approve"`
	PrivilegedDisabled    bool                     `json:"privileged_disabled"`
	PrivilegedDisabledEnv bool                     `json:"privileged_disabled_env"`
	LegacyDowngraded      bool                     `json:"legacy_downgraded"`
	MigrationNotice       string                   `json:"migration_notice"`
	Enabled               bool                     `json:"enabled"`
	Worktree              string                   `json:"worktree"`
	UpdatedAt             string                   `json:"updated_at"`
	WatchdogState         string                   `json:"watchdog_state"`
	Guardrails            autonomousGuardrailsView `json:"guardrails"`
}

type autonomousUpdateRequest struct {
	Worktree  string `json:"worktree"`
	Enabled   bool   `json:"enabled"`
	Confirmed bool   `json:"confirmed"`
}

var defaultAutonomousDenySummary = []string{
	"rm -rf",
	"sudo",
	"git push",
	"git commit",
	"trust folder",
	"login/billing",
}

func defaultAutonomousGuardrails() autonomousGuardrailsView {
	deny := make([]string, len(defaultAutonomousDenySummary))
	copy(deny, defaultAutonomousDenySummary)
	return autonomousGuardrailsView{
		ClaudeKey:   "disabled (manual only)",
		CodexKey:    "disabled (manual only)",
		MaxRestarts: watchMaxAutoRestarts,
		DenySummary: deny,
	}
}

func (a *webApp) registerAutonomous(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/autonomous/kill-all", a.serveKillAll)
	mux.HandleFunc("POST /api/v1/autonomous/kill-all", a.serveKillAll)
	mux.HandleFunc("GET /api/autonomous", a.serveGetAutonomous)
	mux.HandleFunc("POST /api/autonomous", a.servePostAutonomous)
	mux.HandleFunc("GET /api/v1/autonomous", a.serveGetAutonomous)
	mux.HandleFunc("POST /api/v1/autonomous", a.servePostAutonomous)
}

func (a *webApp) autonomousStateDir() string {
	if a != nil && a.state != nil {
		return a.state.dir
	}
	return ""
}

func (a *webApp) resolveAutonomousWorktree(raw string) (string, error) {
	wt, ok := a.studio.worktreeRef(raw)
	if !ok {
		return "", errWTChanged
	}
	if wtIDPattern.MatchString(raw) && !realWorktreeDir(wt) {
		return "", errWTChanged
	}
	if wt == "" && a != nil && a.studio != nil {
		wt = strings.TrimSpace(a.studio.getWorkspace())
	}
	if wt == "" && a != nil {
		wt = strings.TrimSpace(a.worktree)
	}
	return canonicalWorktreeKey(wt)
}

func buildAutonomousResponse(ent autonomousPrefEntry, disabled bool) autonomousStatusResponse {
	state := "watching"
	if ent.Enabled {
		state = "autonomous"
	}
	updatedAt := ""
	if !ent.UpdatedAt.IsZero() {
		updatedAt = ent.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return autonomousStatusResponse{
		Enabled:               ent.Enabled,
		ScreenTextAutoApprove: false,
		PrivilegedDisabled:    disabled,
		PrivilegedDisabledEnv: isPrivilegedDisabledEnv(),
		LegacyDowngraded:      ent.LegacyDowngraded,
		MigrationNotice:       ent.MigrationNotice,
		Worktree:              ent.Worktree,
		UpdatedAt:             updatedAt,
		WatchdogState:         state,
		Guardrails:            defaultAutonomousGuardrails(),
	}
}

func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *webApp) serveGetAutonomous(w http.ResponseWriter, r *http.Request) {
	wt, err := a.resolveAutonomousWorktree(r.URL.Query().Get("worktree"))
	if err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "worktree_required"})
		return
	}
	a.replyAutonomous(w, wt, r.URL.Query().Get("worktree"))
}

func (a *webApp) replyAutonomous(w http.ResponseWriter, wt, requested string) {
	ent, _, disabled, err := autonomousPreference(a.autonomousStateDir(), wt)
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "load_failed"})
		return
	}
	reply := buildAutonomousResponse(ent, disabled)
	if wtIDPattern.MatchString(requested) {
		reply.Worktree = requested
	}
	jsonReply(w, reply)
}

func (a *webApp) servePostAutonomous(w http.ResponseWriter, r *http.Request) {
	var in autonomousUpdateRequest
	if !readJSON(w, r, &in) {
		return
	}
	if in.Enabled && !a.allowAutonomousWrite(w, r) {
		return
	}
	if in.Enabled && isPrivilegedDisabledEnv() {
		writeJSONStatus(w, http.StatusForbidden, map[string]string{"error": "privileged_disabled"})
		return
	}
	wt, err := a.resolveAutonomousWorktree(in.Worktree)
	if err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "worktree_required"})
		return
	}
	if in.Enabled && !in.Confirmed {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "confirmation_required"})
		return
	}
	ackNote := "web_ui_revoked"
	if in.Enabled {
		ackNote = "web_ui_confirmed"
	}
	_, err = saveAutonomousPrefWithState(a.autonomousStateDir(), wt, in.Enabled, ackNote)
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "save_failed"})
		return
	}
	a.replyAutonomous(w, wt, in.Worktree)
}

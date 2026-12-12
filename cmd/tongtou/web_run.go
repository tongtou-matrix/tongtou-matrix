package main

import (
	"errors"
	"net/http"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type commitRequest struct {
	runInput
	PreviewID string `json:"preview_id"`
	Confirm   bool   `json:"confirm"`
}

func (a *webApp) registerRuns(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/catalog", a.serveCatalog)
	mux.HandleFunc("POST /api/v1/run/preview", a.servePreview)
	mux.HandleFunc("POST /api/v1/run/commit", a.serveCommit)
	mux.HandleFunc("POST /api/v1/run/seal", a.serveRunSeal)
}

func (a *webApp) serveCatalog(w http.ResponseWriter, r *http.Request) {
	snippets, err := a.mcpSnippets()
	if err != nil {
		http.Error(w, "catalog unavailable", 500)
		return
	}
	jsonReply(w, map[string]any{"routes": a.runs.catalog(), "mcp": snippets})
}

func (a *webApp) servePreview(w http.ResponseWriter, r *http.Request) {
	var in runInput
	if !readJSON(w, r, &in) {
		return
	}
	preview, err := a.runs.preview(in)
	if err != nil {
		runError(w, err)
		return
	}
	jsonReply(w, preview)
}

func (a *webApp) serveCommit(w http.ResponseWriter, r *http.Request) {
	var in commitRequest
	if !readJSON(w, r, &in) {
		return
	}
	result, err := a.runs.commit(r.Context(), in.PreviewID, in.Confirm, in.runInput)
	if err != nil {
		runError(w, err)
		return
	}
	jsonReply(w, result)
}

func (a *webApp) serveRunSeal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"run_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		http.Error(w, "run_id required", 400)
		return
	}
	result, err := a.runs.seal(in.ID)
	if err != nil {
		runError(w, err)
		return
	}
	jsonReply(w, result)
}

func runError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRunInvalid):
		http.Error(w, errRunInvalid.Error(), 400)
	case errors.Is(err, errRunConflict):
		http.Error(w, errRunConflict.Error(), 409)
	case errors.Is(err, errRunDenied):
		http.Error(w, errRunDenied.Error(), 403)
	case errors.Is(err, adapter.ErrCLISandboxRequired):
		http.Error(w, "CLI routes are discovery-only", 403)
	default:
		http.Error(w, errRunState.Error(), 500)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

type historyRequest struct {
	SessionID   string `json:"session_id"`
	All         bool   `json:"all"`
	ScopeDigest string `json:"scope_digest"`
	Confirm     bool   `json:"confirm"`
}

func (in historyRequest) valid(action string) bool {
	if action == "status" {
		return in == (historyRequest{})
	}
	if (in.SessionID != "") == in.All {
		return false
	}
	if action == "purge" {
		return in.Confirm && hexDigest.MatchString(in.ScopeDigest)
	}
	return (action == "export" || action == "purge-preview") && !in.Confirm && in.ScopeDigest == ""
}

// Keep redacted exports in memory. Neither CLI nor Web accepts an output
// pathname or leaves a second plaintext history behind.
func (s *localState) exportHistory(session string) (any, error) {
	records, err := s.transcripts.Show(session)
	if err != nil || len(records) == 0 {
		return nil, errors.New("session unavailable")
	}
	raw, err := json.Marshal(records)
	if err != nil {
		return nil, err
	}
	clean, err := redact.RedactFinalBytes(raw)
	if err != nil || redact.VerifyCleanFinalBytes(clean) != nil {
		return nil, redact.ErrRedactionFailed
	}
	return map[string]any{"redacted": true, "records": json.RawMessage(clean)}, nil
}

func (s *localState) historyAction(action string, in historyRequest) (any, error) {
	if !in.valid(action) {
		return nil, errors.New("invalid transcript scope")
	}
	opts := transcript.PurgeOptions{SessionID: in.SessionID, ExpectedScopeDigest: in.ScopeDigest, Confirm: in.Confirm}
	switch action {
	case "status":
		return s.transcripts.SnapshotSummary()
	case "export":
		return s.exportHistory(in.SessionID)
	case "purge-preview":
		return s.transcripts.PurgePreview(opts)
	case "purge":
		return s.transcripts.Purge(opts)
	default:
		return nil, errors.New("invalid history operation")
	}
}

func (a *webApp) registerHistory(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/history", a.serveHistory)
	for _, action := range []string{"export", "purge-preview", "purge"} {
		mux.HandleFunc("POST /api/v1/transcript/"+action, func(w http.ResponseWriter, r *http.Request) {
			var in historyRequest
			if !readJSON(w, r, &in) {
				return
			}
			if !in.valid(action) {
				http.Error(w, "explicit scope and applicable confirmation required", 400)
				return
			}
			result, err := a.state.historyAction(action, in)
			if err != nil {
				http.Error(w, "session unavailable or scope changed", 409)
				return
			}
			jsonReply(w, result)
		})
	}
}

type sessionInfo struct {
	ID        string `json:"session_id"`
	Records   int    `json:"records"`
	Updated   int64  `json:"updated_at_unix"`
	Encrypted bool   `json:"encrypted"`
}

func (s *localState) sessions() ([]sessionInfo, error) {
	rows, err := s.transcripts.Show("")
	if err != nil {
		return nil, err
	}
	out := []sessionInfo{}
	// Store.Show groups authenticated records by filename and sequence.
	for _, row := range rows {
		if len(out) == 0 || out[len(out)-1].ID != row.SessionID {
			out = append(out, sessionInfo{ID: row.SessionID, Encrypted: row.Encrypted})
		}
		last := &out[len(out)-1]
		last.Records++
		last.Updated = row.CreatedAtUnix
	}
	return out, nil
}

var localPackName = regexp.MustCompile(`^pack-[0-9a-f]{32}$`)

func (s *localState) packs(events []observe.EventRecord) ([]string, error) {
	registered := map[string]bool{}
	for _, e := range events {
		if e.Kind == "pack" {
			registered[e.TaskID] = true
		}
	}
	root := filepath.Join(s.dir, "evidence")
	dir, err := openEvidenceInput(root, "", true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, e := range entries {
		if registered[e.Name()] && e.IsDir() && localPackName.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (a *webApp) serveHistory(w http.ResponseWriter, r *http.Request) {
	view, err := a.state.audit.Snapshot()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		jsonReply(w, map[string]any{"audit": map[string]bool{"valid": false}})
		return
	}
	events := view.EventLog()
	report, err := observe.NewCollector(view).QueryAuditChain(context.Background(), len(events))
	if err != nil {
		http.Error(w, "audit unavailable", 409)
		return
	}
	entries := make([]map[string]any, 0, len(events))
	for i, e := range events {
		c := report.Entries[i]
		entries = append(entries, map[string]any{"chain_seq": c.ChainSeq, "event_seq": c.EventSeq, "prev_hash": c.PrevHash,
			"entry_hash": c.EntryHash, "task_id": e.TaskID, "kind": e.Kind, "summary": e.PayloadSummaryJSON})
	}
	sessions, err := a.state.sessions()
	if err != nil {
		http.Error(w, "encrypted sessions unavailable", 500)
		return
	}
	packs, err := a.state.packs(events)
	if err != nil {
		http.Error(w, "evidence unavailable", 500)
		return
	}
	jsonReply(w, map[string]any{"audit": map[string]any{"valid": report.Valid, "count": report.Count,
		"latest_hash": report.LatestAuditHash, "entries": entries}, "sessions": sessions, "packs": packs})
}

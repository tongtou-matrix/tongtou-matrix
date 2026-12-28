package main

import (
	"crypto/rand"
	"net/http"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type bindRequest struct {
	Route      string `json:"route"`
	ID         string `json:"candidate_id"`
	Generation string `json:"generation"`
}
type bindTicket struct {
	request   bindRequest
	owner     [32]byte
	dir       string
	until     time.Time
	candidate adapter.Discovery
}
type bindingTickets struct {
	mu      sync.Mutex
	pending map[string]bindTicket
	persist func(adapter.Discovery, string) error
}

func (b *bindingTickets) issue(owner [32]byte, dir string, models []studioModel) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.pending == nil {
		b.pending = make(map[string]bindTicket)
	}
	for key, t := range b.pending {
		if t.owner == owner || !now.Before(t.until) {
			delete(b.pending, key)
		}
	}
	gen := rand.Text()
	for i := range models {
		m := &models[i]
		if m.Group != "cli" || m.Evidence == "" || len(b.pending) >= 256 {
			continue
		}
		switch m.DiscoveryState {
		case "bound", "approval_required", "ambiguous", "changed":
		default:
			continue
		}
		m.CandidateID, m.Generation = rand.Text(), gen
		b.pending[m.CandidateID] = bindTicket{bindRequest{m.Route, m.CandidateID, gen}, owner, dir, now.Add(90 * time.Second), m.detail}
	}
}
func (b *bindingTickets) consume(owner [32]byte, dir string, in bindRequest) (adapter.Discovery, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.pending[in.ID]
	if !ok || owner != t.owner || in != t.request || t.dir != dir || !time.Now().Before(t.until) {
		return adapter.Discovery{}, false
	}
	delete(b.pending, in.ID)
	return t.candidate, true
}
func activeBrowser(r *http.Request) bool {
	id := webIdentityFrom(r.Context())
	return !id.desktop && id.life != nil && id.life.Err() == nil && r.Context().Err() == nil
}

func (a *webApp) serveCLIBind(w http.ResponseWriter, r *http.Request) {
	if !activeBrowser(r) || onlyHeader(r, "X-Tongtou-User-Initiated") != "1" || r.URL.RawQuery != "" {
		http.Error(w, "explicit browser action required", 403)
		return
	}
	var in bindRequest
	if !readJSON(w, r, &in) {
		return
	}
	if !a.applyBinding(r, in) {
		http.Error(w, "installation or workspace changed; refresh discovery", 409)
		return
	}
	resetCLISubSnapshots()
	if !a.controls.persistent.drain(false) {
		http.Error(w, "binding saved; connection retirement incomplete", 503)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (a *webApp) applyBinding(r *http.Request, in bindRequest) bool {
	s := a.studio
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.bindings.consume(webOwner(r.Context()), s.workspace, in)
	persist := s.bindings.persist
	if persist == nil {
		persist = adapter.Discovery.UpdateBinding
	}
	return ok && activeBrowser(r) && persist(d, s.workspace) == nil
}
func (a *webApp) modelSnapshot(w http.ResponseWriter, r *http.Request) ([]studioModel, bool) {
	dir := a.studio.getWorkspace()
	q := r.URL.Query()
	explicit := onlyHeader(r, "X-Tongtou-User-Initiated") == "1"
	if v, ok := q["discovery"]; ok {
		if !explicit || r.Method != "GET" || len(v) != 1 || v[0] != "refresh" || q.Has("rescan") {
			http.Error(w, "invalid discovery request", 400)
			return nil, false
		}
	} else if scan := q["rescan"]; r.Method == "GET" && len(scan) == 1 && scan[0] == "1" && explicit {
		refreshOfficialCLIFor(r.Context(), dir, "")
	}
	models := a.studio.modelsFor(dir)
	if activeBrowser(r) {
		a.studio.bindings.issue(webOwner(r.Context()), dir, models)
	}
	return models, true
}

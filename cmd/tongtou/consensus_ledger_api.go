package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

func (a *webApp) sealWithLedger(run string) (any, error) {
	s := a.studio
	s.mu.RLock()
	defer s.mu.RUnlock()
	matched := false
	for _, th := range s.threads {
		for _, turn := range th.Turns {
			if turn.RunID == run {
				matched = true
				if err := ledgerCloseError(th); err != nil {
					return nil, err
				}
			}
		}
	}
	if !matched {
		// Stream evidence requires its owning turn even after eviction or a failed save.
		// Independent run/commit artifacts have no studio thread.
		raw, ok := a.runs.peek(run)
		var doc struct {
			Stream bool              `json:"sealed_candidate"`
			Seats  []json.RawMessage `json:"seats"`
		}
		if ok && (json.Unmarshal(raw, &doc) != nil || (doc.Stream && len(doc.Seats) > 0)) {
			return nil, errLedgerBlocked
		}
	}
	return a.runs.seal(run)
}

func writeLedger(w http.ResponseWriter, th *studioThread) {
	if th == nil {
		http.Error(w, "thread not found", 404)
		return
	}
	if th.ledgerInvalid {
		http.Error(w, "ledger integrity check failed", 409)
		return
	}
	l := th.Ledger
	if l == nil {
		jsonReply(w, map[string]any{"thread_id": th.ID, "status": "inactive", "revision": 0})
		return
	}
	jsonReply(w, map[string]any{"thread_id": th.ID, "revision": l.Revision, "status": l.Status, "seats": l.Seats(),
		"items": l.Items, "pending_count": l.PendingCount(), "blocking_reason": l.BlockingReason()})
}

func (a *webApp) serveUnclosed(w http.ResponseWriter, r *http.Request) {
	writeLedger(w, a.studio.getThread(r.URL.Query().Get("thread_id")))
}

func (a *webApp) servePending(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID   string  `json:"thread_id"`
		SourceSeat string  `json:"source_seat"`
		Expected   *uint64 `json:"expected_revision,omitempty"`
		transcript.ItemSpec
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !a.studio.safeLedgerItem(in.ItemSpec) {
		http.Error(w, "invalid item", 400)
		return
	}
	a.updateLedger(w, in.ThreadID, in.Expected, func(l *transcript.ConsensusLedger) error {
		return l.RegisterPendingItem(in.SourceSeat, in.ItemSpec)
	})
}

func (s *studioState) safeLedgerItem(spec transcript.ItemSpec) bool {
	for _, v := range []string{spec.ItemID, spec.TargetVersion, spec.ResolutionPath} {
		if v == "" || s.scrubText(v) != v || screenSynthesisBeforeTransform(v) != nil {
			return false
		}
	}
	return true
}

func (a *webApp) serveSeatReport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string                `json:"thread_id"`
		Seat     string                `json:"seat"`
		Items    []transcript.ItemSpec `json:"items"`
		Expected *uint64               `json:"expected_revision,omitempty"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Items == nil || !validSeatRoleSet[in.Seat] {
		http.Error(w, "seat and explicit items array required", 400)
		return
	}
	for _, item := range in.Items {
		if !a.studio.safeLedgerItem(item) {
			http.Error(w, "invalid item", 400)
			return
		}
	}
	a.updateLedger(w, in.ThreadID, in.Expected, func(l *transcript.ConsensusLedger) error {
		return l.Report(in.Seat, in.Items)
	})
}

func (a *webApp) updateLedger(w http.ResponseWriter, id string, expected *uint64, apply func(*transcript.ConsensusLedger) error) {
	if strings.TrimSpace(id) == "" {
		http.Error(w, "thread_id required", 400)
		return
	}
	th, err := a.studio.mutateLedger(id, expected, apply)
	if errors.Is(err, errLedgerBlocked) {
		http.Error(w, err.Error(), 409)
		return
	}
	if err != nil {
		http.Error(w, "ledger persistence failed", 500)
		return
	}
	writeLedger(w, th)
}

func (s *studioState) mutateLedger(id string, expected *uint64, apply func(*transcript.ConsensusLedger) error) (*studioThread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, orig := range s.threads {
		if orig.ID != id {
			continue
		}
		if orig.ledgerInvalid {
			return nil, errLedgerBlocked
		}
		l := copyLedger(orig)
		if expected != nil && *expected != l.Revision {
			return nil, errLedgerBlocked
		}
		if err := apply(l); err != nil {
			return nil, errors.Join(errLedgerBlocked, err)
		}
		if orig.Ledger != nil && orig.Ledger.Revision == l.Revision {
			return cloneStudioThread(orig), nil
		}
		th := cloneStudioThread(orig)
		if err := s.stageLedger(th, l); err != nil {
			return nil, err
		}
		th.UpdatedAt = time.Now().UTC()
		if err := s.saveThreadsCandidateLockedWithTarget(promoteThreadToFront(s.threads, i, th), id, ""); err != nil {
			return nil, err
		}
		return cloneStudioThread(th), nil
	}
	return nil, nil
}

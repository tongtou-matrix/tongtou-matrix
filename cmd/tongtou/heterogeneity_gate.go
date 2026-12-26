package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

func lineupSeatsFromReqs(models []studioModel, seats []streamSeatReq) []provenance.LineupSeat {
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	out := make([]provenance.LineupSeat, len(seats))
	for i, st := range seats {
		m, ok := byRoute[st.Route]
		prov, trust := "", ""
		if ok {
			prov = m.Provider
			trust = seatProviderTrust(m.Route, m.Provider, m.ProviderTrust)
		} else if strings.HasPrefix(st.Route, "custom:") {
			prov = st.Route
			trust = provenance.ProviderTrustUnverifiedRelay
		}
		model := strings.TrimSpace(st.Model)
		if model == "" && ok {
			model = strings.TrimSpace(m.ActiveModel)
			if model == "" {
				model = strings.TrimSpace(m.DefaultModel)
			}
		}
		out[i] = provenance.LineupSeat{
			Role:          st.Role,
			Route:         st.Route,
			Provider:      prov,
			Model:         model,
			ProviderTrust: trust,
		}
	}
	return out
}

func checkStudioHeterogeneity(models []studioModel, seats []streamSeatReq) provenance.HeterogeneityReport {
	return provenance.EvaluateLineupHeterogeneity(lineupSeatsFromReqs(models, seats))
}

func writeHeterogeneityConflict(w http.ResponseWriter, rep provenance.HeterogeneityReport) {
	writeJSONStatus(w, http.StatusConflict, map[string]any{
		"ok":              false,
		"error_code":      rep.ReasonCode,
		"error":           rep.ReasonEN,
		"error_zh":        rep.ReasonZH,
		"error_en":        rep.ReasonEN,
		"catalog_version": rep.CatalogVersion,
		"grade":           rep.Grade,
		"conflicts":       rep.Conflicts,
		"heterogeneity":   rep,
	})
}

func (a *webApp) enforceStreamHeterogeneity(w http.ResponseWriter, in streamRequest) bool {
	if len(in.Seats) < 2 && len(in.PeerSeats) < 2 {
		return true
	}
	models := a.studio.models()
	if len(in.Seats) >= 2 {
		if rep := checkStudioHeterogeneity(models, in.Seats); !rep.Allowed {
			writeHeterogeneityConflict(w, rep)
			return false
		}
	}
	if len(in.PeerSeats) >= 2 {
		if rep := checkStudioHeterogeneity(models, in.PeerSeats); !rep.Allowed {
			writeHeterogeneityConflict(w, rep)
			return false
		}
	}
	return true
}

func checkSeatSwapHeterogeneity(models []studioModel, in seatSwapRequest) (provenance.HeterogeneityReport, bool) {
	if len(in.Seats) < 2 {
		return provenance.HeterogeneityReport{Allowed: true, CatalogVersion: provenance.VendorCatalogVersion}, true
	}
	updated := make([]streamSeatReq, len(in.Seats))
	found := false
	for i, st := range in.Seats {
		updated[i] = st
		if st.Role == in.Role {
			updated[i].Route = in.ToRoute
			updated[i].Model = in.ToModel
			found = true
		}
	}
	if !found {
		updated = append(updated, streamSeatReq{Role: in.Role, Route: in.ToRoute, Model: in.ToModel})
	}
	rep := checkStudioHeterogeneity(models, updated)
	return rep, rep.Allowed
}

func (a *webApp) enforceTurnHeterogeneity(w http.ResponseWriter, turn *threadTurn) bool {
	if turn == nil || len(turn.Seats) < 2 {
		return true
	}
	reqs := make([]streamSeatReq, 0, len(turn.Seats))
	for _, st := range turn.Seats {
		reqs = append(reqs, streamSeatReq{Role: st.Role, Route: st.Route, Model: st.Model})
	}
	if rep := checkStudioHeterogeneity(a.studio.models(), reqs); !rep.Allowed {
		writeHeterogeneityConflict(w, rep)
		return false
	}
	return true
}

func checkRunSealHeterogeneity(s *studioState, runID string) error {
	if s == nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	s.mu.RLock()
	var seats []threadSeatTurn
	for _, th := range s.threads {
		for _, turn := range th.Turns {
			if turn.RunID == runID {
				seats = append(seats, turn.Seats...)
				break
			}
		}
		if len(seats) > 0 {
			break
		}
	}
	s.mu.RUnlock()
	if len(seats) < 2 {
		return nil
	}
	reqs := make([]streamSeatReq, 0, len(seats))
	for _, st := range seats {
		reqs = append(reqs, streamSeatReq{Role: st.Role, Route: st.Route, Model: st.Model})
	}
	if rep := checkStudioHeterogeneity(s.models(), reqs); !rep.Allowed {
		return fmt.Errorf("%w: %s", errRunConflict, rep.ReasonEN)
	}
	return nil
}

// checkVotesHeterogeneity verifies pairwise vendor-family disjointness across distinct voter seats.
func checkVotesHeterogeneity(votes []seatVoteRecord) bool {
	if len(votes) < 2 {
		return true
	}
	seats := make([]provenance.LineupSeat, 0, len(votes))
	for _, v := range votes {
		prov := strings.TrimSpace(v.Provider)
		if prov == "" {
			return false
		}
		ls := provenance.LineupSeat{Role: v.Role, Provider: prov}
		if strings.Contains(prov, ":") {
			ls.Route = prov
		}
		seats = append(seats, ls)
	}
	return provenance.EvaluateLineupHeterogeneity(seats).Allowed
}

func checkBusVoterFamilies(voters []string, providers map[string]string) error {
	if len(voters) < 2 {
		return nil
	}
	seats := make([]provenance.LineupSeat, 0, len(voters))
	for _, seat := range voters {
		prov := strings.TrimSpace(providers[seat])
		if prov == "" {
			return fmt.Errorf("ERR_CROSS_VENDOR_UNMET: voter %s missing verified provider", seat)
		}
		seats = append(seats, provenance.LineupSeat{Role: seat, Provider: prov})
	}
	rep := provenance.EvaluateLineupHeterogeneity(seats)
	if !rep.Allowed {
		return fmt.Errorf("ERR_CROSS_VENDOR_UNMET: %s", rep.ReasonEN)
	}
	return nil
}

func annotateModelVendor(m *studioModel) {
	if m == nil {
		return
	}
	res := provenance.ResolveSeatVendorFamilies(provenance.LineupSeat{
		Route:         m.Route,
		Provider:      m.Provider,
		Model:         m.ActiveModel,
		ProviderTrust: seatProviderTrust(m.Route, m.Provider, m.ProviderTrust),
	})
	m.CatalogVersion = res.CatalogVersion
	if len(res.Families) > 0 {
		m.VendorFamily = strings.Join(res.Families, ",")
	} else {
		m.VendorFamily = res.Status
	}
}

func (a *webApp) validateStreamInput(w http.ResponseWriter, in streamRequest) bool {
	if len(in.Seats) == 0 || len(in.Seats) > 4 || len(in.PeerSeats) > 4 {
		http.Error(w, "1 to 4 seats required", 400)
		return false
	}
	if err := in.validateRoster(); err != nil {
		http.Error(w, err.Error(), 400)
		return false
	}
	if err := validateSeatReqs(in.Seats, true); err != nil {
		http.Error(w, err.Error(), 400)
		return false
	}
	if err := validateSeatReqs(in.PeerSeats, true); err != nil {
		http.Error(w, err.Error(), 400)
		return false
	}
	return a.enforceStreamHeterogeneity(w, in)
}

func (a *webApp) enforceCrossExamDrafts(w http.ResponseWriter, preTarget *threadTurn, preDrafts []threadSeatTurn) bool {
	if reason := a.crossExamConflict(preTarget); reason != "" {
		http.Error(w, reason, http.StatusConflict)
		return false
	}
	if preTarget == nil || len(preDrafts) < 2 {
		http.Error(w, "multi-seat turn required for cross-examination", 400)
		return false
	}
	reqs := make([]streamSeatReq, 0, len(preDrafts))
	for _, st := range preDrafts {
		reqs = append(reqs, streamSeatReq{Role: st.Role, Route: st.Route, Model: st.Model})
	}
	if rep := checkStudioHeterogeneity(a.studio.models(), reqs); !rep.Allowed {
		writeHeterogeneityConflict(w, rep)
		return false
	}
	return true
}

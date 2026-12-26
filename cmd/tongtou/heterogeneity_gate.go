package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

type seatSwapConflictError struct {
	report provenance.HeterogeneityReport
}

func (e seatSwapConflictError) Error() string { return e.report.ReasonEN }

// resolveEffectiveSeatModel resolves empty and "default" identically to the active catalog model.
func resolveEffectiveSeatModel(m studioModel, raw string, ok bool) string {
	mdl := strings.TrimSpace(raw)
	if mdl != "" && !strings.EqualFold(mdl, "default") {
		return mdl
	}
	if !ok {
		return ""
	}
	if act := strings.TrimSpace(m.ActiveModel); act != "" {
		return act
	}
	return strings.TrimSpace(m.DefaultModel)
}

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
		out[i] = provenance.LineupSeat{
			Role:          st.Role,
			Route:         st.Route,
			Provider:      prov,
			Model:         resolveEffectiveSeatModel(m, st.Model, ok),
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

// mergeStreamParticipants combines Seats and PeerSeats by role, rejecting contradictory definitions.
func mergeStreamParticipants(models []studioModel, in streamRequest) ([]streamSeatReq, *provenance.HeterogeneityReport) {
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	byRole := make(map[string]streamSeatReq, len(in.Seats)+len(in.PeerSeats))
	order := make([]string, 0, len(in.Seats)+len(in.PeerSeats))
	add := func(st streamSeatReq) *provenance.HeterogeneityReport {
		m, ok := byRoute[st.Route]
		norm := streamSeatReq{
			Role:   st.Role,
			Route:  st.Route,
			Model:  resolveEffectiveSeatModel(m, st.Model, ok),
			Effort: st.Effort,
		}
		if prev, exists := byRole[st.Role]; exists {
			if prev.Route != norm.Route || prev.Model != norm.Model {
				rep := provenance.HeterogeneityReport{
					CatalogVersion: provenance.VendorCatalogVersion,
					Allowed:        false,
					Grade:          "assisted_review",
					ReasonCode:     "ROLE_DEFINITION_CONFLICT",
					ReasonZH:       fmt.Sprintf("席位 %s 在 seats 与 peer_seats 中的路由或模型定义冲突", st.Role),
					ReasonEN:       fmt.Sprintf("conflicting route/model definitions for seat %s across seats and peer_seats", st.Role),
				}
				return &rep
			}
			return nil
		}
		byRole[st.Role] = norm
		order = append(order, st.Role)
		return nil
	}
	for _, st := range in.Seats {
		if rep := add(st); rep != nil {
			return nil, rep
		}
	}
	for _, st := range in.PeerSeats {
		if rep := add(st); rep != nil {
			return nil, rep
		}
	}
	merged := make([]streamSeatReq, 0, len(order))
	for _, role := range order {
		merged = append(merged, byRole[role])
	}
	return merged, nil
}

func (a *webApp) enforceStreamHeterogeneity(w http.ResponseWriter, in streamRequest) bool {
	models := a.studio.models()
	merged, conflict := mergeStreamParticipants(models, in)
	if conflict != nil {
		writeHeterogeneityConflict(w, *conflict)
		return false
	}
	if len(merged) < 2 {
		return true
	}
	if rep := checkStudioHeterogeneity(models, merged); !rep.Allowed {
		writeHeterogeneityConflict(w, rep)
		return false
	}
	return true
}

func effectiveSwapSeatsLocked(th *studioThread, in seatSwapRequest) []streamSeatReq {
	byRole := map[string]streamSeatReq{}
	order := []string{}
	add := func(role, route, model string) {
		if role == "" || route == "" {
			return
		}
		if _, ok := byRole[role]; !ok {
			order = append(order, role)
		}
		byRole[role] = streamSeatReq{Role: role, Route: route, Model: model}
	}
	if th != nil && len(th.Turns) > 0 {
		last := th.Turns[len(th.Turns)-1]
		for _, st := range last.Seats {
			add(st.Role, st.Route, st.Model)
		}
		if th.PendingLead != nil && th.PendingLead.Route != "" {
			add("lead", th.PendingLead.Route, th.PendingLead.Model)
		}
	}
	for _, st := range in.Seats {
		add(st.Role, st.Route, st.Model)
	}
	add(in.Role, in.ToRoute, in.ToModel)
	out := make([]streamSeatReq, 0, len(order))
	for _, role := range order {
		out = append(out, byRole[role])
	}
	return out
}

func validateSeatSwapHeterogeneityLocked(models []studioModel, th *studioThread, in seatSwapRequest) (provenance.HeterogeneityReport, bool) {
	effective := effectiveSwapSeatsLocked(th, in)
	if len(effective) < 2 {
		return provenance.HeterogeneityReport{Allowed: true, CatalogVersion: provenance.VendorCatalogVersion}, true
	}
	rep := checkStudioHeterogeneity(models, effective)
	return rep, rep.Allowed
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

func (a *webApp) enforceHandoffHeterogeneity(w http.ResponseWriter, threadID, fromRole, toRole, toRoute, toModel string) bool {
	if fromRole == toRole {
		return true
	}
	models := a.studio.models()
	th := a.studio.getThread(threadID)
	byRole := map[string]streamSeatReq{}
	order := []string{}
	add := func(role, route, model string) {
		if role == "" || route == "" {
			return
		}
		if _, ok := byRole[role]; !ok {
			order = append(order, role)
		}
		byRole[role] = streamSeatReq{Role: role, Route: route, Model: model}
	}
	if th != nil && len(th.Turns) > 0 {
		for _, st := range th.Turns[len(th.Turns)-1].Seats {
			add(st.Role, st.Route, st.Model)
		}
		if th.PendingLead != nil && th.PendingLead.Route != "" {
			add("lead", th.PendingLead.Route, th.PendingLead.Model)
		}
	}
	if _, hasFrom := byRole[fromRole]; !hasFrom {
		// No recorded thread context for a one-off handoff; allow standalone non-thread handoffs only when thread has no prior turns.
		if th != nil && len(th.Turns) > 0 {
			writeHeterogeneityConflict(w, provenance.HeterogeneityReport{
				CatalogVersion: provenance.VendorCatalogVersion, Allowed: false, Grade: "assisted_review",
				ReasonCode: "UNVERIFIED_OR_AMBIGUOUS_VENDOR",
				ReasonZH:   fmt.Sprintf("跨席转交来源席位 %s 缺少可核验路由信息，禁止放行", fromRole),
				ReasonEN:   fmt.Sprintf("handoff source seat %s lacks verifiable route provenance", fromRole),
			})
			return false
		}
		return true
	}
	add(toRole, toRoute, toModel)
	seats := make([]streamSeatReq, 0, len(order))
	for _, r := range order {
		seats = append(seats, byRole[r])
	}
	if rep := checkStudioHeterogeneity(models, seats); !rep.Allowed {
		writeHeterogeneityConflict(w, rep)
		return false
	}
	return true
}

// checkCandidateSealHeterogeneity validates the frozen seats inside the actual candidate payload being sealed.
func checkCandidateSealHeterogeneity(models []studioModel, raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		Seats []struct {
			Role     string `json:"role"`
			Route    string `json:"route"`
			Model    string `json:"model"`
			Provider string `json:"provider"`
		} `json:"seats"`
		Results []struct {
			Seat     string `json:"seat"`
			Provider string `json:"provider"`
			Model    string `json:"model"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	if len(doc.Seats) >= 2 {
		reqs := make([]streamSeatReq, len(doc.Seats))
		for i, st := range doc.Seats {
			reqs[i] = streamSeatReq{Role: st.Role, Route: st.Route, Model: st.Model}
		}
		if rep := checkStudioHeterogeneity(models, reqs); !rep.Allowed {
			return fmt.Errorf("%w: %s", errRunConflict, rep.ReasonEN)
		}
		return nil
	}
	if len(doc.Results) >= 2 {
		seats := make([]provenance.LineupSeat, len(doc.Results))
		for i, r := range doc.Results {
			seats[i] = provenance.LineupSeat{Role: r.Seat, Provider: r.Provider, Model: r.Model}
		}
		if rep := provenance.EvaluateLineupHeterogeneity(seats); !rep.Allowed {
			return fmt.Errorf("%w: %s", errRunConflict, rep.ReasonEN)
		}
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
		route := strings.TrimSpace(v.Route)
		prov := strings.TrimSpace(v.Provider)
		if route == "" && strings.Contains(prov, ":") {
			route = prov
		}
		if route == "" && prov == "" {
			return false
		}
		seats = append(seats, provenance.LineupSeat{
			Role:     v.Role,
			Route:    route,
			Provider: prov,
			Model:    strings.TrimSpace(v.Model),
		})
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
		ls := provenance.LineupSeat{Role: seat, Provider: prov}
		if strings.Contains(prov, ":") {
			ls.Route = prov
		}
		seats = append(seats, ls)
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
		Model:         resolveEffectiveSeatModel(*m, m.ActiveModel, true),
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

func isSeatSwapConflict(err error) (provenance.HeterogeneityReport, bool) {
	var ce seatSwapConflictError
	if errors.As(err, &ce) {
		return ce.report, true
	}
	return provenance.HeterogeneityReport{}, false
}

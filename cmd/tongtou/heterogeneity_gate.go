package main

import (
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

// resolveEffectiveSeatModel resolves empty and case-insensitive "default" identically to the active catalog model.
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

func freezeStreamRequestModels(models []studioModel, in *streamRequest) {
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	for i := range in.Seats {
		m, ok := byRoute[in.Seats[i].Route]
		in.Seats[i].Model = resolveEffectiveSeatModel(m, in.Seats[i].Model, ok)
	}
	for i := range in.PeerSeats {
		m, ok := byRoute[in.PeerSeats[i].Route]
		in.PeerSeats[i].Model = resolveEffectiveSeatModel(m, in.PeerSeats[i].Model, ok)
	}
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

func (a *webApp) enforceStreamHeterogeneity(w http.ResponseWriter, in *streamRequest) bool {
	models := a.studio.models()
	freezeStreamRequestModels(models, in)
	merged, conflict := mergeStreamParticipants(models, *in)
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

// reconstructThreadRosterLocked scans all turns oldest->newest (matching Web restoration) plus PendingLead.
func reconstructThreadRosterLocked(th *studioThread) (map[string]streamSeatReq, []string) {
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
	if th != nil {
		for _, turn := range th.Turns {
			for _, st := range turn.Seats {
				add(st.Role, st.Route, st.Model)
			}
		}
		if th.PendingLead != nil && th.PendingLead.Route != "" {
			add("lead", th.PendingLead.Route, th.PendingLead.Model)
		}
	}
	return byRole, order
}

func validateSeatSwapHeterogeneityLocked(models []studioModel, th *studioThread, in seatSwapRequest) (provenance.HeterogeneityReport, bool) {
	byRoute := make(map[string]studioModel, len(models))
	for _, m := range models {
		byRoute[m.Route] = m
	}
	serverSeats, order := reconstructThreadRosterLocked(th)
	// Never let caller-supplied in.Seats overwrite an existing server-recorded peer seat.
	for _, st := range in.Seats {
		if st.Role == "" || st.Route == "" || st.Role == in.Role {
			continue
		}
		if existing, exists := serverSeats[st.Role]; exists {
			em, eok := byRoute[existing.Route]
			sm, sok := byRoute[st.Route]
			if existing.Route != st.Route || resolveEffectiveSeatModel(em, existing.Model, eok) != resolveEffectiveSeatModel(sm, st.Model, sok) {
				return provenance.HeterogeneityReport{
					CatalogVersion: provenance.VendorCatalogVersion,
					Allowed:        false,
					Grade:          "assisted_review",
					ReasonCode:     "ROLE_DEFINITION_CONFLICT",
					ReasonZH:       fmt.Sprintf("换席请求中的席位 %s 与服务端当前阵容冲突，已拒绝覆盖", st.Role),
					ReasonEN:       fmt.Sprintf("swap request seat %s contradicts server-recorded thread roster", st.Role),
				}, false
			}
			continue
		}
		order = append(order, st.Role)
		serverSeats[st.Role] = st
	}
	prevSeat, hadPrev := serverSeats[in.Role]
	if !hadPrev {
		order = append(order, in.Role)
	}
	serverSeats[in.Role] = streamSeatReq{Role: in.Role, Route: in.ToRoute, Model: in.ToModel}
	effective := make([]streamSeatReq, 0, len(order))
	for _, role := range order {
		effective = append(effective, serverSeats[role])
	}
	if len(effective) < 2 {
		// On a multi-seat thread with only one recorded seat, allow same-vendor tier shift on that role,
		// but block cross-vendor swap lacking peer provenance.
		if th != nil && th.Mode != "" && th.Mode != "solo" && (!hadPrev || prevSeat.Route != in.ToRoute) {
			return provenance.HeterogeneityReport{
				CatalogVersion: provenance.VendorCatalogVersion,
				Allowed:        false,
				Grade:          "assisted_review",
				ReasonCode:     "UNVERIFIED_OR_AMBIGUOUS_VENDOR",
				ReasonZH:       "多席会话缺少同伴席位记录，无法校验三家异源，禁止跨厂换席落盘",
				ReasonEN:       "multi-seat thread lacks peer seat provenance for cross-vendor swap check",
			}, false
		}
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

func (a *webApp) enforceHandoffHeterogeneity(w http.ResponseWriter, threadID, runID, fromRole, toRole, toRoute, toModel string) bool {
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
	if runID != "" {
		if th == nil {
			writeHeterogeneityConflict(w, provenance.HeterogeneityReport{
				CatalogVersion: provenance.VendorCatalogVersion, Allowed: false, Grade: "assisted_review",
				ReasonCode: "UNVERIFIED_OR_AMBIGUOUS_VENDOR",
				ReasonZH:   "跨席转交指定的来源回合不存在，禁止放行",
				ReasonEN:   "handoff source run_id not found in thread history",
			})
			return false
		}
		foundRun := false
		for _, turn := range th.Turns {
			if turn.RunID == runID {
				foundRun = true
				for _, st := range turn.Seats {
					add(st.Role, st.Route, st.Model)
				}
				break
			}
		}
		if !foundRun {
			writeHeterogeneityConflict(w, provenance.HeterogeneityReport{
				CatalogVersion: provenance.VendorCatalogVersion, Allowed: false, Grade: "assisted_review",
				ReasonCode: "UNVERIFIED_OR_AMBIGUOUS_VENDOR",
				ReasonZH:   fmt.Sprintf("跨席转交指定的来源回合 %s 不存在，禁止放行", runID),
				ReasonEN:   fmt.Sprintf("handoff source run_id %s not found in thread", runID),
			})
			return false
		}
	} else if th != nil && len(th.Turns) > 0 {
		byRole, order = reconstructThreadRosterLocked(th)
	}
	if _, hasFrom := byRole[fromRole]; !hasFrom {
		if runID != "" || len(byRole) >= 2 {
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

func (a *webApp) validateStreamInput(w http.ResponseWriter, in *streamRequest) bool {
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

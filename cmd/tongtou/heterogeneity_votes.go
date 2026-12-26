package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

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

func votesHaveModernProvenance(votes []seatVoteRecord) bool {
	for _, v := range votes {
		if strings.TrimSpace(v.CatalogVersion) != "" || len(v.VendorFamilies) > 0 {
			return true
		}
	}
	return false
}

func verifyVoteProvenanceFields(v seatVoteRecord, res provenance.VendorResolution, requireModern bool) bool {
	cv := strings.TrimSpace(v.CatalogVersion)
	hasCat := cv != ""
	hasFam := len(v.VendorFamilies) > 0
	if requireModern || hasCat || hasFam {
		if cv != provenance.VendorCatalogVersion || len(v.VendorFamilies) == 0 {
			return false
		}
		got := slices.Clone(v.VendorFamilies)
		want := slices.Clone(res.Families)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return false
		}
	}
	return true
}

// checkVotesHeterogeneity verifies pairwise vendor-family disjointness and frozen catalog metadata across voter seats.
func checkVotesHeterogeneity(votes []seatVoteRecord) bool {
	if len(votes) < 2 {
		return true
	}
	modern := votesHaveModernProvenance(votes)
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
		ls := provenance.LineupSeat{
			Role:          v.Role,
			Route:         route,
			Provider:      prov,
			Model:         strings.TrimSpace(v.Model),
			ProviderTrust: seatProviderTrust(route, prov, ""),
		}
		if !verifyVoteProvenanceFields(v, provenance.ResolveSeatVendorFamilies(ls), modern) {
			return false
		}
		seats = append(seats, ls)
	}
	return provenance.EvaluateLineupHeterogeneity(seats).Allowed
}

func checkBriefRequestsHeterogeneity(reqs []briefSeatDispatch) provenance.HeterogeneityReport {
	lineup := make([]provenance.LineupSeat, len(reqs))
	for i, s := range reqs {
		lineup[i] = provenance.LineupSeat{
			Role:          s.Role,
			Route:         s.Route,
			Provider:      s.Provider,
			Model:         s.Model,
			ProviderTrust: seatProviderTrust(s.Route, s.Provider, s.ProviderTrust),
		}
	}
	return provenance.EvaluateLineupHeterogeneity(lineup)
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

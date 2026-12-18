package main

import (
	"errors"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

type provenanceSeat struct {
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	RouteType   string `json:"route_type"`
	GatewayHost string `json:"gateway_host,omitempty"`
}

type provenanceRequest struct {
	Mode        string           `json:"mode"`
	PolicyMode  string           `json:"policy_mode,omitempty"`
	Author      provenanceSeat   `json:"author"`
	Reviewers   []provenanceSeat `json:"reviewers"`
	FourthBlade *provenanceSeat  `json:"fourth_blade"`
}

type provenancePreview struct {
	Grade    string `json:"grade"`
	ReasonEN string `json:"reason_en"`
	ReasonZH string `json:"reason_zh"`
}

func previewGrade(grade, en, zh string) provenancePreview {
	return provenancePreview{
		Grade:    grade,
		ReasonEN: "Preview only. " + en + " Accounts and upstream routes remain unverified.",
		ReasonZH: "仅供预演。" + zh + "账号与上游路由尚未核实。",
	}
}

// Only an exact catalog match can stand in for an official route in a preview.
// CLI and API entries can share names. Local presets never qualify as official APIs.
func (s provenanceSeat) official() bool {
	switch s.RouteType {
	case adapter.TransportOfficialCLI:
		for _, spec := range officialSeatSpecs {
			if s.Name == spec.name && s.Provider == spec.provider {
				return true
			}
		}
	case "official_api":
		p, ok := adapter.LookupOpenAICompatPreset(s.Name)
		return ok && !p.LocalLoopback && s.Provider == p.Provider
	}
	return false
}

func (s provenanceSeat) validate() error {
	if strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Provider) == "" {
		return errors.New("seat name and provider are required")
	}
	switch s.RouteType {
	case adapter.TransportOfficialCLI, "official_api", "local", "custom":
		return nil
	default:
		return errors.New("invalid seat route_type")
	}
}

func checkProvenance(in provenanceRequest) (any, error) {
	if in.Mode != "solo" && in.Mode != "multi" {
		return nil, errors.New("mode must be solo or multi")
	}
	if len(in.Reviewers) > 2 {
		return nil, errors.New("at most two reviewers are supported")
	}
	if err := in.Author.validate(); err != nil {
		return nil, err
	}
	if in.Mode == "solo" {
		return previewGrade("solo_draft", "A solo draft has no independent review.", "单席草稿没有独立审查。"), nil
	}

	// The optional blade can expose a conflict but cannot fill a missing review seat.
	reviewers := in.Reviewers
	if in.FourthBlade != nil {
		reviewers = append(reviewers[:len(reviewers):len(reviewers)], *in.FourthBlade)
	}
	for _, seat := range reviewers {
		if err := seat.validate(); err != nil {
			return nil, err
		}
	}
	if in.PolicyMode != "" && in.PolicyMode != provenance.PolicyStrict && in.PolicyMode != provenance.PolicyBalanced && in.PolicyMode != provenance.PolicyFast {
		return nil, errors.New("policy_mode must be strict, balanced or fast")
	}
	return previewReviewWithPolicy(in.Author, reviewers, len(in.Reviewers), in.PolicyMode), nil
}

func previewReview(author provenanceSeat, reviewers []provenanceSeat, primaryCount int) provenancePreview {
	return previewReviewWithPolicy(author, reviewers, primaryCount, "")
}

func previewReviewWithPolicy(author provenanceSeat, reviewers []provenanceSeat, primaryCount int, policyMode string) provenancePreview {
	// Under strict policy, custom seats sharing the same gateway host cannot be treated as heterogeneous.
	if policyMode == provenance.PolicyStrict {
		hosts := map[string]bool{}
		allSeats := append([]provenanceSeat{author}, reviewers...)
		for _, seat := range allSeats {
			if seat.RouteType == "custom" {
				if h := strings.ToLower(strings.TrimSpace(seat.GatewayHost)); h != "" {
					if hosts[h] {
						return previewGrade(provenance.HeterogeneityUnverified,
							"Multiple seats share the same custom gateway host under strict mode.",
							"严格模式下多个席位共用同一自定义网关主机，无法核验异构独立性。")
					}
					hosts[h] = true
				}
			}
		}
	}
	// Under balanced/fast policy, allow custom seats to participate by logical vendor family.
	if policyMode == provenance.PolicyBalanced || policyMode == provenance.PolicyFast {
		hasCustom := author.RouteType == "custom"
		for _, seat := range reviewers {
			if seat.RouteType == "custom" {
				hasCustom = true
			}
		}
		if hasCustom {
			return previewCustomGateway(author, reviewers, primaryCount)
		}
	}
	// Model distinct hypothetical accounts and no nested calls. Never issue a vote or stamp.
	record := provenance.AuthorRecordV2{
		OriginSeat: author.Name, AuthorProviders: []string{author.Provider},
		AuthorAccounts: []string{"preview-author"}, NestedStatus: provenance.NestedNone,
		ProviderTrust: provenance.ProviderTrustOfficial, TransportKind: author.RouteType,
	}
	officialAuthor := author.official()
	unverified := !officialAuthor
	seen := make(map[string]bool)
	duplicate := false
	for _, seat := range reviewers {
		if !officialAuthor || !seat.official() {
			unverified = true
			continue
		}
		vote := provenance.ReviewVoteV2{
			SeatRole: seat.Name, ProviderID: seat.Provider, AccountID: "preview-review-" + seat.Provider,
			NestedStatus: provenance.NestedNone, ProviderTrust: provenance.ProviderTrustOfficial,
			TransportKind: seat.RouteType,
		}
		if !provenance.EligibleReviewer(record, vote) {
			return previewGrade("self_review_blocked",
				"A reviewer shares the author's seat or provider.", "审席与作者席位或厂商相同，已阻止自审。")
		}
		duplicate = duplicate || seen[seat.Provider]
		seen[seat.Provider] = true
	}
	switch {
	case unverified:
		return previewGrade("unverified_route",
			"A local, custom or mismatched route cannot establish independence.", "本地、自定义或与内置目录不符的路由无法证明独立性。")
	case primaryCount < 2:
		return previewGrade("assisted_review",
			"Two primary reviewers are required. The optional seat cannot replace one.", "需要两名主审，第四席不能替补。")
	case duplicate:
		return previewGrade("assisted_review",
			"Review seats share a provider and can only assist.", "审席厂商重复，仅能辅助审查。")
	default:
		return previewGrade("cross_vendor_eligible",
			"The author and both primary reviewers use three distinct providers.", "作者和两名主审分属三家厂商，满足跨厂编组条件。")
	}
}

func previewCustomGateway(author provenanceSeat, reviewers []provenanceSeat, primaryCount int) provenancePreview {
	if !author.official() && author.RouteType != "custom" {
		return previewGrade("unverified_route",
			"A local or mismatched route cannot establish independence.", "本地或与内置目录不符的路由无法证明独立性。")
	}
	authorProv := strings.ToLower(strings.TrimSpace(author.Provider))
	seen := make(map[string]bool)
	duplicate := false
	unverified := false
	for _, seat := range reviewers {
		if !seat.official() && seat.RouteType != "custom" {
			unverified = true
			continue
		}
		revProv := strings.ToLower(strings.TrimSpace(seat.Provider))
		if strings.EqualFold(seat.Name, author.Name) || revProv == authorProv {
			return previewGrade("self_review_blocked",
				"A reviewer shares the author's seat or logical vendor family.", "审席与作者席位或逻辑厂商相同，已阻止自审。")
		}
		duplicate = duplicate || seen[revProv]
		seen[revProv] = true
	}
	switch {
	case unverified:
		return previewGrade("unverified_route",
			"A local or mismatched route cannot establish independence.", "本地或与内置目录不符的路由无法证明独立性。")
	case primaryCount < 2:
		return previewGrade("assisted_review",
			"Two primary reviewers are required. The optional seat cannot replace one.", "需要两名主审，第四席不能替补。")
	case duplicate:
		return previewGrade("assisted_review",
			"Review seats share a logical vendor family and can only assist.", "审席逻辑厂商重复，仅能辅助审查。")
	default:
		return previewGrade("custom_gateway_independent",
			"Custom Gateway: distinct logical vendor families in balanced/fast mode (not official-direct verified).",
			"自定义网关：均衡/快速模式下逻辑厂商互异（非官方直连核验）。")
	}
}

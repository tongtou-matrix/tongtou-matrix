package main

import (
	"errors"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

type provenanceSeat struct {
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	RouteType string `json:"route_type"`
}

type provenanceRequest struct {
	Mode        string           `json:"mode"`
	Author      provenanceSeat   `json:"author"`
	Reviewers   []provenanceSeat `json:"reviewers"`
	FourthBlade *provenanceSeat  `json:"fourth_blade"`
}

type lineupProvenanceRequest struct {
	Seats []streamSeatReq `json:"seats"`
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
	return previewReview(in.Author, reviewers, len(in.Reviewers)), nil
}

func previewReview(author provenanceSeat, reviewers []provenanceSeat, primaryCount int) provenancePreview {
	// Model distinct hypothetical accounts and no nested calls. Never issue a vote or stamp.
	authorFam := provenance.CanonicalVendorFamily(author.Provider)
	if authorFam == "" {
		authorFam = author.Provider
	}
	record := provenance.AuthorRecordV2{
		OriginSeat: author.Name, AuthorProviders: []string{authorFam},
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
		seatFam := provenance.CanonicalVendorFamily(seat.Provider)
		if seatFam == "" {
			seatFam = seat.Provider
		}
		vote := provenance.ReviewVoteV2{
			SeatRole: seat.Name, ProviderID: seatFam, AccountID: "preview-review-" + seatFam,
			NestedStatus: provenance.NestedNone, ProviderTrust: provenance.ProviderTrustOfficial,
			TransportKind: seat.RouteType,
		}
		if !provenance.EligibleReviewer(record, vote) {
			return previewGrade("self_review_blocked",
				"A reviewer shares the author's seat or provider.", "审席与作者席位或厂商相同，已阻止自审。")
		}
		duplicate = duplicate || seen[seatFam]
		seen[seatFam] = true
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

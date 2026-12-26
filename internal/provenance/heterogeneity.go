package provenance

import (
	"fmt"
	"slices"
	"strings"
)

// VendorCatalogVersion versions the server-side route/model -> vendor family catalog.
const VendorCatalogVersion = "2026.12.v1"

const (
	VendorStatusResolved        = "resolved"
	VendorStatusSimulated       = "simulated"
	VendorStatusUnknown         = "unknown"
	VendorStatusAmbiguous       = "ambiguous"
	VendorStatusUnverifiedRelay = "unverified_relay"
)

// LineupSeat describes one seat's configured route, model, and trust metadata.
type LineupSeat struct {
	Role          string `json:"role"`
	Route         string `json:"route"`
	Provider      string `json:"provider,omitempty"`
	Model         string `json:"model,omitempty"`
	ProviderTrust string `json:"provider_trust,omitempty"`
}

// VendorResolution is the canonical vendor-family resolution for a single seat.
type VendorResolution struct {
	Role           string   `json:"role"`
	Route          string   `json:"route"`
	Model          string   `json:"model,omitempty"`
	Families       []string `json:"families,omitempty"`
	Status         string   `json:"status"`
	CatalogVersion string   `json:"catalog_version"`
}

// VendorConflict describes a blocking pairwise or resolution heterogeneity conflict.
type VendorConflict struct {
	SeatA  string `json:"seat_a"`
	SeatB  string `json:"seat_b,omitempty"`
	RouteA string `json:"route_a"`
	RouteB string `json:"route_b,omitempty"`
	Family string `json:"family,omitempty"`
	Kind   string `json:"kind"` // "same_vendor_family" | "unknown_vendor" | "ambiguous_vendor" | "unverified_relay" | "mixed_simulated"
	Reason string `json:"reason"`
}

// HeterogeneityReport is the authoritative server verdict for a multi-seat lineup.
type HeterogeneityReport struct {
	CatalogVersion string             `json:"catalog_version"`
	Allowed        bool               `json:"allowed"`
	Grade          string             `json:"grade"`
	ReasonCode     string             `json:"reason_code,omitempty"`
	ReasonZH       string             `json:"reason_zh,omitempty"`
	ReasonEN       string             `json:"reason_en,omitempty"`
	Resolutions    []VendorResolution `json:"resolutions"`
	Conflicts      []VendorConflict   `json:"conflicts,omitempty"`
}

// CanonicalVendorFamily maps raw provider or model-family tokens to a single canonical vendor family.
func CanonicalVendorFamily(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "cli:")
	s = strings.TrimPrefix(s, "api:")
	s = strings.TrimPrefix(s, "sub:")
	switch s {
	case "anthropic", "claude", "agy-claude", "agy_claude":
		return "anthropic"
	case "google", "gemini", "agy", "antigravity":
		return "google"
	case "openai", "codex", "gpt":
		return "openai"
	case "xai", "grok":
		return "xai"
	case "deepseek":
		return "deepseek"
	case "qwen", "alibaba", "qwen-coding", "dashscope":
		return "qwen"
	case "kimi", "moonshot", "kimi-coding":
		return "kimi"
	case "glm", "zhipu", "zhipuai", "glm-coding":
		return "glm"
	case "minimax", "minimax-coding":
		return "minimax"
	case "doubao", "bytedance", "ark", "doubao-coding":
		return "doubao"
	case "simulated", "sim", "offline":
		return "simulated"
	default:
		return ""
	}
}

func modelVendorFamily(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ""
	}
	if fam := CanonicalVendorFamily(m); fam != "" {
		return fam
	}
	if p := ModelProvider(m); p != "" {
		return CanonicalVendorFamily(p)
	}
	switch {
	case strings.Contains(m, "claude") || strings.Contains(m, "sonnet") || strings.Contains(m, "opus") || strings.Contains(m, "haiku"):
		return "anthropic"
	case strings.Contains(m, "gemini"):
		return "google"
	case strings.Contains(m, "grok"):
		return "xai"
	case strings.Contains(m, "gpt") || strings.Contains(m, "codex") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4"):
		return "openai"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "qwen"):
		return "qwen"
	case strings.Contains(m, "kimi") || strings.Contains(m, "moonshot"):
		return "kimi"
	case strings.Contains(m, "glm"):
		return "glm"
	case strings.Contains(m, "minimax"):
		return "minimax"
	case strings.Contains(m, "doubao"):
		return "doubao"
	default:
		return ""
	}
}

// ResolveSeatVendorFamilies resolves one seat's underlying model vendor family set from the versioned catalog.
func ResolveSeatVendorFamilies(seat LineupSeat) VendorResolution {
	res := VendorResolution{
		Role:           strings.TrimSpace(seat.Role),
		Route:          strings.TrimSpace(seat.Route),
		Model:          strings.TrimSpace(seat.Model),
		CatalogVersion: VendorCatalogVersion,
	}
	route := strings.ToLower(res.Route)
	prov := strings.ToLower(strings.TrimSpace(seat.Provider))
	trust := strings.ToLower(strings.TrimSpace(seat.ProviderTrust))
	if trust == ProviderTrustUnverifiedRelay || strings.HasPrefix(route, "custom:") || strings.HasPrefix(prov, "custom:") {
		res.Status = VendorStatusUnverifiedRelay
		return res
	}
	if route == "sim:offline" || prov == "simulated" {
		res.Status = VendorStatusSimulated
		res.Families = []string{"simulated"}
		return res
	}
	mdlFam := modelVendorFamily(res.Model)
	if route == "cli:agy" {
		if res.Model == "" {
			res.Status = VendorStatusResolved
			res.Families = []string{"google"}
			return res
		}
		if mdlFam == "google" || mdlFam == "anthropic" {
			res.Status = VendorStatusResolved
			res.Families = []string{mdlFam}
			return res
		}
		res.Status = VendorStatusAmbiguous
		return res
	}
	if route == "local:ollama" || strings.HasPrefix(route, "local:") {
		if mdlFam != "" {
			res.Status = VendorStatusResolved
			res.Families = []string{mdlFam}
			return res
		}
		res.Status = VendorStatusUnknown
		return res
	}
	routeFam := routeCatalogFamily(route, prov)
	if routeFam == "" {
		res.Status = VendorStatusUnknown
		return res
	}
	// Multi-model domestic coding plans (e.g. sub:doubao-coding running deepseek) carry both billing host and model family.
	if strings.HasPrefix(route, "sub:") && mdlFam != "" && mdlFam != routeFam {
		fams := []string{routeFam, mdlFam}
		slices.Sort(fams)
		res.Status = VendorStatusResolved
		res.Families = fams
		return res
	}
	if mdlFam != "" && mdlFam != routeFam {
		res.Status = VendorStatusAmbiguous
		return res
	}
	res.Status = VendorStatusResolved
	res.Families = []string{routeFam}
	return res
}

func routeCatalogFamily(route, prov string) string {
	switch route {
	case "cli:agy-claude", "cli:claude", "api:anthropic", "sub:claude":
		return "anthropic"
	case "cli:gemini", "api:gemini":
		return "google"
	case "cli:codex", "api:openai":
		return "openai"
	case "cli:grok", "api:grok":
		return "xai"
	case "api:deepseek":
		return "deepseek"
	case "cli:qwen", "api:qwen", "sub:qwen-coding":
		return "qwen"
	case "cli:kimi", "api:kimi", "sub:kimi-coding":
		return "kimi"
	case "api:glm", "sub:glm-coding":
		return "glm"
	case "api:minimax", "sub:minimax-coding":
		return "minimax"
	case "api:doubao", "sub:doubao-coding":
		return "doubao"
	}
	if route == "" && prov != "" {
		return CanonicalVendorFamily(prov)
	}
	return ""
}

// EvaluateLineupHeterogeneity performs pairwise vendor-family intersection across all seats.
// Any intersection, unknown/ambiguous vendor, unverified relay, or mixed simulated lineup fails closed.
func EvaluateLineupHeterogeneity(seats []LineupSeat) HeterogeneityReport {
	rep := HeterogeneityReport{
		CatalogVersion: VendorCatalogVersion,
		Resolutions:    make([]VendorResolution, len(seats)),
	}
	if len(seats) <= 1 {
		for i, st := range seats {
			rep.Resolutions[i] = ResolveSeatVendorFamilies(st)
		}
		rep.Allowed = true
		rep.Grade = "solo"
		return rep
	}
	simCount := 0
	for i, st := range seats {
		r := ResolveSeatVendorFamilies(st)
		rep.Resolutions[i] = r
		if r.Status == VendorStatusSimulated {
			simCount++
		}
	}
	if simCount == len(seats) {
		rep.Allowed = true
		rep.Grade = "simulated"
		return rep
	}
	if simCount > 0 {
		rep.Allowed = false
		rep.Grade = "mixed_demo"
		rep.ReasonCode = "MIXED_SIMULATED"
		rep.ReasonZH = "离线演示席位与真实席位混编，禁止确认"
		rep.ReasonEN = "Cannot mix offline demo seats with live provider seats"
		rep.Conflicts = append(rep.Conflicts, VendorConflict{
			SeatA: seats[0].Role, RouteA: seats[0].Route, Kind: "mixed_simulated", Reason: rep.ReasonEN,
		})
		return rep
	}
	for _, r := range rep.Resolutions {
		if r.Status != VendorStatusResolved || len(r.Families) == 0 {
			kind := r.Status + "_vendor"
			if r.Status == VendorStatusUnverifiedRelay {
				kind = VendorStatusUnverifiedRelay
			}
			rep.Conflicts = append(rep.Conflicts, VendorConflict{
				SeatA:  r.Role,
				RouteA: r.Route,
				Kind:   kind,
				Reason: fmt.Sprintf("seat %s (%s) has %s vendor identity", r.Role, r.Route, r.Status),
			})
		}
	}
	for i := 0; i < len(rep.Resolutions); i++ {
		for j := i + 1; j < len(rep.Resolutions); j++ {
			a, b := rep.Resolutions[i], rep.Resolutions[j]
			if shared := firstSharedFamily(a.Families, b.Families); shared != "" {
				rep.Conflicts = append(rep.Conflicts, VendorConflict{
					SeatA:  a.Role,
					SeatB:  b.Role,
					RouteA: a.Route,
					RouteB: b.Route,
					Family: shared,
					Kind:   "same_vendor_family",
					Reason: fmt.Sprintf("%s (%s) and %s (%s) share vendor family %s", a.Role, a.Route, b.Role, b.Route, shared),
				})
			}
		}
	}
	if len(rep.Conflicts) > 0 {
		rep.Allowed = false
		hasSame := false
		for _, c := range rep.Conflicts {
			if c.Kind == "same_vendor_family" {
				hasSame = true
				break
			}
		}
		if hasSame {
			rep.Grade = "same_vendor_warning"
			rep.ReasonCode = "SAME_VENDOR_FAMILY_COLLISION"
			c := rep.Conflicts[0]
			for _, item := range rep.Conflicts {
				if item.Kind == "same_vendor_family" {
					c = item
					break
				}
			}
			rep.ReasonZH = fmt.Sprintf("检测到同源厂商冲突（%s 与 %s 同属 %s），多席审查须分属不同底层厂商", c.SeatA, c.SeatB, c.Family)
			rep.ReasonEN = fmt.Sprintf("Same underlying vendor family (%s) across %s and %s; select distinct vendors", c.Family, c.SeatA, c.SeatB)
		} else {
			rep.Grade = "assisted_review"
			rep.ReasonCode = "UNVERIFIED_OR_AMBIGUOUS_VENDOR"
			c := rep.Conflicts[0]
			rep.ReasonZH = fmt.Sprintf("席位 %s（%s）底层厂商未知、存在歧义或为未核验中转，禁止确认", c.SeatA, c.RouteA)
			rep.ReasonEN = fmt.Sprintf("Seat %s (%s) has unknown, ambiguous, or unverified vendor provenance", c.SeatA, c.RouteA)
		}
		return rep
	}
	rep.Allowed = true
	rep.Grade = "cross_vendor_independent"
	return rep
}

func firstSharedFamily(a, b []string) string {
	for _, fa := range a {
		if slices.Contains(b, fa) {
			return fa
		}
	}
	return ""
}

package provenance

import "testing"

func TestResolveSeatVendorFamilies(t *testing.T) {
	cases := []struct {
		name       string
		seat       LineupSeat
		wantStatus string
		wantFams   []string
	}{
		{"agy default gemini", LineupSeat{Role: "lead", Route: "cli:agy"}, VendorStatusResolved, []string{"google"}},
		{"agy literal default", LineupSeat{Role: "lead", Route: "cli:agy", Model: "default"}, VendorStatusResolved, []string{"google"}},
		{"agy explicit gemini", LineupSeat{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"}, VendorStatusResolved, []string{"google"}},
		{"agy orchestrator alias", LineupSeat{Role: "lead", Route: "cli:agy", Model: "orchestrator"}, VendorStatusResolved, []string{"google"}},
		{"agy builtin claude", LineupSeat{Role: "lead", Route: "cli:agy", Model: "claude-sonnet-5-5"}, VendorStatusResolved, []string{"anthropic"}},
		{"agy multi-family ambiguous", LineupSeat{Role: "lead", Route: "cli:agy", Model: "gemini-claude"}, VendorStatusAmbiguous, nil},
		{"agy raw provider name ambiguous", LineupSeat{Role: "lead", Route: "cli:agy", Model: "anthropic"}, VendorStatusAmbiguous, nil},
		{"agy unknown model ambiguous", LineupSeat{Role: "lead", Route: "cli:agy", Model: "mystery-model-9"}, VendorStatusAmbiguous, nil},
		{"agy-claude route", LineupSeat{Role: "blade", Route: "cli:agy-claude", Model: "claude-opus-5-5"}, VendorStatusResolved, []string{"anthropic"}},
		{"standalone claude", LineupSeat{Role: "deputy_a", Route: "cli:claude", Model: "claude-sonnet-5-5"}, VendorStatusResolved, []string{"anthropic"}},
		{"api gemini", LineupSeat{Role: "deputy_b", Route: "api:gemini", Model: "gemini-3.5-pro"}, VendorStatusResolved, []string{"google"}},
		{"codex cli", LineupSeat{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"}, VendorStatusResolved, []string{"openai"}},
		{"grok cli", LineupSeat{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"}, VendorStatusResolved, []string{"xai"}},
		{"sub doubao running deepseek", LineupSeat{Role: "deputy_a", Route: "sub:doubao-coding", Model: "deepseek-v3"}, VendorStatusResolved, []string{"deepseek", "doubao"}},
		{"sub doubao unknown model ambiguous", LineupSeat{Role: "deputy_a", Route: "sub:doubao-coding", Model: "mystery"}, VendorStatusAmbiguous, nil},
		{"real route offline ambiguous", LineupSeat{Role: "deputy_a", Route: "cli:grok", Model: "offline"}, VendorStatusAmbiguous, nil},
		{"custom relay blocked", LineupSeat{Role: "deputy_b", Route: "custom:gw-1", Provider: "custom:gw-1", ProviderTrust: ProviderTrustUnverifiedRelay}, VendorStatusUnverifiedRelay, nil},
		{"unlisted local route blocked", LineupSeat{Role: "deputy_b", Route: "local:unlisted", Model: "deepseek-v3"}, VendorStatusUnknown, nil},
		{"unknown route blocked", LineupSeat{Role: "deputy_b", Route: "api:unknown-x"}, VendorStatusUnknown, nil},
		{"ollama unknown model", LineupSeat{Role: "deputy_b", Route: "local:ollama", Model: "my-custom-lora"}, VendorStatusUnknown, nil},
		{"ollama deepseek model", LineupSeat{Role: "deputy_b", Route: "local:ollama", Model: "deepseek-r1:32b"}, VendorStatusResolved, []string{"deepseek"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveSeatVendorFamilies(tc.seat)
			if got.CatalogVersion != VendorCatalogVersion {
				t.Fatalf("catalog version = %q, want %q", got.CatalogVersion, VendorCatalogVersion)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q (families=%v)", got.Status, tc.wantStatus, got.Families)
			}
			if len(got.Families) != len(tc.wantFams) {
				t.Fatalf("families = %v, want %v", got.Families, tc.wantFams)
			}
			for i := range tc.wantFams {
				if got.Families[i] != tc.wantFams[i] {
					t.Fatalf("families[%d] = %q, want %q", i, got.Families[i], tc.wantFams[i])
				}
			}
		})
	}
}

func TestEvaluateLineupHeterogeneity(t *testing.T) {
	t.Run("flagship 3 distinct vendors allowed", func(t *testing.T) {
		rep := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
		})
		if !rep.Allowed || rep.Grade != "cross_vendor_independent" || len(rep.Conflicts) != 0 {
			t.Fatalf("expected allowed flagship trio, got %+v", rep)
		}
	})

	t.Run("agy-claude and standalone claude blocked", func(t *testing.T) {
		rep := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "cli:agy-claude", Model: "claude-sonnet-5-5"},
			{Role: "deputy_a", Route: "cli:claude", Model: "claude-opus-5-5"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
		})
		if rep.Allowed || rep.ReasonCode != "SAME_VENDOR_FAMILY_COLLISION" || len(rep.Conflicts) == 0 || rep.Conflicts[0].Family != "anthropic" {
			t.Fatalf("expected anthropic collision block, got %+v", rep)
		}
	})

	t.Run("agy gemini and api gemini blocked", func(t *testing.T) {
		rep := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			{Role: "deputy_b", Route: "api:gemini", Model: "gemini-3.5-pro"},
		})
		if rep.Allowed || rep.ReasonCode != "SAME_VENDOR_FAMILY_COLLISION" || len(rep.Conflicts) == 0 || rep.Conflicts[0].Family != "google" {
			t.Fatalf("expected google collision block, got %+v", rep)
		}
	})

	t.Run("agy multi-family gemini-claude blocked", func(t *testing.T) {
		rep := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-claude"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			{Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"},
		})
		if rep.Allowed || rep.ReasonCode != "UNVERIFIED_OR_AMBIGUOUS_VENDOR" {
			t.Fatalf("expected ambiguous gemini-claude block, got %+v", rep)
		}
	})

	t.Run("sub doubao running deepseek vs api deepseek blocked", func(t *testing.T) {
		rep := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "sub:doubao-coding", Model: "deepseek-v3"},
			{Role: "deputy_a", Route: "api:deepseek", Model: "deepseek-chat"},
			{Role: "deputy_b", Route: "cli:grok", Model: "grok-4.7"},
		})
		if rep.Allowed || rep.ReasonCode != "SAME_VENDOR_FAMILY_COLLISION" || rep.Conflicts[0].Family != "deepseek" {
			t.Fatalf("expected deepseek intersection block, got %+v", rep)
		}
	})

	t.Run("unverified custom relay blocked", func(t *testing.T) {
		rep := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"},
			{Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"},
			{Role: "deputy_b", Route: "custom:relay-1", Provider: "custom:relay-1", ProviderTrust: ProviderTrustUnverifiedRelay},
		})
		if rep.Allowed || rep.ReasonCode != "UNVERIFIED_OR_AMBIGUOUS_VENDOR" {
			t.Fatalf("expected unverified relay block, got %+v", rep)
		}
	})

	t.Run("all simulated demo allowed, mixed demo blocked", func(t *testing.T) {
		demo := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "sim:offline"},
			{Role: "deputy_a", Route: "sim:offline"},
			{Role: "deputy_b", Route: "sim:offline"},
		})
		if !demo.Allowed || demo.Grade != "simulated" {
			t.Fatalf("expected pure demo allowed, got %+v", demo)
		}
		mixed := EvaluateLineupHeterogeneity([]LineupSeat{
			{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"},
			{Role: "deputy_a", Route: "sim:offline"},
		})
		if mixed.Allowed || mixed.ReasonCode != "MIXED_SIMULATED" {
			t.Fatalf("expected mixed demo blocked, got %+v", mixed)
		}
	})
}

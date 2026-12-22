package main

import "testing"

func TestInferStreamModeDualRoleSet(t *testing.T) {
	leadDeputyA := []streamSeatReq{
		{Role: "lead", Route: "cli:agy"},
		{Role: "deputy_a", Route: "cli:grok"},
	}
	twoSeatOmit := streamRequest{
		Seats:           leadDeputyA,
		PeerSeats:       nil,
		ConfiguredRoles: nil,
	}
	cases := []struct {
		name         string
		in           streamRequest
		existingMode string
		want         string
	}{
		{
			name: "configured_roles_lead_deputy_a",
			in:   streamRequest{ConfiguredRoles: []string{"lead", "deputy_a"}},
			want: "dual",
		},
		{
			name: "trio_session_two_speaking_seats",
			in: streamRequest{
				Seats:           leadDeputyA,
				ConfiguredRoles: []string{"lead", "deputy_a", "deputy_b"},
			},
			want: "trio",
		},
		{
			name: "configured_roles_lead_deputy_b",
			in:   streamRequest{ConfiguredRoles: []string{"lead", "deputy_b"}},
			want: "trio",
		},
		{
			name:         "empty_configured_roles_two_dispatched_seats",
			in:           twoSeatOmit,
			existingMode: "",
			want:         "dual",
		},
		{
			name:         "existing_trio_kept_on_two_seat_omit",
			in:           twoSeatOmit,
			existingMode: "trio",
			want:         "trio",
		},
		{
			name: "explicit_dual_kept",
			in: streamRequest{
				Mode:            "dual",
				Seats:           []streamSeatReq{{Role: "lead", Route: "cli:agy"}},
				ConfiguredRoles: []string{"lead", "deputy_a", "deputy_b"},
			},
			existingMode: "trio",
			want:         "dual",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvedStreamMode(tc.in, tc.existingMode); got != tc.want {
				t.Fatalf("resolvedStreamMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

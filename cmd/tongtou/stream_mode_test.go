package main

import "testing"

func TestInferStreamModeDualRoleSet(t *testing.T) {
	leadDeputyA := []streamSeatReq{
		{Role: "lead", Route: "cli:agy"},
		{Role: "deputy_a", Route: "cli:grok"},
	}
	cases := []struct {
		name string
		in   streamRequest
		want string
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
			name: "empty_configured_roles_two_dispatched_seats",
			in: streamRequest{
				Seats:           leadDeputyA,
				PeerSeats:       nil,
				ConfiguredRoles: nil,
			},
			want: "dual",
		},
		{
			name: "explicit_dual_kept",
			in: streamRequest{
				Mode:            "dual",
				Seats:           []streamSeatReq{{Role: "lead", Route: "cli:agy"}},
				ConfiguredRoles: []string{"lead", "deputy_a", "deputy_b"},
			},
			want: "dual",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvedStreamMode(tc.in); got != tc.want {
				t.Fatalf("resolvedStreamMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

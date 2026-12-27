package main

func resolvedStreamMode(in streamRequest, existingMode string) string {
	if in.Mode != "" {
		return in.Mode
	}
	if len(in.ConfiguredRoles) > 0 {
		return inferStreamMode(in)
	}
	if existingMode != "" {
		return existingMode
	}
	return inferStreamMode(in)
}

func existingThreadMode(th *studioThread) string {
	if th == nil {
		return ""
	}
	return th.Mode
}

func inferStreamMode(in streamRequest) string {
	if len(in.Seats) == 1 && len(in.PeerSeats) == 0 && len(in.ConfiguredRoles) < 2 {
		return "solo"
	}
	if len(in.Seats) == 4 {
		return "quad"
	}
	if isExactLeadDeputyARoleSet(in) {
		return "dual"
	}
	return "trio"
}

func isExactLeadDeputyARoleSet(in streamRequest) bool {
	roles := configuredOrDispatchedRoles(in)
	if len(roles) != 2 {
		return false
	}
	_, hasLead := roles["lead"]
	_, hasDeputyA := roles["deputy_a"]
	return hasLead && hasDeputyA
}

func configuredOrDispatchedRoles(in streamRequest) map[string]struct{} {
	seen := make(map[string]struct{})
	if len(in.ConfiguredRoles) > 0 {
		for _, r := range in.ConfiguredRoles {
			if r != "" {
				seen[r] = struct{}{}
			}
		}
		return seen
	}
	for _, list := range [][]streamSeatReq{in.Seats, in.PeerSeats} {
		for _, st := range list {
			if st.Role != "" {
				seen[st.Role] = struct{}{}
			}
		}
	}
	return seen
}

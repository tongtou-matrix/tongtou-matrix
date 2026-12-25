package main

import (
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func synthesisReplayOK(turn threadTurn) (bool, []string) {
	text := turn.Synthesis
	full := wholeFileDigest(text)
	short := wholeFileSHA16(text)
	caliber, evs, err := sealCaliberASynthesis(turn.RunID, text)
	if err != nil || caliber == "" || full == "" || short == "" {
		return false, evs
	}
	if turn.WholeFileSHA256 != full || turn.WholeFileSHA16 != short || turn.SynthesisSHA16 != short || turn.CaliberASHA16 != caliber {
		return false, evs
	}
	return true, evs
}

func verifiedSynthesisView(turn threadTurn) (string, string, bool) {
	text := turn.Synthesis
	full := wholeFileDigest(text)
	short := wholeFileSHA16(text)
	caliber, _, err := sealCaliberASynthesis(turn.RunID, text)
	if err != nil || caliber == "" || full == "" || short == "" {
		return "", "", false
	}
	if turn.WholeFileSHA256 != "" && !strings.EqualFold(turn.WholeFileSHA256, full) {
		return "", "", false
	}
	if turn.WholeFileSHA16 != "" && !strings.EqualFold(turn.WholeFileSHA16, short) {
		return "", "", false
	}
	if turn.SynthesisSHA16 != "" && !strings.EqualFold(turn.SynthesisSHA16, short) {
		return "", "", false
	}
	if turn.CaliberASHA16 != "" && !strings.EqualFold(turn.CaliberASHA16, caliber) {
		return "", "", false
	}
	return short, caliber, true
}

func votesMatchFrozenSeats(votes []seatVoteRecord, seats []threadSeatTurn) bool {
	if len(votes) == 0 || len(seats) == 0 {
		return false
	}
	byRole := map[string]threadSeatTurn{}
	for _, st := range seats {
		if _, dup := byRole[st.Role]; dup {
			return false
		}
		byRole[st.Role] = st
	}
	for _, v := range votes {
		st, ok := byRole[v.Role]
		if !ok {
			return false
		}
		voteP := strings.TrimSpace(v.Provider)
		seatP := strings.TrimSpace(st.Provider)
		if voteP == "" || seatP == "" {
			return false
		}
		voteID, err := seal.CanonicalIdentity(voteP)
		seatID, serr := seal.CanonicalIdentity(seatP)
		if err != nil || serr != nil {
			if !isVotePlaceholder(voteP) || voteP != seatP {
				return false
			}
		} else if voteID != seatID {
			return false
		}
		if strings.TrimSpace(st.Route) == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(st.Route)), "custom:") {
			continue
		}
		routeID, rerr := seal.CanonicalIdentity(st.Route)
		if rerr != nil {
			if !isVotePlaceholder(seatP) {
				return false
			}
			continue
		}
		if serr == nil && routeID != seatID {
			return false
		}
	}
	return true
}

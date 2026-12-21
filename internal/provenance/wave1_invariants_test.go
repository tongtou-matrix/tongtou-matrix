package provenance

import (
	"errors"
	"testing"
)

func TestWaveMut06(t *testing.T) {
	prev := SeatBinding{RouteEpoch: 2, TransportKind: "official_cli"}
	if err := ValidateSeatRebindEpoch(prev, prev); err != nil {
		t.Fatal(err)
	}
	next := prev
	next.RouteEpoch--
	if !errors.Is(ValidateSeatRebindEpoch(prev, next), ErrInvalidRouteEpochRebind) {
		t.Fatal("MUT-06 route epoch rollback")
	}
}

func TestWaveMut07(t *testing.T) {
	prev := SeatBinding{RouteEpoch: 2, TransportKind: "official_cli"}
	next := SeatBinding{RouteEpoch: 3, TransportKind: "api"}
	if err := ValidateSeatRebindEpoch(prev, next); err != nil {
		t.Fatal(err)
	}
	next.RouteEpoch--
	if !errors.Is(ValidateSeatRebindEpoch(prev, next), ErrRouteEpochMustIncrement) {
		t.Fatal("MUT-07 changed transport at unchanged epoch")
	}
}

func TestWaveMut08(t *testing.T) {
	_, _, author, vote, _ := studioFixture()
	if !EligibleReviewer(author, vote) {
		t.Fatal("independent reviewer rejected")
	}
	vote.AccountID = author.AuthorAccounts[0]
	if EligibleReviewer(author, vote) {
		t.Fatal("MUT-08 shared account")
	}
}

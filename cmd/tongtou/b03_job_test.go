package main

import (
	"errors"
	"slices"
	"testing"
)

func TestB03JobSuspendedAdmission(t *testing.T) {
	for _, tc := range []struct {
		fail string
		want []string
	}{
		{"assign", []string{"assign", "terminate"}},
		{"verify", []string{"assign", "verify", "terminate"}},
		{"resume", []string{"assign", "verify", "resume", "terminate"}},
		{"none", []string{"assign", "verify", "resume"}},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			var got []string
			denied := errors.New("denied")
			step := func(name string) func() error {
				return func() error {
					got = append(got, name)
					if name == tc.fail {
						return denied
					}
					return nil
				}
			}
			err := admitSuspended(step("assign"), step("verify"), step("resume"), step("terminate"))
			if !slices.Equal(got, tc.want) || (tc.fail == "none") != (err == nil) ||
				(err != nil && !errors.Is(err, denied)) {
				t.Fatalf("steps=%v err=%v", got, err)
			}
		})
	}
}

func TestB03JobDenialPreservesTerminationFailure(t *testing.T) {
	denied := errors.New("nested job denied")
	notDead := errors.New("termination unconfirmed")
	mustSkip := func() error { t.Fatal("proceeded past failed assignment"); return nil }
	err := admitSuspended(func() error { return denied }, mustSkip, mustSkip, func() error { return notDead })
	if !errors.Is(err, denied) || !errors.Is(err, notDead) {
		t.Fatal(err)
	}
}

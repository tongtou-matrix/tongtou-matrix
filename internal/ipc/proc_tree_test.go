package ipc

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestProcTreeIdentityReplay(t *testing.T) {
	var r TreeRegistry
	scope := TreeScope{Workspace: t.TempDir(), Seat: "test"}
	first, err := r.Reserve(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	h := make(chan struct{})
	original := first.Bind(45, 100, h)
	if !first.Matches(original) {
		t.Fatal("valid generation rejected")
	}
	for _, other := range []TreeIdentity{
		{46, 100, h, original.Generation}, {45, 101, h, original.Generation},
		{45, 100, make(chan struct{}), original.Generation}, {45, 100, h, original.Generation + 1},
	} {
		if first.Matches(other) {
			t.Fatalf("identity mismatch accepted: %+v", other)
		}
	}
	first.Finish(true)
	second, err := r.Reserve(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Finish(true)
	current := second.Bind(45, 100, h)
	if first.Matches(original) || second.Matches(original) || !second.Matches(current) {
		t.Fatal("replayed generation")
	}
	first.Finish(false)
	if r.Quarantined(scope) {
		t.Fatal("late completion contaminated new generation")
	}
}

func TestProcTreeDrainThenQuarantine(t *testing.T) {
	var r TreeRegistry
	dir := t.TempDir()
	scope := TreeScope{Workspace: filepath.Join(dir, "one"), Seat: "seat-a"}
	first, err := r.Reserve(t.Context(), scope)
	if err != nil {
		t.Fatal(err)
	}
	first.Bind(45, 100, make(chan struct{}))
	if d := time.Until(first.BeginDrain(time.Hour)); d <= 0 || d > 3*time.Second {
		t.Fatalf("invalid deadline %s", d)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := r.Reserve(ctx, scope); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("accepted while draining", err)
	}
	ready := make(chan error, 1)
	go func() { _, err := r.Reserve(t.Context(), scope); ready <- err }()
	first.Finish(false)
	first.Finish(true)
	if err := <-ready; !errors.Is(err, ErrTreeQuarantined) {
		t.Fatal("missed quarantine", err)
	}
	for _, s := range []TreeScope{
		{Workspace: scope.Workspace, Seat: "other"}, {Workspace: dir, Seat: "other"},
		{Workspace: filepath.Join(scope.Workspace, "..cache")}, {Workspace: t.TempDir(), Seat: scope.Seat},
	} {
		if _, err := r.Reserve(t.Context(), s); !errors.Is(err, ErrTreeQuarantined) {
			t.Fatalf("admitted %+v: %v", s, err)
		}
	}
	next, err := r.Reserve(t.Context(), TreeScope{Workspace: scope.Workspace + "-two", Seat: "other"})
	if err != nil {
		t.Fatal("blocked adjacent scope", err)
	}
	next.Finish(true)
}

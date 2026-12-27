package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func agyStreamRejects(model, work string) error {
	var callbacks atomic.Int32
	err := runStreamCLIOnce(context.Background(), "agy", seatExecSpec{
		Route: "cli:agy-claude", Model: model, Permission: "read_only", WorkDir: work,
		OnSubscriptionVerified: func(string) { callbacks.Add(1) },
	}, func(string, bool) {})
	if err == nil || callbacks.Load() != 0 || !strings.Contains(err.Error(), "unverified") {
		return fmt.Errorf("stream err=%v callbacks=%d", err, callbacks.Load())
	}
	return nil
}

func TestAGYOldMediumLosesToNewerBaseHigh(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	resetCLISubSnapshots()
	base, medium, high := "claude-sonnet-4-5", "claude-sonnet-4-5-medium", "claude-sonnet-4-5-high"
	entered, release := make(chan struct{}), make(chan struct{})
	var modelsN atomic.Int32
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	t.Cleanup(open)
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			if modelsN.Add(1) == 1 {
				close(entered)
				<-release
				return medium + "\n", 0, nil
			}
			return high + "\n", 0, nil
		default:
			return "", 1, nil
		}
	}
	work := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- agyStreamRejects(medium, work) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("medium probe did not start")
	}
	if got := refreshAGYStatus(context.Background(), "", base); got != "agy_builtin" || !agyModelVerified(high) {
		t.Fatalf("base high %s verified=%v", got, agyModelVerified(high))
	}
	open()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("medium probe stuck")
	}
	if agyModelVerified(medium) || !agyModelVerified(high) {
		t.Fatalf("medium=%v high=%v", agyModelVerified(medium), agyModelVerified(high))
	}
	if st, ok := readCLISubSnapshot("agy"); !ok || st != "agy_signed_in" || cliSnapshotAllows("agy-claude") {
		t.Fatalf("display %q %v", st, ok)
	}
}

func TestAGYOldBaseListDoesNotWriteAfterNewerList(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	resetCLISubSnapshots()
	base, low, high := "claude-sonnet-4-5", "claude-sonnet-4-5-low", "claude-sonnet-4-5-high"
	entered, release := make(chan struct{}), make(chan struct{})
	var modelsN atomic.Int32
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	t.Cleanup(open)
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			if modelsN.Add(1) == 1 {
				close(entered)
				<-release
				return low + "\n", 0, nil
			}
			return high + "\n", 0, nil
		default:
			return "", 1, nil
		}
	}
	work := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- agyStreamRejects(base, work) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("old base did not start")
	}
	if got := refreshAGYStatus(context.Background(), "", base); got != "agy_builtin" || !agyModelVerified(high) {
		t.Fatalf("newer list %s high=%v", got, agyModelVerified(high))
	}
	open()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old base stuck")
	}
	if agyModelVerified(low) || !agyModelVerified(high) {
		t.Fatalf("low=%v high=%v", agyModelVerified(low), agyModelVerified(high))
	}
	if st, ok := readCLISubSnapshot("agy"); !ok || st != "agy_signed_in" {
		t.Fatalf("display %q %v", st, ok)
	}
}

func TestAGYDefaultBaseFailureRevokesTier(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	resetCLISubSnapshots()
	var modelsN atomic.Int32
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			if modelsN.Add(1) == 1 {
				return agyDefaultSonnetModel + "\n", 0, nil
			}
			return "", 1, nil
		default:
			return "", 1, nil
		}
	}
	if got := refreshAGYStatus(context.Background(), "", agyDefaultSonnetModel); got != "agy_builtin" || !cliSnapshotAllows("agy-claude") {
		t.Fatalf("fresh %s", got)
	}
	if got := refreshAGYStatus(context.Background(), "", agyDefaultSonnetModel); got != "unverified" || cliSnapshotAllows("agy-claude") {
		t.Fatalf("revoked %s", got)
	}
	for _, key := range []string{"agy-claude:sonnet", "agy-claude"} {
		if st, ok := readCLISubSnapshot(key); !ok || st != "unverified" {
			t.Fatalf("%s %q %v", key, st, ok)
		}
	}
	probes := modelsN.Load()
	if err := agyStreamRejects(agyDefaultSonnetModel, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if modelsN.Load() <= probes {
		t.Fatal("stream did not probe")
	}
	if cliSnapshotAllows("agy-claude") {
		t.Fatal("stream revived default tier")
	}
}

package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func agyPassRejected(t *testing.T, got string) {
	t.Helper()
	if got == "agy_builtin" || requireSubscription("agy", got) == nil {
		t.Fatalf("dispatched %s", got)
	}
}

func TestAGYLateFailureDoesNotBorrowNewerSuccess(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	target := agyDefaultSonnetModel + "-medium"
	good := target + "\n"
	run := func(t *testing.T, block, lateCmd, lateBody string, lateCode int) {
		t.Helper()
		resetCLISubSnapshots()
		entered, release := make(chan struct{}), make(chan struct{})
		var once, closeOnce sync.Once
		open := func() { closeOnce.Do(func() { close(release) }) }
		t.Cleanup(open)
		bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
			cmd := strings.Join(argv, " ")
			if cmd == block {
				var blocked bool
				once.Do(func() { blocked = true; close(entered) })
				if blocked {
					<-release
					if lateCmd == "" || cmd == lateCmd {
						return lateBody, lateCode, nil
					}
				}
			}
			switch cmd {
			case "agy login --status":
				return "", 0, nil
			case "agy models":
				return good, 0, nil
			default:
				return "", 1, nil
			}
		}
		done := make(chan string, 1)
		go func() { done <- refreshAGYStatus(context.Background(), "", target) }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("late probe did not start")
		}
		newer := refreshAGYStatus(context.Background(), "", target)
		if newer != "agy_builtin" || !cliSnapshotAllows("agy-claude") {
			t.Fatalf("newer %s", newer)
		}
		open()
		select {
		case older := <-done:
			agyPassRejected(t, older)
			if cliSnapshotAllows("agy-claude") == false {
				t.Fatal("newer snapshot rolled back")
			}
			if st, ok := readCLISubSnapshot("agy-claude:sonnet"); !ok || st != "agy_builtin" {
				t.Fatalf("sonnet snap %q %v", st, ok)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("older probe stuck")
		}
	}
	t.Run("login", func(t *testing.T) { run(t, "agy login --status", "", "", 1) })
	t.Run("models", func(t *testing.T) { run(t, "agy models", "", "", 1) })
	t.Run("missing", func(t *testing.T) { run(t, "agy models", "", "claude-sonnet-4-5-medium\n", 0) })
}

func TestAGYOpusCommitDoesNotBlockSonnetFailure(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	resetCLISubSnapshots()
	entered, release := make(chan struct{}), make(chan struct{})
	var modelsN atomic.Int32
	var closeOnce sync.Once
	open := func() { closeOnce.Do(func() { close(release) }) }
	t.Cleanup(open)
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			if modelsN.Add(1) == 1 {
				close(entered)
				<-release
				return "", 1, nil
			}
			return agyDefaultOpusModel + "-medium\n", 0, nil
		default:
			return "", 1, nil
		}
	}
	sonnetDone := make(chan string, 1)
	go func() {
		sonnetDone <- refreshAGYStatus(context.Background(), "", agyDefaultSonnetModel+"-medium")
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("sonnet models did not start")
	}
	opus := refreshAGYStatus(context.Background(), "", agyDefaultOpusModel+"-medium")
	if opus != "agy_builtin" {
		t.Fatalf("opus %s", opus)
	}
	if st, ok := readCLISubSnapshot("agy-claude:opus"); !ok || st != "agy_builtin" {
		t.Fatalf("opus snap %q %v", st, ok)
	}
	open()
	select {
	case sonnet := <-sonnetDone:
		agyPassRejected(t, sonnet)
	case <-time.After(2 * time.Second):
		t.Fatal("sonnet probe stuck")
	}
	if st, ok := readCLISubSnapshot("agy-claude:opus"); !ok || st != "agy_builtin" {
		t.Fatalf("opus lost %q %v", st, ok)
	}
	if st, ok := readCLISubSnapshot("agy-claude:sonnet"); !ok || st != "unverified" {
		t.Fatalf("sonnet snap %q %v", st, ok)
	}
}

func TestClaudeWorkdirUnverifiedDoesNotBorrowVerified(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	dirA, dirB := t.TempDir(), t.TempDir()
	entered, release := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	var closeOnce sync.Once
	open := func() { closeOnce.Do(func() { close(release) }) }
	t.Cleanup(open)
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		if strings.Join(argv, " ") != "claude auth status --json" {
			return "", 1, nil
		}
		if n.Add(1) == 1 {
			close(entered)
			<-release
			return "", 1, nil
		}
		return `{"loggedIn":true,"authMethod":"oauth","apiProvider":"firstParty"}`, 0, nil
	}
	done := make(chan string, 1)
	go func() { done <- refreshClaudeStatus(context.Background(), dirA) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("dir A did not start")
	}
	verified := refreshClaudeStatus(context.Background(), dirB)
	if verified != "verified" || requireSubscription("claude", verified) != nil {
		t.Fatalf("dir B %s", verified)
	}
	open()
	select {
	case got := <-done:
		if got != "unverified" || requireSubscription("claude", got) == nil {
			t.Fatalf("dir A borrowed %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dir A stuck")
	}
	if st, ok := readCLISubSnapshot(claudeCacheKey(dirB)); !ok || st != "verified" {
		t.Fatalf("dir B snap %q %v", st, ok)
	}
	if st, ok := readCLISubSnapshot(claudeCacheKey(dirA)); !ok || st != "unverified" {
		t.Fatalf("dir A snap %q %v", st, ok)
	}
}

func TestAGYVerifiedModelTTL(t *testing.T) {
	oldExec, oldNow := bladeExecStatus, cliSubNow
	t.Cleanup(func() {
		bladeExecStatus, cliSubNow = oldExec, oldNow
		resetCLISubSnapshots()
	})
	base := time.Now()
	cliSubNow = func() time.Time { return base }
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		if strings.Join(argv, " ") == "agy login --status" {
			return "", 0, nil
		}
		return agyDefaultSonnetModel + "-medium\n", 0, nil
	}
	if got := refreshAGYStatus(context.Background(), "", agyDefaultSonnetModel+"-medium"); got != "agy_builtin" || !agyModelVerified(agyDefaultSonnetModel+"-medium") {
		t.Fatalf("fresh %s", got)
	}
	cliSubNow = func() time.Time { return base.Add(cliSubTTL + time.Second) }
	if agyModelVerified(agyDefaultSonnetModel+"-medium") || cliSnapshotAllows("agy-claude") {
		t.Fatal("expired model still allowed")
	}
}

func agyVerifiedCallbacks(status string) int {
	if requireSubscription("agy", status) == nil {
		return 1
	}
	return 0
}

func TestAGYThreeRequestKeepsNewerOpus(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	sonnet := agyDefaultSonnetModel + "-medium"
	opus := agyDefaultOpusModel + "-medium"
	run := func(t *testing.T, loginFail bool, bModels string, bCode int) {
		t.Helper()
		resetCLISubSnapshots()
		var loginN, modelsN atomic.Int32
		enteredA, enteredB := make(chan struct{}), make(chan struct{})
		releaseA, releaseB := make(chan struct{}), make(chan struct{})
		var onceA, onceB sync.Once
		openA := func() { onceA.Do(func() { close(releaseA) }) }
		openB := func() { onceB.Do(func() { close(releaseB) }) }
		t.Cleanup(func() { openA(); openB() })
		bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
			switch strings.Join(argv, " ") {
			case "agy login --status":
				if loginFail && loginN.Add(1) == 2 {
					close(enteredB)
					<-releaseB
					return "", 1, nil
				}
				if !loginFail {
					loginN.Add(1)
				}
				return "", 0, nil
			case "agy models":
				id := modelsN.Add(1)
				if id == 1 {
					close(enteredA)
					<-releaseA
					return sonnet + "\n", 0, nil
				}
				if !loginFail && id == 2 {
					close(enteredB)
					<-releaseB
					return bModels, bCode, nil
				}
				return opus + "\n", 0, nil
			default:
				return "", 1, nil
			}
		}
		aDone, bDone := make(chan string, 1), make(chan string, 1)
		go func() { aDone <- refreshAGYStatus(context.Background(), "", sonnet) }()
		select {
		case <-enteredA:
		case <-time.After(2 * time.Second):
			t.Fatal("A did not start")
		}
		go func() { bDone <- refreshAGYStatus(context.Background(), "", "") }()
		select {
		case <-enteredB:
		case <-time.After(2 * time.Second):
			t.Fatal("B did not start")
		}
		if c := refreshAGYStatus(context.Background(), "", opus); c != "agy_builtin" {
			t.Fatalf("C %s", c)
		}
		openB()
		select {
		case b := <-bDone:
			if loginFail && b != "unverified" {
				t.Fatalf("B %s", b)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("B stuck")
		}
		openA()
		select {
		case a := <-aDone:
			if a != "unverified" || agyVerifiedCallbacks(a) != 0 {
				t.Fatalf("A %s callbacks=%d", a, agyVerifiedCallbacks(a))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("A stuck")
		}
		if st, ok := readCLISubSnapshot("agy-claude:opus"); !ok || st != "agy_builtin" {
			t.Fatalf("opus %q %v", st, ok)
		}
		if st, ok := readCLISubSnapshot("agy-claude:sonnet"); !ok || st != "unverified" {
			t.Fatalf("sonnet %q %v", st, ok)
		}
		if loginFail {
			if st, ok := readCLISubSnapshot("agy"); !ok || st != "agy_signed_in" {
				t.Fatalf("agy %q %v", st, ok)
			}
		}
	}
	t.Run("login", func(t *testing.T) { run(t, true, "", 1) })
	t.Run("models", func(t *testing.T) { run(t, false, "", 1) })
	t.Run("nosonnet", func(t *testing.T) { run(t, false, opus+"\n", 0) })
}

func TestAGYNonDefaultReverseDoesNotRevive(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	target := "claude-sonnet-4-5-medium"
	var n atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	t.Cleanup(open)
	bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
		switch strings.Join(argv, " ") {
		case "agy login --status":
			return "", 0, nil
		case "agy models":
			if n.Add(1) == 1 {
				close(entered)
				<-release
				return target + "\n", 0, nil
			}
			return "gemini-4-neon\n", 0, nil
		default:
			return "", 1, nil
		}
	}
	done := make(chan string, 1)
	go func() { done <- refreshAGYStatus(context.Background(), "", target) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("old probe did not start")
	}
	if newer := refreshAGYStatus(context.Background(), "", target); newer != "unverified" || agyVerifiedCallbacks(newer) != 0 {
		t.Fatalf("newer %s", newer)
	}
	open()
	select {
	case older := <-done:
		if older != "unverified" || agyVerifiedCallbacks(older) != 0 || agyModelVerified(target) {
			t.Fatalf("revived %s verified=%v", older, agyModelVerified(target))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old probe stuck")
	}
}

func TestAGYBaseAndEffortDoNotClobber(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	base, full := "claude-sonnet-4-5", "claude-sonnet-4-5-medium"
	t.Run("base-after-effort-miss", func(t *testing.T) {
		resetCLISubSnapshots()
		entered, release := make(chan struct{}), make(chan struct{})
		var n atomic.Int32
		var once sync.Once
		open := func() { once.Do(func() { close(release) }) }
		t.Cleanup(open)
		bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
			switch strings.Join(argv, " ") {
			case "agy login --status":
				return "", 0, nil
			case "agy models":
				if n.Add(1) == 1 {
					close(entered)
					<-release
					return full + "\n", 0, nil
				}
				return "", 1, nil
			default:
				return "", 1, nil
			}
		}
		done := make(chan string, 1)
		go func() { done <- refreshAGYStatus(context.Background(), "", base) }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("base did not start")
		}
		if miss := refreshAGYStatus(context.Background(), "", full); miss != "unverified" {
			t.Fatalf("effort miss %s", miss)
		}
		open()
		select {
		case got := <-done:
			if got != "unverified" || agyModelVerified(full) {
				t.Fatalf("base revived %s verified=%v", got, agyModelVerified(full))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("base stuck")
		}
	})
	t.Run("base-fail-after-effort-hit", func(t *testing.T) {
		resetCLISubSnapshots()
		entered, release := make(chan struct{}), make(chan struct{})
		var n atomic.Int32
		var once sync.Once
		open := func() { once.Do(func() { close(release) }) }
		t.Cleanup(open)
		bladeExecStatus = func(_ context.Context, _ string, argv ...string) (string, int, error) {
			switch strings.Join(argv, " ") {
			case "agy login --status":
				return "", 0, nil
			case "agy models":
				if n.Add(1) == 1 {
					close(entered)
					<-release
					return "", 1, nil
				}
				return full + "\n", 0, nil
			default:
				return "", 1, nil
			}
		}
		done := make(chan string, 1)
		go func() { done <- refreshAGYStatus(context.Background(), "", base) }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("base did not start")
		}
		if hit := refreshAGYStatus(context.Background(), "", full); hit != "agy_builtin" || !agyModelVerified(full) {
			t.Fatalf("effort hit %s", hit)
		}
		open()
		select {
		case got := <-done:
			if got != "unverified" || !agyModelVerified(full) {
				t.Fatalf("base cleared medium %s verified=%v", got, agyModelVerified(full))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("base stuck")
		}
	})
}

func TestAGYStreamFailureDoesNotCallback(t *testing.T) {
	old := bladeExecStatus
	t.Cleanup(func() {
		bladeExecStatus = old
		resetCLISubSnapshots()
	})
	for _, key := range claudeOverrides {
		t.Setenv(key, "")
	}
	var execs atomic.Int32
	var callbacks atomic.Int32
	bladeExecStatus = func(context.Context, string, ...string) (string, int, error) {
		execs.Add(1)
		return "", 1, nil
	}
	err := runStreamCLIOnce(context.Background(), "agy", seatExecSpec{
		Route: "cli:agy-claude", Model: agyDefaultSonnetModel, Effort: "medium",
		Permission: "read_only", WorkDir: t.TempDir(),
		OnSubscriptionVerified: func(string) { callbacks.Add(1) },
	}, func(string, bool) {})
	if err == nil || execs.Load() == 0 || callbacks.Load() != 0 {
		t.Fatalf("err=%v execs=%d callbacks=%d", err, execs.Load(), callbacks.Load())
	}
}

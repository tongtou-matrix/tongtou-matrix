package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestV080BlockedApprovalAudit(t *testing.T) {
	dir := t.TempDir()
	const sid = "tt-blocked"
	for _, tc := range []struct{ cli, screen string }{
		{"claude", "Bash(git status)\nDo you want to proceed?\n1. Yes"},
		{"codex", "Run command: go test ./...\nYes, proceed (y)"},
		{"claude", "Bash(gofmt -w main.go)\nDo you want to proceed?\n1. Yes"},
		{"codex", "Run command: curl example.invalid\nYes, proceed (y)"},
	} {
		pane := trioPaneManifest{Role: "lead", CLI: tc.cli}
		probe := seatLiveProbe{PaneID: "%1", MatchedPID: 101, ScreenText: tc.screen}
		for i := 0; i < 2; i++ {
			wd := newTrioWatchdog(dir, sid, 0, 0, 0, true)
			wd.Runner = func(string, ...string) (string, error) { t.Fatal("unexpected tmux call"); return "", nil }
			events := 0
			wd.BusEmit = func(_, _, _, msg string) error {
				if strings.Contains(msg, "SEAT_NEEDS_USER") {
					events++
				}
				return nil
			}
			for _, auto := range []bool{true, true, false} {
				var snap watchSeatSnapshot
				wd.handleAwaitingUser("", pane, probe, wd.seatState("lead"), time.Now(), auto, &snap)
				if snap.State != watchStateNeedsUser || snap.Detail != "screen-text auto-approval disabled (manual confirmation required)" || events != 1 {
					t.Fatalf("events=%d snapshot=%+v", events, snap)
				}
			}
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "watch-audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 4 {
		t.Fatalf("audit count=%d", len(lines))
	}
	for _, line := range lines {
		var ent watchAuditEntry
		if json.Unmarshal([]byte(line), &ent) != nil || ent.Action != "screen_text_approval_blocked" || len(ent.Keys) != 0 || ent.DedupKey == "" || strings.Contains(line, "Bash(") {
			t.Fatalf("bad audit: %s", line)
		}
	}
}

func seedLegacyPrefs(t *testing.T, dir string, version int, keys ...string) string {
	t.Helper()
	p := filepath.Join(dir, "autonomous.json")
	store := autonomousPrefStore{Version: version, Worktrees: map[string]autonomousPrefEntry{}}
	for _, key := range keys {
		store.Worktrees[key] = autonomousPrefEntry{Worktree: key, Enabled: true, AckNote: "old"}
	}
	store.Worktrees["off"] = autonomousPrefEntry{Worktree: "off"}
	if err := writeAutonomousStore(p, store); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestV080Migration(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	for _, v := range []int{0, 1} {
		dir, a, b := briefTestDir(t), briefTestDir(t), briefTestDir(t)
		p := seedLegacyPrefs(t, dir, v, a, b)
		ent, found, err := loadAutonomousPrefWithState(dir, a)
		if err != nil || !found || !ent.LegacyDowngraded || ent.Enabled || !strings.Contains(ent.MigrationNotice, "v0.8.0") {
			t.Fatalf("v%d entry=%+v found=%v err=%v", v, ent, found, err)
		}
		store, err := decodeAutonomousStore(p)
		if err != nil || store.Version != 2 || store.Worktrees[b].Enabled || !store.Worktrees[b].LegacyDowngraded || store.Worktrees["off"].LegacyDowngraded {
			t.Fatalf("v%d store=%+v err=%v", v, store, err)
		}
		before, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if resolveWatchAutonomous(dir, a, true, false) {
			t.Fatal("legacy preference restored by flag")
		}
		if after, err := os.Stat(p); err != nil || !os.SameFile(before, after) {
			t.Fatal("v2 read rewrote file")
		}
		for i, key := range []string{a, b} {
			ent, err = saveAutonomousPrefWithState(dir, key, i == 0, "confirmed")
			if err != nil || ent.Enabled != (i == 0) || ent.LegacyDowngraded || ent.MigrationNotice != "" {
				t.Fatalf("reconfirm=%+v err=%v", ent, err)
			}
		}
	}
}

func TestV080MissingAndInvalidStore(t *testing.T) {
	dir, wt := filepath.Join(t.TempDir(), "missing"), briefTestDir(t)
	if _, ok, err := loadAutonomousPrefWithState(dir, wt); err != nil || ok {
		t.Fatal(ok, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("read created state: %v", err)
	}
	dir = briefTestDir(t)
	p := filepath.Join(dir, "autonomous.json")
	for _, bad := range []string{"{", "null", "", "{\"version\":3}"} {
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if resolveWatchAutonomous(dir, wt, true, false) {
			t.Fatal("invalid file enabled watch")
		}
		if _, err := saveAutonomousPrefWithState(dir, wt, true, "ack"); err == nil {
			t.Fatal("overwrote invalid store")
		}
		if raw, err := os.ReadFile(p); err != nil || string(raw) != bad {
			t.Fatal("store changed", err)
		}
	}
}

func TestV080ConcurrentMigrationAndConfirmation(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	dir, a, b := briefTestDir(t), briefTestDir(t), briefTestDir(t)
	p := seedLegacyPrefs(t, dir, 1, a, b)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i == 1 {
				if _, err := saveAutonomousPrefWithState(dir, a, true, "confirmed"); err != nil {
					t.Error(err)
				}
			} else if store, err := readAutonomousPrefStore(p); err != nil || store.Worktrees[b].Enabled {
				t.Error(store, err)
			}
		}()
	}
	wg.Wait()
	if store, err := decodeAutonomousStore(p); err != nil || !store.Worktrees[a].Enabled || !store.Worktrees[b].LegacyDowngraded {
		t.Fatal(store, err)
	}
}

const confirmRestart = "{\"enabled\":true,\"confirmed\":true}"

func TestV080ExactLoopback(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	app := makeBriefTestApp(t)
	for _, route := range []string{"/api/autonomous/kill-all", "/api/v1/autonomous/kill-all", "/api/autonomous", "/api/v1/autonomous"} {
		for _, tc := range []struct {
			code   int
			change func(*http.Request)
		}{
			{401, func(r *http.Request) { r.Header.Del("X-Tongtou-CSRF") }},
			{403, func(r *http.Request) { r.Host = "localhost:17788" }},
			{403, func(r *http.Request) { r.Header.Del("Origin") }},
			{403, func(r *http.Request) { r.Header.Add("Origin", app.listenOrigin) }},
			{403, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:17789") }},
			{403, func(r *http.Request) { r.Header.Set("Origin", "https://"+app.listenAddr) }},
			{415, func(r *http.Request) { r.Header.Del("Content-Type") }},
			{415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
			{415, func(r *http.Request) { r.Header.Add("Content-Type", "application/json") }},
		} {
			r := httptest.NewRequest("POST", route, strings.NewReader(confirmRestart))
			r.Host = app.listenAddr
			signTestRequest(app, r)
			r.Header.Set("Origin", app.listenOrigin)
			r.Header.Set("Content-Type", "application/json")
			tc.change(r)
			briefStatus(t, recordBrief(app, r), tc.code)
		}
	}
	if _, err := os.Stat(filepath.Join(app.state.dir, "autonomous.json")); !os.IsNotExist(err) {
		t.Fatal("rejected write persisted")
	}
}

func TestV080KillAllAndReconfirm(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	app := makeBriefTestApp(t)
	dir, a, b := app.state.dir, app.studio.getWorkspace(), briefTestDir(t)
	p := seedLegacyPrefs(t, dir, 1, a, b)
	get := briefObject(t, autonomousHTTPReq(app, "GET", "/api/autonomous", pairedFor(app), ""))
	if get["legacy_downgraded"] != true || get["migration_notice"] == "" || get["enabled"] != false {
		t.Fatal(get)
	}
	for _, key := range []string{a, b} {
		if _, err := saveAutonomousPrefWithState(dir, key, true, "ack"); err != nil {
			t.Fatal(err)
		}
	}
	wd := newTrioWatchdog(dir, "tt-kill", 0, 0, 0, true)
	if !wd.effectiveAutonomous(b) {
		t.Fatal("expected enabled before kill")
	}
	for _, route := range []string{"/api/autonomous/kill-all", "/api/v1/autonomous/kill-all"} {
		status := briefObject(t, autonomousHTTPReq(app, "POST", route, pairedFor(app), "{}"))
		if status["enabled"] != false || status["privileged_disabled"] != true || status["screen_text_auto_approve"] != false {
			t.Fatal(status)
		}
		store, err := decodeAutonomousStore(p)
		if err != nil || !store.PrivilegedDisabled || store.Worktrees[a].Enabled || store.Worktrees[b].Enabled {
			t.Fatal(store, err)
		}
	}
	if wd.effectiveAutonomous(b) || wd.effectiveAutonomous(t.TempDir()) || resolveWatchAutonomous(dir, t.TempDir(), true, false) {
		t.Fatal("kill-all bypass")
	}
	assertNoV080Restart(t, wd, b)
	briefStatus(t, autonomousHTTPReq(app, "POST", "/api/autonomous", pairedFor(app), "{\"enabled\":true}"), 400)
	if wd.effectiveAutonomous(a) {
		t.Fatal("unconfirmed enable cleared stop")
	}
	status := briefObject(t, autonomousHTTPReq(app, "POST", "/api/v1/autonomous", pairedFor(app), confirmRestart))
	if status["privileged_disabled"] != false || status["enabled"] != true || !wd.effectiveAutonomous(a) || wd.effectiveAutonomous(b) {
		t.Fatal(status)
	}
}

func assertNoV080Restart(t *testing.T, wd *trioWatchdog, wt string) {
	t.Helper()
	wd.Runner = func(string, ...string) (string, error) { t.Fatal("restart sent keys"); return "", nil }
	wd.AuditWriter = func(watchAuditEntry) error { t.Fatal("restart attempted"); return nil }
	wd.BusEmit = func(string, string, string, string) error { return nil }
	wd.handleShellOnly("", trioPaneManifest{Role: "lead", Command: "claude"}, seatLiveProbe{PaneID: "%1", PanePID: 42, WatermarkWT: wt}, wd.seatState("lead"), true, &watchSeatSnapshot{})
}

func TestV080StopInvalidatesTemporaryGrantBetweenPolls(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	app := makeBriefTestApp(t)
	other := briefTestDir(t)
	wd := newTrioWatchdog(app.state.dir, "tt-grant", 0, 0, 0, true)
	if !wd.effectiveAutonomous(other) {
		t.Fatal("missing initial CLI grant")
	}
	briefStatus(t, autonomousHTTPReq(app, "POST", "/api/autonomous/kill-all", pairedFor(app), "{}"), 200)
	briefStatus(t, autonomousHTTPReq(app, "POST", "/api/autonomous", pairedFor(app), confirmRestart), 200)
	if wd.effectiveAutonomous(other) {
		t.Fatal("confirmation for another workspace revived old CLI grant")
	}
	assertNoV080Restart(t, wd, other)
	fresh := newTrioWatchdog(app.state.dir, "tt-grant", 0, 0, 0, true)
	if !fresh.effectiveAutonomous(other) {
		t.Fatal("fresh explicit CLI grant ignored")
	}
}

func TestV080EnvironmentGate(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	app := makeBriefTestApp(t)
	dir, wt := app.state.dir, app.studio.getWorkspace()
	if _, err := saveAutonomousPrefWithState(dir, wt, true, "ack"); err != nil {
		t.Fatal(err)
	}
	wd := newTrioWatchdog(dir, "tt-env", 0, 0, 0, true)
	for _, value := range []string{"1", "true", " YES "} {
		t.Setenv("TONGTOU_DISABLE_PRIVILEGED", value)
		if wd.effectiveAutonomous(wt) || resolveWatchAutonomous(dir, wt, true, false) {
			t.Fatal("ignored env", value)
		}
		assertNoV080Restart(t, wd, wt)
		get := briefObject(t, autonomousHTTPReq(app, "GET", "/api/autonomous", pairedFor(app), ""))
		if get["enabled"] != false || get["privileged_disabled"] != true || get["privileged_disabled_env"] != true {
			t.Fatal(get)
		}
		rec := autonomousHTTPReq(app, "POST", "/api/autonomous", pairedFor(app), confirmRestart)
		briefStatus(t, rec, 403)
		if !strings.Contains(rec.Body.String(), "privileged_disabled") {
			t.Fatal(rec.Body.String())
		}
		if _, err := saveAutonomousPrefWithState(dir, wt, true, "cli-trio"); err == nil {
			t.Fatal("CLI bypass")
		}
	}
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "0")
	if !wd.effectiveAutonomous(wt) {
		t.Fatal("env should not mutate disk")
	}
}

func TestV080CompactAndQuota(t *testing.T) {
	const override = "AGY_CLI_AUTO_COMPACT_OVERRIDE="
	t.Setenv("AGY_CLI_AUTO_COMPACT_OVERRIDE", "99%")
	for _, cli := range []string{"agy", "AGY", "grok", "claude", "codex"} {
		got := []string{}
		for _, kv := range filteredCLIEnv(cli) {
			if strings.HasPrefix(kv, override) {
				got = append(got, kv)
			}
		}
		if strings.EqualFold(cli, "agy") {
			if len(got) != 1 || got[0] != override+"60%" {
				t.Fatal(cli, got)
			}
		} else if len(got) != 0 {
			t.Fatal(cli, got)
		}
	}
	for _, styled := range []bool{true, false} {
		unknownLine := formatGrokQuotaLine(0, false, styled)
		if !strings.Contains(unknownLine, "未知") || strings.Contains(unknownLine, "300k") || strings.Contains(unknownLine, "3×") {
			t.Fatal(unknownLine)
		}
		for tokens, want := range map[int]string{102400: "40%", 255999: "99%", 256000: "100%", 350000: "100%"} {
			line := formatGrokQuotaLine(tokens, true, styled)
			if !strings.Contains(line, want) || !strings.Contains(line, "/256k") || strings.Contains(line, "300k") || strings.Contains(line, "建议清屏") || strings.Contains(line, "3×") {
				t.Fatal(line)
			}
		}
	}
}

func TestV080ClearSeq(t *testing.T) {
	dir, wt := testStateDir(t), briefTestDir(t)
	s := newStudioState(wt, dir)
	const tid, run, synth = "th-v080clear", "run-v080clear", "Sealed step verdict."
	seats := []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Label: "Lead", Model: "default", Provider: "google", Status: "done", Output: "lead output"},
		{Role: "deputy_a", Route: "cli:grok", Label: "Dep A", Model: "default", Provider: "xai", Status: "done", Output: "deputy output"},
	}
	s.upsertTurn(tid, "quad", threadTurn{ID: "turn-1", RunID: run, Prompt: "step", Mode: "quad", Pipeline: "converge", Seats: seats})
	check := func(a, others uint64) {
		t.Helper()
		th := s.getThread(tid)
		if th == nil {
			t.Fatal("thread missing")
		}
		for role, want := range map[string]uint64{"lead": 0, "deputy_a": a, "deputy_b": others, "blade": others} {
			if got := s.seatClearSeq(tid, role); got != want || th.ClearSeq[role] != want {
				t.Fatalf("%s cache=%d thread=%d want=%d", role, got, th.ClearSeq[role], want)
			}
		}
	}
	if _, _, err := s.tryClearSeatContext(tid, "deputy_a"); err != nil {
		t.Fatal(err)
	}
	check(1, 0)
	if err := s.setSynthesis(tid, run, synth); err != nil {
		t.Fatal(err)
	}
	sha, shaErr := sealedDigest(run, synth)
	if shaErr != nil {
		t.Fatal(shaErr)
	}
	votes := []seatVoteRecord{
		{Role: "lead", Label: "Lead", Provider: "google", Verdict: "ACCEPT", SHA25616: sha},
		{Role: "deputy_a", Label: "Dep A", Provider: "xai", Verdict: "ACCEPT", SHA25616: sha},
	}
	bindTestVotes(s.getThread(tid).Turns[0], votes)
	freezeEmptyMatrix(t, dir, run, wholeFileDigest(synth), voteBallotSHA16(votes), reviewBaseFor(s.getThread(tid).Turns[0]))
	for i := 0; i < 2; i++ {
		if ok, _, err := s.commitConvergenceOutcome(tid, run, synth, sha, seats, votes, true); !ok || err != nil {
			t.Fatal(ok, err)
		}
		check(2, 0)
	}
	if _, err := s.tryCloseSliceGovernance(tid, synth, sha, false); err != nil {
		t.Fatal(err)
	}
	check(3, 1)
	s = newStudioState(wt, dir)
	check(3, 1)
}

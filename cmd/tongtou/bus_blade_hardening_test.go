package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestBusSendBroadcastVotesAndLargeLedger(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-bus-hard-01"

	// 1. --to all normalizes to "*" broadcast with structured vote metadata
	code, out, diag := captureRun(t, "bus", "send",
		"--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all",
		"--task-id", "round-1", "--verdict", "accept", "--blockers", "0",
		"--sha16", "0123456789abcdef", "--provider", "xai",
		"--summary", "All contract invariants hold", "--json")
	if code != 0 {
		t.Fatalf("bus send --to all failed: %d %s", code, diag)
	}
	var rec busRecord
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("decode send json: %v (%s)", err, out)
	}
	if rec.Envelope.ToSeat != "*" || rec.Envelope.Kind != "vote" || rec.TaskID != "round-1" ||
		rec.Verdict != "ACCEPT" || rec.Blockers == nil || *rec.Blockers != 0 ||
		rec.SHA16 != "0123456789abcdef" || rec.Provider != "xai" {
		t.Fatalf("unexpected structured bus record: %+v", rec)
	}

	// 2. Reject invalid structured vote flags
	if c, _, _ := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid, "--from", "deputy_a", "--verdict", "MAYBE", "--summary", "x"); c == 0 {
		t.Fatal("expected invalid --verdict to fail")
	}
	if c, _, _ := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid, "--from", "deputy_a", "--verdict", "ACCEPT", "--blockers", "-1", "--summary", "x"); c == 0 {
		t.Fatal("expected negative --blockers to fail")
	}
	if c, _, _ := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid, "--from", "deputy_a", "--sha16", "not-hex", "--summary", "x"); c == 0 {
		t.Fatal("expected malformed --sha16 to fail")
	}

	// 3. bus status exposes latest_sha256_16, message count, and per-seat latest vote summary
	code, stOut, diag := captureRun(t, "bus", "status", "--state-dir", sdir, "--session", sid, "--json")
	if code != 0 {
		t.Fatalf("bus status failed: %d %s", code, diag)
	}
	var st busStatusSummary
	if err := json.Unmarshal([]byte(stOut), &st); err != nil {
		t.Fatalf("decode status json: %v", err)
	}
	if st.Messages != 1 || st.LatestSHA16 != "0123456789abcdef" || st.LatestVotes["deputy_a"].Verdict != "ACCEPT" {
		t.Fatalf("unexpected bus status: %+v", st)
	}

	// 4. Ledger > 8 MiB must NOT truncate or produce duplicate seq numbers
	bigSID := "tongtou-bus-big-01"
	busPath, err := resolveBusFile(sdir, bigSID)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(busPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 128<<10)
	pad := strings.Repeat("a", 3500)
	env, ok := mintBusEnvelope(bigSID, "collab", "lead", "*", "proposal", pad)
	if !ok {
		t.Fatal("mintBusEnvelope failed")
	}
	const count = 2500 // ~9 MiB total (> 8 MiB old ceiling)
	for i := 1; i <= count; i++ {
		raw, _ := json.Marshal(busRecord{Seq: i, Envelope: env})
		_, _ = bw.Write(raw)
		_ = bw.WriteByte('\n')
	}
	if err := bw.Flush(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	nextEnv, ok := mintBusEnvelope(bigSID, "collab", "deputy_b", "lead", "critique", "after-8mib-boundary")
	if !ok {
		t.Fatal("mintBusEnvelope failed")
	}
	appended, err := appendBusEnvelope(busPath, nextEnv)
	if err != nil {
		t.Fatalf("appendBusEnvelope after 8 MiB failed: %v", err)
	}
	if appended.Seq != count+1 {
		t.Fatalf("expected monotonic seq %d past 8 MiB ceiling, got %d", count+1, appended.Seq)
	}
	tailRecs, maxSeq, err := readBusRecords(busPath, "lead", count)
	if err != nil || maxSeq != count+1 || len(tailRecs) != 1 || tailRecs[0].Envelope.Summary != "after-8mib-boundary" {
		t.Fatalf("readBusRecords past 8 MiB failed: err=%v maxSeq=%d recs=%+v", err, maxSeq, tailRecs)
	}
}

func TestBusWaitMultiSeatTimeoutAndCursor(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-bus-wait-01"
	busPath, err := resolveBusFile(sdir, sid)
	if err != nil {
		t.Fatal(err)
	}

	// Send deputy_a immediately, and deputy_b after 250ms; wait must NOT wake early on deputy_a!
	envA, _ := mintBusEnvelope(sid, "collab", "deputy_a", "lead", "critique", "deputy_a review ready")
	if _, err := appendBusRecord(busPath, busRecord{Envelope: envA, TaskID: "round-9"}); err != nil {
		t.Fatal(err)
	}

	// 1. Timeout diagnostic when only deputy_a replied
	code, _, diag := captureRun(t, "bus", "wait",
		"--state-dir", sdir, "--session", sid,
		"--for", "deputy_a,deputy_b", "--task-id", "round-9", "--after", "0", "--timeout", "150ms")
	if code == 0 || !strings.Contains(diag, "WAIT_TIMEOUT") ||
		!strings.Contains(diag, "received=[deputy_a]") || !strings.Contains(diag, "missing=[deputy_b]") {
		t.Fatalf("expected WAIT_TIMEOUT with received=[deputy_a] missing=[deputy_b], got code=%d diag=%q", code, diag)
	}

	// 2. Concurrent multi-seat wait: blocks until deputy_b also arrives
	doneSend := make(chan error, 1)
	go func() {
		time.Sleep(220 * time.Millisecond)
		envB, _ := mintBusEnvelope(sid, "collab", "deputy_b", "lead", "critique", "deputy_b review ready")
		_, aerr := appendBusRecord(busPath, busRecord{Envelope: envB, TaskID: "round-9"})
		doneSend <- aerr
	}()

	start := time.Now()
	code, out, diag := captureRun(t, "bus", "wait",
		"--state-dir", sdir, "--session", sid,
		"--for", "deputy_a,deputy_b", "--task-id", "round-9", "--after", "0", "--timeout", "3s", "--json")
	elapsed := time.Since(start)
	if sendErr := <-doneSend; sendErr != nil {
		t.Fatalf("background send failed: %v", sendErr)
	}
	if code != 0 {
		t.Fatalf("multi-seat wait failed: %d %s", code, diag)
	}
	if elapsed < 180*time.Millisecond {
		t.Fatalf("multi-seat wait woke early (%v) before second deputy replied", elapsed)
	}
	var wResp struct {
		Received []string    `json:"received"`
		Missing  []string    `json:"missing"`
		Messages []busRecord `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &wResp); err != nil {
		t.Fatalf("decode wait json: %v (%s)", err, out)
	}
	if len(wResp.Received) != 2 || len(wResp.Missing) != 0 || len(wResp.Messages) != 2 {
		t.Fatalf("unexpected multi-seat wait response: %+v", wResp)
	}

	// 3. Named --cursor + --from-tail advances without replaying stale messages
	code, out, diag = captureRun(t, "bus", "wait",
		"--state-dir", sdir, "--session", sid,
		"--for", "lead", "--cursor", "lead-inbox", "--timeout", "1s", "--json")
	if code != 0 || !strings.Contains(out, "deputy_b review ready") {
		t.Fatalf("initial cursor wait failed: %d %s %s", code, out, diag)
	}
	// Second call with same --cursor must time out (no stale replay!)
	code, _, diag = captureRun(t, "bus", "wait",
		"--state-dir", sdir, "--session", sid,
		"--for", "lead", "--cursor", "lead-inbox", "--timeout", "120ms")
	if code == 0 || !strings.Contains(diag, "WAIT_TIMEOUT") {
		t.Fatalf("cursor wait should not replay old messages: code=%d diag=%q", code, diag)
	}
	// New message wakes cursor cleanly
	envNew, _ := mintBusEnvelope(sid, "collab", "deputy_a", "lead", "handoff", "fresh-after-cursor")
	if _, err := appendBusRecord(busPath, busRecord{Envelope: envNew}); err != nil {
		t.Fatal(err)
	}
	code, out, diag = captureRun(t, "bus", "wait",
		"--state-dir", sdir, "--session", sid,
		"--for", "lead", "--cursor", "lead-inbox", "--timeout", "1s")
	if code != 0 || !strings.Contains(out, "fresh-after-cursor") || strings.Contains(out, "deputy_b review ready") {
		t.Fatalf("cursor resume returned unexpected messages: %d %q %q", code, out, diag)
	}
}

func TestBusSealFailClosedEvasionsAndQuorum(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-bus-seal-01"
	tmpDir := t.TempDir()

	// 1. Empty / whitespace-only file rejected with ERR_EMPTY_SYNTHESIS
	emptyFile := filepath.Join(tmpDir, "empty.md")
	_ = os.WriteFile(emptyFile, []byte("   \n\t\n"), 0o600)
	if code, _, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", emptyFile, "--broadcast"); code == 0 || !strings.Contains(diag, "ERR_EMPTY_SYNTHESIS") {
		t.Fatalf("expected ERR_EMPTY_SYNTHESIS, got code=%d diag=%q", code, diag)
	}

	// 2. Evasion phrase rejected fail-closed and NEVER broadcast
	evasionFile := filepath.Join(tmpDir, "evasion.md")
	_ = os.WriteFile(evasionFile, []byte("# Synthesis\n双方求同存异，提供方案甲与方案乙供选择。\n"), 0o600)
	code, out, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", evasionFile, "--broadcast", "--json")
	if code == 0 || !strings.Contains(diag, "ERR_EVASION_DETECTED") {
		t.Fatalf("expected fail-closed evasion rejection, got code=%d out=%q diag=%q", code, out, diag)
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("evasion synthesis must NEVER broadcast, found %d records", len(recs))
	}

	// 3. Clean synthesis without --require-votes reports consensus_verified=false honestly
	cleanFile := filepath.Join(tmpDir, "clean.md")
	_ = os.WriteFile(cleanFile, []byte("# Converged Architecture\nUse single-writer lock and atomic rename.\n"), 0o600)
	code, out, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", cleanFile, "--json")
	if code != 0 {
		t.Fatalf("clean seal failed: %d %s", code, diag)
	}
	var sealResp struct {
		DigestSHA16       string   `json:"digest_sha256_16"`
		EvasionsCount     int      `json:"evasions_count"`
		VotesChecked      bool     `json:"votes_checked"`
		ConsensusVerified bool     `json:"consensus_verified"`
		MissingVoters     []string `json:"missing_voters"`
		ContestingVoters  []string `json:"contesting_voters"`
	}
	if err := json.Unmarshal([]byte(out), &sealResp); err != nil {
		t.Fatalf("decode seal json: %v (%s)", err, out)
	}
	if len(sealResp.DigestSHA16) != 16 || sealResp.EvasionsCount != 0 || sealResp.VotesChecked || sealResp.ConsensusVerified {
		t.Fatalf("expected honest unverified consensus without --require-votes, got %+v", sealResp)
	}
	sha16 := sealResp.DigestSHA16

	// 4. --require-votes with missing deputy_b fails closed
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "round-1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	code, out, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "round-1", "--require-votes", "deputy_a,deputy_b", "--json")
	if code == 0 || !strings.Contains(diag, "ERR_QUORUM_UNMET") || !strings.Contains(out, `"deputy_b"`) {
		t.Fatalf("expected missing voter fail-closed, got code=%d out=%q diag=%q", code, out, diag)
	}

	// 5. Stale sha16 vote from deputy_b fails closed
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "round-1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", "0000000000000000", "--provider", "openai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "round-1", "--require-votes", "deputy_a,deputy_b"); code == 0 || !strings.Contains(diag, "stale_sha16=[deputy_b]") {
		t.Fatalf("expected stale sha16 rejection, got code=%d diag=%q", code, diag)
	}

	// 6. CONTEST vote from deputy_b on matching sha16 fails closed
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "round-1", "--verdict", "CONTEST", "--blockers", "1", "--sha16", sha16, "--provider", "openai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "round-1", "--require-votes", "deputy_a,deputy_b"); code == 0 || !strings.Contains(diag, "contesting=[deputy_b]") {
		t.Fatalf("expected CONTEST rejection, got code=%d diag=%q", code, diag)
	}

	// 7. ACCEPT with blockers=1 fails closed
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "round-1", "--verdict", "ACCEPT", "--blockers", "1", "--sha16", sha16, "--provider", "xai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "round-1", "--require-votes", "deputy_a,deputy_b"); code == 0 || !strings.Contains(diag, "contesting=[deputy_b]") {
		t.Fatalf("expected blockers>0 rejection, got code=%d diag=%q", code, diag)
	}

	// 8. Same manifest-verified provider with --require-cross-vendor fails closed
	trioDir := filepath.Join(sdir, "trio")
	_ = os.MkdirAll(trioDir, 0o700)
	sameManifest, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: tmpDir,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "grok", Provider: "xai"},
		},
	})
	_ = os.WriteFile(filepath.Join(trioDir, sid+".json"), sameManifest, 0o600)
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "round-1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "round-1", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor"); code == 0 || !strings.Contains(diag, "ERR_CROSS_VENDOR_REQUIRED") {
		t.Fatalf("expected cross-vendor rejection for identical providers, got code=%d diag=%q", code, diag)
	}

	// 9. Unanimous ACCEPT blockers=0 with distinct manifest-verified cross-vendor providers passes & broadcasts
	crossManifest, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: tmpDir,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	})
	_ = os.WriteFile(filepath.Join(trioDir, sid+".json"), crossManifest, 0o600)
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "round-1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "openai")
	code, out, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "round-1", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor", "--broadcast", "--json")
	if code != 0 {
		t.Fatalf("expected unanimous cross-vendor seal pass, got code=%d out=%q diag=%q", code, out, diag)
	}
	if err := json.Unmarshal([]byte(out), &sealResp); err != nil {
		t.Fatalf("decode final seal json: %v", err)
	}
	if !sealResp.VotesChecked || !sealResp.ConsensusVerified || len(sealResp.MissingVoters) != 0 || len(sealResp.ContestingVoters) != 0 {
		t.Fatalf("expected verified consensus, got %+v", sealResp)
	}
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestBladeDiffUTF8VerdictEvasionsAndOutSeal(t *testing.T) {
	// 1. UTF-8 rune-safe truncation never splits multi-byte Chinese characters
	zh := strings.Repeat("中文测试边界", 1500) // 27,000 bytes
	for _, limit := range []int{5, 17, 18000, 18001, 18002} {
		cut, truncated := truncateBladeUTF8(zh, limit)
		if !truncated || !utf8.ValidString(cut) || len(cut) > limit {
			t.Fatalf("truncateBladeUTF8(%d) broken: valid=%t len=%d truncated=%t", limit, utf8.ValidString(cut), len(cut), truncated)
		}
	}

	// 2. Stub CLI lookup and stream runner cleanly
	mockAGYLogin(t)
	origRunner, origLook := bladeStreamRunner, bladeLookPath
	t.Cleanup(func() {
		bladeStreamRunner = origRunner
		bladeLookPath = origLook
	})
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }

	var capturedPrompt string
	var stubOutput string
	bladeStreamRunner = func(_ context.Context, _ string, spec seatExecSpec, emit deltaFunc) error {
		capturedPrompt = spec.Prompt
		emit(stubOutput, false)
		return nil
	}

	// 3. Non-git directory and clean git repo MUST fail closed on --diff
	nonGitDir := t.TempDir()
	if code, _, diag := captureRun(t, "blade", "--via", "agy", "--worktree", nonGitDir, "--diff"); code == 0 || !strings.Contains(diag, "no staged, unstaged, or untracked changes found for --diff") {
		t.Fatalf("expected non-git --diff rejection, got code=%d diag=%q", code, diag)
	}

	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc V() int { return 1 }\n"), 0o600)
	runGitTest(t, repo, "add", "app.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")

	if code, _, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff"); code == 0 || !strings.Contains(diag, "no staged, unstaged, or untracked changes found for --diff") {
		t.Fatalf("expected clean repo --diff rejection, got code=%d diag=%q", code, diag)
	}

	// 4. Staged-only change + untracked file detected by --diff; --mode plan gets Plan prompt!
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc V() int { return 2 }\n"), 0o600)
	runGitTest(t, repo, "add", "app.go")
	_ = os.WriteFile(filepath.Join(repo, "new_helper.go"), []byte("package app\n"), 0o600)

	stubOutput = "## Plan\n1. Keep atomic locks.\n2. Verify race tests.\n"
	code, out, diag := captureRun(t, "blade", "--via", "agy", "--mode", "plan", "--worktree", repo, "--diff", "--json")
	if code != 0 {
		t.Fatalf("blade plan --diff failed: %d %s", code, diag)
	}
	if !strings.Contains(capturedPrompt, "顶层工程实施方案") || strings.Contains(capturedPrompt, "独立安全与契约终审") {
		t.Fatalf("expected Plan-mode prompt for --mode plan --diff, got: %q", capturedPrompt)
	}
	if !strings.Contains(capturedPrompt, "Staged changes") || !strings.Contains(capturedPrompt, "return 2") || !strings.Contains(capturedPrompt, "new_helper.go") {
		t.Fatalf("expected staged diff and untracked file in prompt, got: %q", capturedPrompt)
	}

	// 5. CONTEST verdict must NEVER claim Sealed or ok=true
	stubOutput = "Found lock ordering bug at app.go:2.\nVERDICT: CONTEST\nBLOCKERS: 2\n"
	code, out, diag = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff", "--json")
	if code != 0 {
		t.Fatalf("blade contest json failed: %d %s", code, diag)
	}
	var bResp struct {
		ExecOK        bool   `json:"exec_ok"`
		OK            bool   `json:"ok"`
		Sealed        bool   `json:"sealed"`
		Verdict       string `json:"verdict"`
		Blockers      int    `json:"blockers"`
		EvasionsCount int    `json:"evasions_count"`
		SHA16         string `json:"sha256_16"`
		DeclaredPath  string `json:"declared_path"`
	}
	if err := json.Unmarshal([]byte(out), &bResp); err != nil {
		t.Fatalf("decode blade json: %v (%s)", err, out)
	}
	if !bResp.ExecOK || bResp.OK || bResp.Sealed || bResp.Verdict != "CONTEST" || bResp.Blockers != 2 {
		t.Fatalf("unexpected CONTEST blade json: %+v", bResp)
	}
	code, textOut, _ := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff")
	if code != 0 || strings.Contains(textOut, "4th Blade Sealed") {
		t.Fatalf("CONTEST text output must NEVER say Sealed: %q", textOut)
	}

	// 6. Evasion phrase prevents sealing even if VERDICT: ACCEPT
	stubOutput = "整体可以求同存异。\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	code, out, _ = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff", "--json")
	_ = json.Unmarshal([]byte(out), &bResp)
	if code != 0 || !bResp.ExecOK || bResp.Sealed || bResp.OK || bResp.EvasionsCount == 0 {
		t.Fatalf("evasion output must NOT seal: %+v", bResp)
	}

	// 7. Clean ACCEPT + --out canonical verification + --bus-session publish & error reporting
	sdir := testStateDir(t)
	outFile := filepath.Join(t.TempDir(), "audit-out.md")
	stubOutput = "No blockers found.\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	code, out, diag = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--out", outFile, "--state-dir", sdir, "--bus-session", "tongtou-blade-01", "--json")
	if code != 0 {
		t.Fatalf("clean blade run failed: %d %s", code, diag)
	}
	_ = json.Unmarshal([]byte(out), &bResp)
	if !bResp.ExecOK || !bResp.OK || !bResp.Sealed || bResp.Verdict != "ACCEPT" || bResp.Blockers != 0 || len(bResp.SHA16) != 16 {
		t.Fatalf("expected clean sealed blade response, got %+v", bResp)
	}
	realOut, _ := packAbsolute(outFile)
	verified, verr := seal.VerifyFileTwice(realOut, filepath.Dir(realOut))
	if verr != nil || verified.SHA256_16 != bResp.SHA16 || bResp.DeclaredPath != realOut {
		t.Fatalf("--out canonical verification failed: err=%v fileSHA=%q reportedSHA=%q declared=%q", verr, verified.SHA256_16, bResp.SHA16, bResp.DeclaredPath)
	}
	busPath, _ := resolveBusFile(sdir, "tongtou-blade-01")
	recs, _, err := readBusRecords(busPath, "", 0)
	if err != nil || len(recs) != 1 || recs[0].Envelope.Kind != "critique" || recs[0].Verdict != "" || recs[0].SHA16 != bResp.SHA16 {
		t.Fatalf("expected advisory critique on bus without --target-sha16, got err=%v recs=%+v", err, recs)
	}

	// Invalid --bus-session must return explicit error instead of discarding it
	if code, _, diag = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff", "--state-dir", sdir, "--bus-session", "../bad"); code == 0 || !strings.Contains(diag, "cannot publish blade result to bus") {
		t.Fatalf("expected explicit bus publish error, got code=%d diag=%q", code, diag)
	}
}

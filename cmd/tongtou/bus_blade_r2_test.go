package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestBusB05FlockConcurrentAppendsAndContention(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b05-lock"
	busPath, err := resolveBusFile(sdir, sid)
	if err != nil {
		t.Fatal(err)
	}

	const writers = 20
	var wg sync.WaitGroup
	errCh := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			env, ok := mintBusEnvelope(sid, "collab", fmt.Sprintf("seat_%d", idx%3), "*", "proposal", fmt.Sprintf("msg-%d", idx))
			if !ok {
				errCh <- fmt.Errorf("mint failed %d", idx)
				return
			}
			if _, aerr := appendBusEnvelope(busPath, env); aerr != nil {
				errCh <- aerr
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent append failed: %v", e)
	}

	recs, maxSeq, err := readBusRecordsStrict(busPath, "", 0)
	if err != nil || len(recs) != writers || maxSeq != writers {
		t.Fatalf("expected %d strictly monotonic records, got len=%d maxSeq=%d err=%v", writers, len(recs), maxSeq, err)
	}
	for i, r := range recs {
		if r.Seq != i+1 {
			t.Fatalf("expected seq %d at index %d, got %d", i+1, i, r.Seq)
		}
	}
	lockPath := busPath + ".lock"
	if _, err := os.Lstat(lockPath); err != nil {
		t.Fatalf("stable lock file must persist (never unlinked): %v", err)
	}

	// Verify active flock blocks another acquirer cleanly until timeout without unlinking lock file
	unlock, err := acquireFileLock(lockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, terr := acquireFileLock(lockPath, 80*time.Millisecond); terr == nil || !strings.Contains(terr.Error(), "timed out") {
		t.Fatalf("expected bounded lock timeout while held, got %v", terr)
	}
}

func TestBusB06StrictMultiSeatReplyAndAtomicMonotonicCursor(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b06-wait"
	busPath, err := resolveBusFile(sdir, sid)
	if err != nil {
		t.Fatal(err)
	}

	// 1. A->B private chatter and brief/handoff to lead MUST NOT satisfy Lead's multi-seat wait
	for _, m := range []struct{ from, to, kind, tid string }{
		{"deputy_a", "deputy_b", "critique", "t1"},
		{"deputy_b", "deputy_a", "critique", "t1"},
		{"deputy_a", "lead", "brief", "t1"},
		{"deputy_b", "lead", "handoff", "t1"},
		{"deputy_a", "lead", "critique", ""}, // Envelope.TaskID == sid, but rec.TaskID == ""
	} {
		env, _ := mintBusEnvelope(sid, "collab", m.from, m.to, m.kind, "noise")
		if _, err := appendBusRecord(busPath, busRecord{Envelope: env, TaskID: m.tid}); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "deputy_a,deputy_b", "--task-id", "t1", "--after", "0", "--timeout", "120ms"); code == 0 || !strings.Contains(diag, "missing=[deputy_a deputy_b]") {
		t.Fatalf("A->B chatter or brief/handoff must not satisfy lead reply wait: code=%d diag=%q", code, diag)
	}
	// --task-id <sessionID> must NOT falsely match rec.Envelope.TaskID == sid when rec.TaskID == ""
	if code, _, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "lead", "--require-from", "deputy_a", "--task-id", sid, "--after", "0", "--timeout", "120ms"); code == 0 || !strings.Contains(diag, "WAIT_TIMEOUT") {
		t.Fatalf("--task-id must match rec.TaskID only, not Envelope.TaskID: code=%d diag=%q", code, diag)
	}
	// Explicit --kind handoff,brief allows matching those kinds when explicitly requested
	if code, _, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "lead", "--require-from", "deputy_a,deputy_b", "--kind", "brief,handoff", "--task-id", "t1", "--after", "0", "--timeout", "300ms"); code != 0 {
		t.Fatalf("explicit --kind brief,handoff should match: code=%d diag=%q", code, diag)
	}

	// 2. Concurrent monotonic cursor updates under dedicated flock never regress or leave .tmp
	cursorPath, err := resolveBusCursorFile(busPath, "lead-sync")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for seq := 1; seq <= 25; seq++ {
		wg.Add(1)
		go func(s int) {
			defer wg.Done()
			if _, serr := saveBusCursor(cursorPath, s); serr != nil {
				t.Errorf("saveBusCursor(%d) failed: %v", s, serr)
			}
		}(seq)
	}
	wg.Wait()
	if got, err := saveBusCursor(cursorPath, 3); err != nil || got != 25 {
		t.Fatalf("cursor regressed or failed: got=%d err=%v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(cursorPath), "cursor-"+sid+"-lead-sync.lock")); err != nil {
		t.Fatalf("expected dedicated cursor lock file: %v", err)
	}
	// Corrupt cursor file must surface explicit error
	badCursor, _ := resolveBusCursorFile(busPath, "corrupt-c")
	_ = os.WriteFile(badCursor, []byte("not-a-number\n"), 0o600)
	if code, _, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "lead", "--cursor", "corrupt-c", "--timeout", "120ms"); code == 0 || !strings.Contains(diag, "corrupt bus cursor") {
		t.Fatalf("expected corrupt cursor error, got code=%d diag=%q", code, diag)
	}
}

func TestBusB07B08StrictVotingCorruptLedgerAndAtomicSeal(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b07-seal"
	tmpDir := t.TempDir()
	synthFile := filepath.Join(tmpDir, "synth.md")
	_ = os.WriteFile(synthFile, []byte("# Final Plan\nUse OS flock and atomic rename.\n"), 0o600)

	code, out, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", synthFile, "--json")
	if code != 0 {
		t.Fatalf("digest seal failed: %d %s", code, diag)
	}
	var dResp struct {
		SHA16 string `json:"sha256_16"`
	}
	_ = json.Unmarshal([]byte(out), &dResp)
	sha16 := dResp.SHA16

	// 1. bus send --verdict ACCEPT without explicit --blockers MUST be rejected
	if c, _, d := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--verdict", "ACCEPT", "--sha16", sha16, "--provider", "xai"); c == 0 || !strings.Contains(d, "ERR_BLOCKERS_REQUIRED") {
		t.Fatalf("expected ERR_BLOCKERS_REQUIRED, got code=%d diag=%q", c, d)
	}

	busPath, _ := resolveBusFile(sdir, sid)
	// 2. Non-vote prose record and missing-blockers vote record and conflicting summary vote MUST NOT pass seal
	envProse, _ := mintBusEnvelope(sid, "collab", "deputy_a", "*", "critique", "VERDICT: ACCEPT BLOCKERS: 0 sha256_16="+sha16)
	zero := 0
	_, _ = appendBusRecord(busPath, busRecord{Envelope: envProse, TaskID: "r2", Verdict: "ACCEPT", Blockers: &zero, SHA16: sha16, Provider: "xai"})
	envNoBlk, _ := mintBusEnvelope(sid, "collab", "deputy_b", "*", "vote", "VERDICT: ACCEPT sha256_16="+sha16)
	_, _ = appendBusRecord(busPath, busRecord{Envelope: envNoBlk, TaskID: "r2", Verdict: "ACCEPT", SHA16: sha16, Provider: "openai"})
	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "r2", "--require-votes", "deputy_a,deputy_b"); c == 0 || !strings.Contains(d, "ERR_QUORUM_UNMET") {
		t.Fatalf("prose non-vote & missing blockers must fail seal: code=%d diag=%q", c, d)
	}

	// Conflicting summary on formal vote must fail
	envConf, _ := mintBusEnvelope(sid, "collab", "deputy_a", "*", "vote", "VERDICT: CONTEST BLOCKERS: 2 sha256_16="+sha16)
	_, _ = appendBusRecord(busPath, busRecord{Envelope: envConf, TaskID: "r2", Verdict: "ACCEPT", Blockers: &zero, SHA16: sha16, Provider: "xai"})
	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "r2", "--require-votes", "deputy_a"); c == 0 || !strings.Contains(d, "contesting=[deputy_a]") {
		t.Fatalf("conflicting summary must fail seal: code=%d diag=%q", c, d)
	}

	// 3. Cross-round isolation: votes on task-id r1 cannot satisfy r2
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "r1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "r1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "openai")
	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "r2", "--require-votes", "deputy_a,deputy_b"); c == 0 || !strings.Contains(d, "ERR_QUORUM_UNMET") {
		t.Fatalf("r1 votes must not satisfy r2 seal: code=%d diag=%q", c, d)
	}

	// 4. Session manifest provider conflict blocks cross-vendor spoofing
	trioDir := filepath.Join(sdir, "trio")
	_ = os.MkdirAll(trioDir, 0o700)
	manifestRaw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: tmpDir,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "grok", Provider: "xai"},
		},
	})
	_ = os.WriteFile(filepath.Join(trioDir, sid+".json"), manifestRaw, 0o600)
	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "r1", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor"); c == 0 || !strings.Contains(d, "provider mismatch") {
		t.Fatalf("manifest provider conflict must fail closed: code=%d diag=%q", c, d)
	}
	// Update manifest to genuine cross-vendor (xai + openai)
	manifestRaw, _ = json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: tmpDir,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	})
	_ = os.WriteFile(filepath.Join(trioDir, sid+".json"), manifestRaw, 0o600)

	// 5. Single-lock atomic verify+broadcast: concurrent CONTEST inserted before lock release blocks broadcast!
	unlock, err := acquireBusLock(busPath)
	if err != nil {
		t.Fatal(err)
	}
	sealDone := make(chan error, 1)
	go func() {
		sealDone <- runBusSeal([]string{
			"--state-dir", sdir, "--session", sid, "--file", synthFile,
			"--task-id", "r1", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor", "--broadcast",
		})
	}()
	time.Sleep(80 * time.Millisecond)
	_, curMax, _ := readBusRecordsStrict(busPath, "", 0)
	one := 1
	envContest, _ := mintBusEnvelope(sid, "collab", "deputy_b", "*", "vote", "VERDICT: CONTEST BLOCKERS: 1 sha256_16="+sha16)
	if _, aerr := appendBusRecordLocked(busPath, curMax, busRecord{
		Envelope: envContest, TaskID: "r1", Verdict: "CONTEST", Blockers: &one, SHA16: sha16, Provider: "openai",
	}); aerr != nil {
		t.Fatal(aerr)
	}
	unlock()
	if serr := <-sealDone; serr == nil || !strings.Contains(serr.Error(), "contesting=[deputy_b]") {
		t.Fatalf("atomic bus seal must see concurrent CONTEST before broadcasting, got %v", serr)
	}

	// Re-accept deputy_b and verify broadcast receipt carries consensus_verified, voters, vote_seqs
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "r1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "openai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "r1", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor", "--broadcast", "--json"); code != 0 {
		t.Fatalf("expected atomic seal pass, got code=%d diag=%q", code, diag)
	}
	recs, _, err := readBusRecordsStrict(busPath, "", 0)
	if err != nil || len(recs) == 0 {
		t.Fatalf("read after broadcast failed: %v", err)
	}
	last := recs[len(recs)-1]
	if last.Envelope.Kind != "verdict" || !last.ConsensusVerified || !last.VotesChecked || len(last.VoteSeqs) != 2 || last.SHA16 != sha16 {
		t.Fatalf("broadcast verdict receipt missing structured quorum metadata: %+v", last)
	}

	// 6. Corrupt ledgers (bad JSON, truncated trailing line, duplicate seq) MUST return ERR_LEDGER_CORRUPT
	for name, content := range map[string]string{
		"badjson":   "{not-json}\n",
		"truncated": `{"seq":1,"envelope":{"schema_version":"v1","envelope_id":"env-12345678","task_id":"t","stage_id":"s","from_seat":"a","to_seat":"*","kind":"proposal","data_class":"P2","summary":"ok","created_at":"2026-12-16T00:00:00Z"}}`,
		"dupseq":    "{\"seq\":1,\"envelope\":{\"from_seat\":\"a\",\"to_seat\":\"*\",\"kind\":\"proposal\"}}\n{\"seq\":1,\"envelope\":{\"from_seat\":\"a\",\"to_seat\":\"*\",\"kind\":\"proposal\"}}\n",
	} {
		csid := "tongtou-corrupt-" + name
		cp, _ := resolveBusFile(sdir, csid)
		_ = os.WriteFile(cp, []byte(content), 0o600)
		if _, _, rerr := readBusRecordsStrict(cp, "", 0); rerr == nil || !strings.Contains(rerr.Error(), "ERR_LEDGER_CORRUPT") {
			t.Fatalf("%s: expected ERR_LEDGER_CORRUPT on read, got %v", name, rerr)
		}
		env, _ := mintBusEnvelope(csid, "collab", "lead", "*", "proposal", "test")
		if _, aerr := appendBusEnvelope(cp, env); aerr == nil || !strings.Contains(aerr.Error(), "ERR_LEDGER_CORRUPT") {
			t.Fatalf("%s: expected ERR_LEDGER_CORRUPT on append, got %v", name, aerr)
		}
		if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", csid,
			"--file", synthFile, "--task-id", "r1", "--require-votes", "deputy_a"); c == 0 || !strings.Contains(d, "ERR_LEDGER_CORRUPT") {
			t.Fatalf("%s: expected ERR_LEDGER_CORRUPT on bus seal, got code=%d diag=%q", name, c, d)
		}
	}
}

func TestBladeB11B12CoverageVerdictsModeAndEndToEndSeal(t *testing.T) {
	mockAGYLogin(t)
	origRunner, origLook := bladeStreamRunner, bladeLookPath
	t.Cleanup(func() { bladeStreamRunner, bladeLookPath = origRunner, origLook })
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }

	var capturedPrompt, stubOutput string
	bladeStreamRunner = func(_ context.Context, _ string, spec seatExecSpec, emit deltaFunc) error {
		capturedPrompt = spec.Prompt
		emit(stubOutput, false)
		return nil
	}

	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "base.go"), []byte("package base\n"), 0o600)
	runGitTest(t, repo, "add", "base.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")

	// 1. Pure untracked text file: actual content is included and coverage == "full"
	_ = os.WriteFile(filepath.Join(repo, "brand_new.go"), []byte("package base\nfunc SecretCheck() bool { return true }\n"), 0o600)
	code, dryOut, diag := captureRun(t, "blade", "--via", "agy", "--mode", "  AUDIT  ", "--worktree", repo, "--diff", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("blade dry-run failed: %d %s", code, diag)
	}
	var plan bladePlan
	_ = json.Unmarshal([]byte(dryOut), &plan)
	if plan.Mode != "audit" || plan.Coverage != "full" || plan.DiffTruncated || len(plan.IncludedFiles) != 1 || plan.IncludedFiles[0] != "brand_new.go" {
		t.Fatalf("unexpected dry-run coverage for untracked text: %+v", plan)
	}

	// 2. End-to-end blade -> bus -> seal with --target-sha16 and normalized --mode "  AUDIT  "
	sdir := testStateDir(t)
	sid := "tongtou-e2e-blade-seal"
	synthFile := filepath.Join(t.TempDir(), "synthesis.md")
	_ = os.WriteFile(synthFile, []byte("# Converged Spec\nUntracked content audited and target SHA separated.\n"), 0o600)
	_, sOut, _ := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", synthFile, "--json")
	var dResp struct {
		SHA16 string `json:"sha256_16"`
	}
	_ = json.Unmarshal([]byte(sOut), &dResp)
	targetSHA := dResp.SHA16

	outFile := filepath.Join(t.TempDir(), "blade-audit.md")
	stubOutput = "Verified SecretCheck in brand_new.go.\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	code, out, diag := captureRun(t, "blade", "--via", "agy", "--mode", "  audit ", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", targetSHA, "--task-id", "round-e2e", "--out", outFile,
		"--state-dir", sdir, "--bus-session", sid, "--json")
	if code != 0 {
		t.Fatalf("blade e2e run failed: %d %s", code, diag)
	}
	if !strings.Contains(capturedPrompt, "func SecretCheck() bool") || !strings.Contains(capturedPrompt, "# Converged Spec") {
		t.Fatalf("expected actual untracked file content and target synthesis in prompt, got: %q", capturedPrompt)
	}
	var bResp struct {
		Sealed       bool   `json:"sealed"`
		Coverage     string `json:"coverage"`
		Verdict      string `json:"verdict"`
		HasBlockers  bool   `json:"has_blockers"`
		ArtifactSHA  string `json:"artifact_sha256_16"`
		TargetSHA    string `json:"target_sha16"`
		BusKind      string `json:"bus_kind"`
		DeclaredPath string `json:"declared_path"`
	}
	_ = json.Unmarshal([]byte(out), &bResp)
	if !bResp.Sealed || bResp.Coverage != "full" || !bResp.HasBlockers || bResp.BusKind != "vote" ||
		bResp.TargetSHA != targetSHA || bResp.ArtifactSHA == targetSHA {
		t.Fatalf("unexpected e2e blade response: %+v", bResp)
	}
	if v, verr := seal.VerifyFileTwice(bResp.DeclaredPath, filepath.Dir(bResp.DeclaredPath)); verr != nil || v.SHA256_16 != bResp.ArtifactSHA {
		t.Fatalf("atomic --out double verification failed: err=%v res=%+v", verr, v)
	}
	// Pair blade's vote with deputy_a (xai) and verify manifest-backed cross-vendor bus seal succeeds!
	e2eTrioDir := filepath.Join(sdir, "trio")
	_ = os.MkdirAll(e2eTrioDir, 0o700)
	e2eManifest, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: repo,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "blade", CLI: "claude", Provider: "anthropic"},
		},
	})
	_ = os.WriteFile(filepath.Join(e2eTrioDir, sid+".json"), e2eManifest, 0o600)
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "round-e2e",
		"--verdict", "ACCEPT", "--blockers", "0", "--sha16", targetSHA, "--provider", "xai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "round-e2e", "--require-votes", "deputy_a,blade",
		"--require-cross-vendor", "--broadcast", "--json"); code != 0 {
		t.Fatalf("expected blade->bus->seal cross-vendor pass, got code=%d diag=%q", code, diag)
	}

	// 3. Missing BLOCKERS and conflicting VERDICT must never seal or publish a vote
	for _, tc := range []struct {
		name, body, wantVerdict string
	}{
		{"missing_blockers", "Looks fine.\nVERDICT: ACCEPT\n", "ACCEPT"},
		{"conflicting_verdict", "VERDICT: CONTEST\nActually ok.\nVERDICT: ACCEPT\nBLOCKERS: 0\n", "CONFLICTING"},
		{"multiple_blockers", "VERDICT: ACCEPT\nBLOCKERS: 1\nBLOCKERS: 0\n", "CONFLICTING"},
	} {
		stubOutput = tc.body
		code, out, diag = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
			"--target-file", synthFile, "--target-sha16", targetSHA, "--state-dir", sdir, "--bus-session", sid, "--json")
		if code != 0 {
			t.Fatalf("%s run failed: %d %s", tc.name, code, diag)
		}
		_ = json.Unmarshal([]byte(out), &bResp)
		if bResp.Sealed || bResp.Verdict != tc.wantVerdict || bResp.BusKind != "critique" {
			t.Fatalf("%s: expected unsealed critique (verdict=%s), got %+v", tc.name, tc.wantVerdict, bResp)
		}
	}

	// 4. Plan mode emits proposal (NEVER a vote with Verdict) even if output mentions VERDICT
	stubOutput = "# Plan\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	code, out, diag = captureRun(t, "blade", "--via", "agy", "--mode", " Plan ", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", targetSHA, "--state-dir", sdir, "--bus-session", sid, "--json")
	if code != 0 {
		t.Fatalf("plan mode run failed: %d %s", code, diag)
	}
	_ = json.Unmarshal([]byte(out), &bResp)
	busPath, _ := resolveBusFile(sdir, sid)
	recs, _, _ := readBusRecordsStrict(busPath, "", 0)
	if last := recs[len(recs)-1]; bResp.BusKind != "proposal" || last.Envelope.Kind != "proposal" || last.Verdict != "" || last.Blockers != nil {
		t.Fatalf("plan mode must emit proposal without Verdict/Blockers: resp=%+v rec=%+v", bResp, last)
	}

	// 5. Partial coverage (binary untracked file or >18KB truncated diff) blocks sealed=true and positive ACCEPT vote!
	_ = os.WriteFile(filepath.Join(repo, "blob.bin"), []byte{0x00, 0x01, 0xff, 0xfe}, 0o600)
	code, dryOut, _ = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff", "--dry-run", "--json")
	_ = json.Unmarshal([]byte(dryOut), &plan)
	if code != 0 || plan.Coverage != "partial" || len(plan.OmittedFiles) == 0 {
		t.Fatalf("expected partial coverage in dry-run for binary file, got %+v", plan)
	}
	stubOutput = "All good.\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	code, out, _ = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", targetSHA, "--state-dir", sdir, "--bus-session", sid, "--json")
	_ = json.Unmarshal([]byte(out), &bResp)
	if code != 0 || bResp.Sealed || bResp.Coverage != "partial" || bResp.BusKind != "critique" {
		t.Fatalf("partial coverage must block sealed=true and ACCEPT vote: %+v", bResp)
	}
	// Truncated >18KB staged diff (with Chinese runes) also marks coverage=partial & blocks sealed=true
	_ = os.Remove(filepath.Join(repo, "blob.bin"))
	_ = os.WriteFile(filepath.Join(repo, "base.go"), []byte("package base\n// "+strings.Repeat("中文截断测试", 1500)+"\n"), 0o600)
	code, dryOut, _ = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff", "--dry-run", "--json")
	_ = json.Unmarshal([]byte(dryOut), &plan)
	if code != 0 || !plan.DiffTruncated || plan.Coverage != "partial" {
		t.Fatalf("expected truncated partial coverage in dry-run, got %+v", plan)
	}
	code, out, _ = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", targetSHA, "--state-dir", sdir, "--bus-session", sid, "--json")
	_ = json.Unmarshal([]byte(out), &bResp)
	if code != 0 || bResp.Sealed || bResp.Coverage != "partial" || bResp.BusKind != "critique" {
		t.Fatalf("truncated diff must block sealed=true and ACCEPT vote: %+v", bResp)
	}
	// Explicit CONTEST with --target-file + --target-sha16 publishes formal CONTEST vote that blocks bus seal
	stubOutput = "Race found.\nVERDICT: CONTEST\nBLOCKERS: 1\n"
	code, out, _ = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", targetSHA, "--task-id", "round-e2e", "--state-dir", sdir, "--bus-session", sid, "--json")
	_ = json.Unmarshal([]byte(out), &bResp)
	if code != 0 || bResp.Sealed || bResp.BusKind != "vote" || bResp.Verdict != "CONTEST" {
		t.Fatalf("expected formal CONTEST vote on bus, got %+v", bResp)
	}
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "round-e2e", "--require-votes", "deputy_a,blade"); code == 0 || !strings.Contains(diag, "contesting=[blade]") {
		t.Fatalf("blade CONTEST vote must block bus seal, got code=%d diag=%q", code, diag)
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBusB06HelperProcess(t *testing.T) {
	if os.Getenv("TONGTOU_B06_HELPER") != "1" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv("TONGTOU_B06_ARGS")), &args); err != nil {
		os.Exit(2)
	}
	os.Exit(run(args))
}

func runB06Subprocess(t *testing.T, args []string) (int, string, string) {
	t.Helper()
	rawArgs, _ := json.Marshal(args)
	cmd := exec.Command(os.Args[0], "-test.run=^TestBusB06HelperProcess$")
	cmd.Env = append(os.Environ(), "TONGTOU_B06_HELPER=1", "TONGTOU_B06_ARGS="+string(rawArgs))
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("exec helper failed: %v", err)
		}
	}
	return code, outBuf.String(), errBuf.String()
}

func TestBusB06ConcurrentSameCursorExclusiveAndTaskScopedWait(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b06-r3-cursor"
	busPath, err := resolveBusFile(sdir, sid)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Two real concurrent OS processes waiting on the SAME --cursor shared for ONE message:
	//    exactly ONE consumes seq=1, the other MUST NOT consume seq=1 and times out.
	type procRes struct {
		code int
		out  string
		err  string
	}
	results := make([]procRes, 2)
	var wg sync.WaitGroup
	waitArgs := []string{"bus", "wait", "--state-dir", sdir, "--session", sid, "--for", "lead", "--cursor", "shared", "--timeout", "900ms", "--json"}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, o, e := runB06Subprocess(t, waitArgs)
			results[idx] = procRes{code: c, out: o, err: e}
		}(i)
	}
	time.Sleep(200 * time.Millisecond)
	env1, _ := mintBusEnvelope(sid, "collab", "deputy_a", "lead", "critique", "single-message-seq1")
	if _, err := appendBusRecord(busPath, busRecord{Envelope: env1, TaskID: "r1"}); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	winners, timeouts := 0, 0
	for _, r := range results {
		if r.code == 0 {
			winners++
			var resp struct {
				Messages []busRecord `json:"messages"`
			}
			if err := json.Unmarshal([]byte(r.out), &resp); err != nil {
				t.Fatalf("decode winner json: %v (%q)", err, r.out)
			}
			if len(resp.Messages) != 1 || resp.Messages[0].Seq != 1 {
				t.Fatalf("expected winner to receive only seq=1, got %+v", resp.Messages)
			}
		} else if strings.Contains(r.err, "WAIT_TIMEOUT") {
			timeouts++
		} else {
			t.Fatalf("unexpected non-winner result: %+v", r)
		}
	}
	if winners != 1 || timeouts != 1 {
		t.Fatalf("expected exactly 1 consumer and 1 timeout on shared cursor, got winners=%d timeouts=%d results=%+v", winners, timeouts, results)
	}

	// 2. Two concurrent readers with two staggered messages consume disjoint seqs (no duplicates).
	waitArgs2 := []string{"bus", "wait", "--state-dir", sdir, "--session", sid, "--for", "lead", "--cursor", "shared2", "--after", "1", "--timeout", "1500ms", "--json"}
	results2 := make([]procRes, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, o, e := runB06Subprocess(t, waitArgs2)
			results2[idx] = procRes{code: c, out: o, err: e}
		}(i)
	}
	time.Sleep(180 * time.Millisecond)
	env2, _ := mintBusEnvelope(sid, "collab", "deputy_a", "lead", "critique", "msg-seq2")
	_, _ = appendBusRecord(busPath, busRecord{Envelope: env2, TaskID: "r1"})
	time.Sleep(240 * time.Millisecond)
	env3, _ := mintBusEnvelope(sid, "collab", "deputy_b", "lead", "critique", "msg-seq3")
	_, _ = appendBusRecord(busPath, busRecord{Envelope: env3, TaskID: "r1"})
	wg.Wait()

	seenSeq := map[int]int{}
	for _, r := range results2 {
		if r.code != 0 {
			t.Fatalf("expected both readers to receive disjoint messages, got %+v", r)
		}
		var resp struct {
			Messages []busRecord `json:"messages"`
		}
		if err := json.Unmarshal([]byte(r.out), &resp); err != nil {
			t.Fatalf("decode reader json: %v (%q)", err, r.out)
		}
		for _, m := range resp.Messages {
			seenSeq[m.Seq]++
		}
	}
	if seenSeq[2] != 1 || seenSeq[3] != 1 {
		t.Fatalf("expected seq=2 and seq=3 each consumed exactly once, got %v", seenSeq)
	}

	// 3. Multi-seat wait WITHOUT --task-id MUST NOT mix round1 from deputy_a and round2 from deputy_b.
	sidMix := "tongtou-b06-r3-mix"
	mixBus, _ := resolveBusFile(sdir, sidMix)
	envA1, _ := mintBusEnvelope(sidMix, "collab", "deputy_a", "lead", "critique", "a-round1")
	envB2, _ := mintBusEnvelope(sidMix, "collab", "deputy_b", "lead", "critique", "b-round2")
	_, _ = appendBusRecord(mixBus, busRecord{Envelope: envA1, TaskID: "round1"})
	_, _ = appendBusRecord(mixBus, busRecord{Envelope: envB2, TaskID: "round2"})

	if code, _, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sidMix,
		"--for", "deputy_a,deputy_b", "--after", "0", "--timeout", "150ms"); code == 0 || !strings.Contains(diag, "WAIT_TIMEOUT") {
		t.Fatalf("round1 A + round2 B must NOT satisfy untagged multi-seat wait: code=%d diag=%q", code, diag)
	}

	// Once deputy_a also replies on round2, wait succeeds and returns ONLY round2 messages.
	envA2, _ := mintBusEnvelope(sidMix, "collab", "deputy_a", "lead", "critique", "a-round2")
	_, _ = appendBusRecord(mixBus, busRecord{Envelope: envA2, TaskID: "round2"})
	code, out, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sidMix,
		"--for", "deputy_a,deputy_b", "--after", "0", "--timeout", "500ms", "--json")
	if code != 0 {
		t.Fatalf("expected coherent round2 multi-seat wait to succeed: code=%d diag=%q", code, diag)
	}
	var wResp struct {
		Messages []busRecord `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &wResp); err != nil {
		t.Fatalf("decode wait json: %v", err)
	}
	if len(wResp.Messages) != 2 || wResp.Messages[0].TaskID != "round2" || wResp.Messages[1].TaskID != "round2" {
		t.Fatalf("expected only coherent round2 messages, got %+v", wResp.Messages)
	}
}

func TestBusB07RoundScopedQuorumAndManifestCrossVendor(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b07-r3-quorum"
	tmpDir := t.TempDir()
	synthFile := filepath.Join(tmpDir, "synth.md")
	_ = os.WriteFile(synthFile, []byte("# Formal Spec\nRound-scoped manifest-verified quorum.\n"), 0o600)

	// 1. Standalone digest-only seal without --task-id or manifest continues to work cleanly.
	code, out, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", synthFile, "--json")
	if code != 0 {
		t.Fatalf("standalone digest seal failed: %d %s", code, diag)
	}
	var dResp struct {
		SHA16               string `json:"sha256_16"`
		VotesChecked        bool   `json:"votes_checked"`
		ConsensusVerified   bool   `json:"consensus_verified"`
		CrossVendorVerified bool   `json:"cross_vendor_verified"`
	}
	_ = json.Unmarshal([]byte(out), &dResp)
	if dResp.VotesChecked || dResp.ConsensusVerified || dResp.CrossVendorVerified || len(dResp.SHA16) != 16 {
		t.Fatalf("unexpected standalone seal output: %+v", dResp)
	}
	sha16 := dResp.SHA16

	// 2. Round1 A + Round2 B on the SAME sha16 must NEVER pass seal.
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "round1", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_b", "--to", "all", "--task-id", "round2", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "openai")

	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--require-votes", "deputy_a,deputy_b"); c == 0 || !strings.Contains(d, "ERR_TASK_ID_REQUIRED") {
		t.Fatalf("missing --task-id on --require-votes must fail with ERR_TASK_ID_REQUIRED, got code=%d diag=%q", c, d)
	}
	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "round2", "--require-votes", "deputy_a,deputy_b"); c == 0 || !strings.Contains(d, "missing=[deputy_a]") {
		t.Fatalf("round1 A must not satisfy round2 seal: code=%d diag=%q", c, d)
	}

	// 3. Same-round votes WITHOUT session manifest MUST fail --require-cross-vendor with ERR_CROSS_VENDOR_UNVERIFIED.
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "round2", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	if c, _, d := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "round2", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor"); c == 0 || !strings.Contains(d, "ERR_CROSS_VENDOR_UNVERIFIED") {
		t.Fatalf("self-declared providers without manifest must fail with ERR_CROSS_VENDOR_UNVERIFIED, got code=%d diag=%q", c, d)
	}

	// 4. WITH session manifest recording distinct providers, --require-cross-vendor passes cleanly.
	trioDir := filepath.Join(sdir, "trio")
	_ = os.MkdirAll(trioDir, 0o700)
	manifestRaw, _ := json.Marshal(trioSessionManifest{
		Session: sid, Backend: "tmux", Worktree: tmpDir,
		Panes: []trioPaneManifest{
			{Role: "lead", CLI: "agy", Provider: "google"},
			{Role: "deputy_a", CLI: "grok", Provider: "xai"},
			{Role: "deputy_b", CLI: "codex", Provider: "openai"},
		},
	})
	_ = os.WriteFile(filepath.Join(trioDir, sid+".json"), manifestRaw, 0o600)
	code, out, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "round2", "--require-votes", "deputy_a,deputy_b", "--require-cross-vendor", "--json")
	if code != 0 {
		t.Fatalf("expected manifest-verified cross-vendor seal to pass: code=%d diag=%q", code, diag)
	}
	_ = json.Unmarshal([]byte(out), &dResp)
	if !dResp.VotesChecked || !dResp.ConsensusVerified || !dResp.CrossVendorVerified {
		t.Fatalf("expected verified consensus and cross_vendor_verified=true, got %+v", dResp)
	}
}

func TestBladeB11RawGitPathsLeadingSpaceBinaryAndNumstatError(t *testing.T) {
	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "base.go"), []byte("package base\n"), 0o600)
	runGitTest(t, repo, "add", "base.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")

	// 1. Text "x.go" + leading-space binary " x.go" MUST NOT collide via TrimSpace!
	_ = os.WriteFile(filepath.Join(repo, "x.go"), []byte("package base\nfunc X() int { return 1 }\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repo, " x.go"), []byte{0x00, 0x01, 0xff, 0xfe, 0x00}, 0o600)

	code, dryOut, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("blade dry-run failed: %d %s", code, diag)
	}
	var plan bladePlan
	if err := json.Unmarshal([]byte(dryOut), &plan); err != nil {
		t.Fatalf("decode plan: %v (%s)", err, dryOut)
	}
	if plan.Coverage != "partial" || !slices.Contains(plan.OmittedFiles, " x.go (binary)") ||
		!slices.Contains(plan.IncludedFiles, "x.go") || slices.Contains(plan.IncludedFiles, " x.go") {
		t.Fatalf("leading-space binary ' x.go' must be omitted as binary with coverage=partial: %+v", plan)
	}

	// 2. Checked numstat errors: failure in git diff --numstat MUST fail closed, never silently report full coverage.
	origGit := bladeGitRunner
	t.Cleanup(func() { bladeGitRunner = origGit })
	bladeGitRunner = func(ctx context.Context, dir string, args ...string) (string, error) {
		if slices.Contains(args, "--numstat") {
			return "", errors.New("simulated numstat failure")
		}
		return origGit(ctx, dir, args...)
	}
	if _, err := collectBladeGitDiff(context.Background(), repo, "", bladeMaxDiffBytes); err == nil || !strings.Contains(err.Error(), "numstat") {
		t.Fatalf("expected numstat failure to fail closed, got %v", err)
	}
}

func TestBladeB12StrictVerdictGrammarAndTargetSynthesisBinding(t *testing.T) {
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

	sdir := testStateDir(t)
	sid := "tongtou-b12-r3-blade"
	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o600)
	runGitTest(t, repo, "add", "app.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")
	_ = os.WriteFile(filepath.Join(repo, "feature.go"), []byte("package app\nfunc F() {}\n"), 0o600)

	tmpDir := t.TempDir()
	synthFile := filepath.Join(tmpDir, "synthesis.md")
	otherFile := filepath.Join(tmpDir, "other.md")
	_ = os.WriteFile(synthFile, []byte("# Target Synthesis B12\nStrict grammar and mandatory content binding.\n"), 0o600)
	_ = os.WriteFile(otherFile, []byte("# Different Document\nNot the target synthesis.\n"), 0o600)

	_, sOut, _ := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", synthFile, "--json")
	var dResp struct {
		SHA16 string `json:"sha256_16"`
	}
	_ = json.Unmarshal([]byte(sOut), &dResp)
	targetSHA := dResp.SHA16

	// 1. --target-sha16 WITHOUT matching --target-file MUST fail closed before calling model or voting.
	stubOutput = "All good.\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	if code, _, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--prompt", "review layout only",
		"--target-sha16", targetSHA, "--task-id", "r3", "--state-dir", sdir, "--bus-session", sid, "--json"); code == 0 || !strings.Contains(diag, "ERR_TARGET_SYNTHESIS_REQUIRED") {
		t.Fatalf("expected ERR_TARGET_SYNTHESIS_REQUIRED without --target-file, got code=%d diag=%q", code, diag)
	}
	if code, _, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", otherFile, "--target-sha16", targetSHA, "--task-id", "r3", "--state-dir", sdir, "--bus-session", sid, "--json"); code == 0 || !strings.Contains(diag, "ERR_TARGET_SHA16_MISMATCH") {
		t.Fatalf("expected ERR_TARGET_SHA16_MISMATCH for mismatched --target-file, got code=%d diag=%q", code, diag)
	}
	busPath, _ := resolveBusFile(sdir, sid)
	if recs, _, _ := readBusRecordsStrict(busPath, "", 0); len(recs) != 0 {
		t.Fatalf("rejected unbound target runs must publish zero bus records, found %d", len(recs))
	}

	// 2. Non-integer BLOCKERS and formatted conflicting VERDICT MUST be rejected in BOTH blade AND bus_quorum.
	badCases := []struct {
		name, body, wantVerdict string
		checkBusSummary         bool
	}{
		{"float_blockers", "VERDICT: ACCEPT\nBLOCKERS: 0.5\n", "UNPARSED", true},
		{"alnum_blockers", "VERDICT: ACCEPT\nBLOCKERS: 0abc\n", "UNPARSED", true},
		{"malformed_verdict", "VERDICT: ACCEPTABLE\nBLOCKERS: 0\n", "UNPARSED", true},
		{"trailing_verdict", "VERDICT: ACCEPT extra\nBLOCKERS: 0\n", "UNPARSED", false},
		{"bold_conflict", "VERDICT: ACCEPT\nBLOCKERS: 0\n**VERDICT**: CONTEST\n", "CONFLICTING", true},
		{"underscore_conflict", "VERDICT: ACCEPT\nBLOCKERS: 0\n__VERDICT__: CONTEST\n", "CONFLICTING", true},
		{"backtick_conflict", "VERDICT: ACCEPT\nBLOCKERS: 0\n`VERDICT`: CONTEST\n", "CONFLICTING", true},
	}
	var bResp struct {
		Sealed      bool   `json:"sealed"`
		Verdict     string `json:"verdict"`
		HasBlockers bool   `json:"has_blockers"`
		BusKind     string `json:"bus_kind"`
		TargetBound bool   `json:"target_bound"`
	}
	for _, tc := range badCases {
		stubOutput = tc.body
		code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
			"--target-file", synthFile, "--target-sha16", targetSHA, "--task-id", "r3",
			"--state-dir", sdir, "--bus-session", sid, "--json")
		if code != 0 {
			t.Fatalf("%s blade run failed: %d %s", tc.name, code, diag)
		}
		_ = json.Unmarshal([]byte(out), &bResp)
		if bResp.Sealed || bResp.Verdict != tc.wantVerdict || bResp.BusKind != "critique" {
			t.Fatalf("%s: expected unsealed critique (verdict=%s), got %+v", tc.name, tc.wantVerdict, bResp)
		}
		if tc.checkBusSummary {
			// Defense in depth: bus_quorum.extractStructuredVote must ALSO flag these summaries as conflicting!
			zero := 0
			env, _ := mintBusEnvelope(sid, "review", "blade", "*", "vote", "sha256_16="+targetSHA+" "+tc.body)
			_, _, _, _, conflict := extractStructuredVote(busRecord{
				Envelope: env, TaskID: "r3", Verdict: "ACCEPT", Blockers: &zero, SHA16: targetSHA, Provider: "anthropic",
			})
			if conflict == "" {
				t.Fatalf("%s: expected bus_quorum.extractStructuredVote to reject malformed/conflicting summary %q", tc.name, env.Summary)
			}
		}
	}

	// 3. Valid --target-file + matching --target-sha16 embeds exact synthesis into model input and passes end-to-end seal
	//    starting from a REAL default 3-seat manifest (lead/agy, deputy_a/grok, deputy_b/codex — NO hand-written 4th seat)!
	trioPlan3, perr := buildTrioPlan("tmux", sid, repo, "agy", "grok", "codex")
	if perr != nil {
		t.Fatalf("buildTrioPlan failed: %v", perr)
	}
	if serr := saveTrioManifestWithState(sdir, trioPlan3, map[string]string{"lead": "%0", "deputy_a": "%1", "deputy_b": "%2"}); serr != nil {
		t.Fatalf("saveTrioManifestWithState failed: %v", serr)
	}

	stubOutput = "Verified Target Synthesis B12.\nVERDICT: ACCEPT\nBLOCKERS: 0\n"
	code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", targetSHA, "--task-id", "r3",
		"--state-dir", sdir, "--bus-session", sid, "--json")
	if code != 0 {
		t.Fatalf("bound blade run failed: %d %s", code, diag)
	}
	if !strings.Contains(capturedPrompt, "# Target Synthesis B12") || !strings.Contains(capturedPrompt, "Strict grammar and mandatory content binding.") {
		t.Fatalf("expected target synthesis text embedded in model prompt, got: %q", capturedPrompt)
	}
	_ = json.Unmarshal([]byte(out), &bResp)
	if !bResp.Sealed || !bResp.TargetBound || bResp.Verdict != "ACCEPT" || !bResp.HasBlockers || bResp.BusKind != "vote" {
		t.Fatalf("expected sealed formal vote with target_bound=true, got %+v", bResp)
	}
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "r3", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", targetSHA, "--provider", "xai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "r3", "--require-votes", "deputy_a,blade", "--require-cross-vendor", "--broadcast", "--json"); code != 0 {
		t.Fatalf("expected end-to-end bound blade->bus->seal cross-vendor pass, got code=%d diag=%q", code, diag)
	}
}

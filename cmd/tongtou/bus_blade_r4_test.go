package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBusB06R4InterleavedRoundsNeverSkipped(t *testing.T) {
	sdir := testStateDir(t)
	sid := "tongtou-b06-r4-interleave"
	busPath, err := resolveBusFile(sdir, sid)
	if err != nil {
		t.Fatal(err)
	}

	// Exact Codex R3 B06 sequence:
	// 1. Write #1 A/r1, #2 A/r2, #3 B/r1 -> wait1 MUST deliver r1 (#1, #3) without skipping #2!
	for _, m := range []struct{ from, task, summary string }{
		{"deputy_a", "r1", "a-r1"},
		{"deputy_a", "r2", "a-r2"},
		{"deputy_b", "r1", "b-r1"},
	} {
		env, _ := mintBusEnvelope(sid, "collab", m.from, "lead", "critique", m.summary)
		if _, err := appendBusRecord(busPath, busRecord{Envelope: env, TaskID: m.task}); err != nil {
			t.Fatal(err)
		}
	}

	var w1 struct {
		Messages []busRecord `json:"messages"`
	}
	code, out, diag := captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "deputy_a,deputy_b", "--cursor", "shared", "--timeout", "500ms", "--json")
	if code != 0 {
		t.Fatalf("wait1 for r1 failed: code=%d diag=%q", code, diag)
	}
	if err := json.Unmarshal([]byte(out), &w1); err != nil {
		t.Fatalf("decode wait1 json: %v (%s)", err, out)
	}
	if len(w1.Messages) != 2 || w1.Messages[0].Seq != 1 || w1.Messages[1].Seq != 3 ||
		w1.Messages[0].TaskID != "r1" || w1.Messages[1].TaskID != "r1" {
		t.Fatalf("wait1 must deliver #1 and #3 (r1), got %+v", w1.Messages)
	}

	// 2. Write #4 B/r2 -> wait2 with the SAME --cursor shared MUST deliver #2 and #4 (r2)!
	env4, _ := mintBusEnvelope(sid, "collab", "deputy_b", "lead", "critique", "b-r2")
	if _, err := appendBusRecord(busPath, busRecord{Envelope: env4, TaskID: "r2"}); err != nil {
		t.Fatal(err)
	}

	var w2 struct {
		Messages []busRecord `json:"messages"`
	}
	code, out, diag = captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "deputy_a,deputy_b", "--cursor", "shared", "--timeout", "500ms", "--json")
	if code != 0 {
		t.Fatalf("wait2 for r2 with same cursor must succeed (not skip #2): code=%d diag=%q", code, diag)
	}
	if err := json.Unmarshal([]byte(out), &w2); err != nil {
		t.Fatalf("decode wait2 json: %v (%s)", err, out)
	}
	if len(w2.Messages) != 2 || w2.Messages[0].Seq != 2 || w2.Messages[1].Seq != 4 ||
		w2.Messages[0].TaskID != "r2" || w2.Messages[1].TaskID != "r2" {
		t.Fatalf("wait2 must deliver #2 and #4 (r2), got %+v", w2.Messages)
	}

	// 3. wait3 with same cursor must time out (neither r1 nor r2 replayed).
	if code, _, diag = captureRun(t, "bus", "wait", "--state-dir", sdir, "--session", sid,
		"--for", "deputy_a,deputy_b", "--cursor", "shared", "--timeout", "120ms"); code == 0 || !strings.Contains(diag, "WAIT_TIMEOUT") {
		t.Fatalf("wait3 must time out with zero replay: code=%d diag=%q", code, diag)
	}

	// 4. Backward compatibility: legacy integer cursor file ("2\n") treats <=2 as consumed and preserves gap on #4.
	legacyPath, err := resolveBusCursorFile(busPath, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, ok, err := readBusCursorState(legacyPath)
	if err != nil || !ok || !st.isConsumed(1) || !st.isConsumed(2) || st.isConsumed(3) {
		t.Fatalf("legacy integer cursor compatibility broken: ok=%t err=%v st=%+v", ok, err, st)
	}
	st.markConsumed([]int{4})
	if !st.isConsumed(1) || !st.isConsumed(2) || st.isConsumed(3) || !st.isConsumed(4) {
		t.Fatalf("legacy cursor after marking #4 must keep #1..#2 consumed and #3 unconsumed: %+v", st)
	}
}

func TestBusB07R4RealThreeSeatManifestAndBladeReceiptCrossVendor(t *testing.T) {
	mockAGYLogin(t)
	origRunner, origLook := bladeStreamRunner, bladeLookPath
	t.Cleanup(func() { bladeStreamRunner, bladeLookPath = origRunner, origLook })
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }
	bladeStreamRunner = func(_ context.Context, _ string, _ seatExecSpec, emit deltaFunc) error {
		emit("Independent audit passed.\nVERDICT: ACCEPT\nBLOCKERS: 0\n", false)
		return nil
	}

	sdir := testStateDir(t)
	sid := "tongtou-b07-r4-real-trio"
	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o600)
	runGitTest(t, repo, "add", "app.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")
	_ = os.WriteFile(filepath.Join(repo, "change.go"), []byte("package app\nfunc C() int { return 1 }\n"), 0o600)

	// 1. Start from REAL default 3-seat buildTrioPlan + saveTrioManifestWithState (NO hand-written 4th seat!).
	plan, err := buildTrioPlan("tmux", sid, repo, "agy", "grok", "codex")
	if err != nil {
		t.Fatalf("buildTrioPlan failed: %v", err)
	}
	if err := saveTrioManifestWithState(sdir, plan, map[string]string{"lead": "%0", "deputy_a": "%1", "deputy_b": "%2"}); err != nil {
		t.Fatalf("saveTrioManifestWithState failed: %v", err)
	}

	synthFile := filepath.Join(t.TempDir(), "spec.md")
	_ = os.WriteFile(synthFile, []byte("# Real Three-Seat Provenance Spec\nKeep 3-pane manifest untouched.\n"), 0o600)
	_, sOut, _ := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid, "--file", synthFile, "--json")
	var dResp struct {
		SHA16               string `json:"sha256_16"`
		CrossVendorVerified bool   `json:"cross_vendor_verified"`
	}
	_ = json.Unmarshal([]byte(sOut), &dResp)
	sha16 := dResp.SHA16

	// 2. Without running blade, a self-declared blade vote MUST FAIL --require-cross-vendor with ERR_CROSS_VENDOR_UNVERIFIED.
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "t-fake", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "blade", "--to", "all", "--task-id", "t-fake", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "anthropic")
	if code, _, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "t-fake", "--require-votes", "deputy_a,blade", "--require-cross-vendor"); code == 0 || !strings.Contains(diag, "ERR_CROSS_VENDOR_UNVERIFIED") {
		t.Fatalf("forged blade vote without real blade run must fail ERR_CROSS_VENDOR_UNVERIFIED: code=%d diag=%q", code, diag)
	}

	// 3. Real blade invocation persists <stateDir>/blade-receipts/<session>.json WITHOUT touching trio/!
	code, bOut, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", synthFile, "--target-sha16", sha16, "--task-id", "t-real",
		"--state-dir", sdir, "--bus-session", sid, "--json")
	if code != 0 {
		t.Fatalf("real blade run failed: code=%d out=%s diag=%s", code, bOut, diag)
	}
	if _, err := os.Stat(filepath.Join(sdir, "blade-receipts", sid+".json")); err != nil {
		t.Fatalf("expected dedicated blade-receipts/%s.json, stat err=%v", sid, err)
	}
	if _, err := os.Stat(filepath.Join(sdir, "trio", sid+"-blade.json")); !os.IsNotExist(err) {
		t.Fatalf("blade receipt must NEVER be written under trio/, stat err=%v", err)
	}
	receipt, rerr := loadBladeSeatReceipt(sdir, sid)
	if rerr != nil || receipt.Type != bladeSeatReceiptType || receipt.Session != sid || receipt.Role != "blade" || receipt.Provider != "anthropic" || receipt.TaskID != "t-real" {
		t.Fatalf("expected verified blade seat receipt, got err=%v rec=%+v", rerr, receipt)
	}
	manifest, merr := loadTrioManifestFromState(sdir, sid)
	if merr != nil || len(manifest.Panes) != 3 {
		t.Fatalf("3-pane manifest must remain untouched with exactly 3 panes, got err=%v panes=%+v", merr, manifest.Panes)
	}

	// 4. Cross-vendor seal (deputy_a + blade) PASSES for t-real with cross_vendor_verified=true!
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "t-real", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	code, sealOut, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "t-real", "--require-votes", "deputy_a,blade", "--require-cross-vendor", "--json")
	if code != 0 {
		t.Fatalf("expected real 3-seat + blade receipt cross-vendor seal to pass: code=%d diag=%q", code, diag)
	}
	dResp.CrossVendorVerified = false
	_ = json.Unmarshal([]byte(sealOut), &dResp)
	if !dResp.CrossVendorVerified {
		t.Fatalf("expected cross_vendor_verified=true, got %s", sealOut)
	}

	// 5. Forged blade vote on another task (t-other) STILL fails ERR_CROSS_VENDOR_UNVERIFIED; provider spoof fails mismatch!
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "t-other", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "xai")
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "blade", "--to", "all", "--task-id", "t-other", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "anthropic")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "t-other", "--require-votes", "deputy_a,blade", "--require-cross-vendor"); code == 0 || !strings.Contains(diag, "ERR_CROSS_VENDOR_UNVERIFIED") {
		t.Fatalf("blade receipt for t-real must not vouch for t-other: code=%d diag=%q", code, diag)
	}
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "blade", "--to", "all", "--task-id", "t-real", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", sha16, "--provider", "openai")
	if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", synthFile, "--task-id", "t-real", "--require-votes", "deputy_a,blade", "--require-cross-vendor"); code == 0 || !strings.Contains(diag, "provider mismatch") {
		t.Fatalf("spoofed blade provider must fail mismatch against receipt: code=%d diag=%q", code, diag)
	}
}

func TestBladeB11R4GitRepoRootConsistencyFromSubdir(t *testing.T) {
	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "base.go"), []byte("package base\n"), 0o600)
	runGitTest(t, repo, "add", "base.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")

	// Exact Codex R3 B11 setup:
	// - repo root has untracked binary x.go
	// - subdir sub/ has text sub/x.go excluded via .git/info/exclude
	_ = os.WriteFile(filepath.Join(repo, "x.go"), []byte{0x00, 0x01, 0xff, 0xfe, 0x00}, 0o600)
	subDir := filepath.Join(repo, "sub")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(subDir, "x.go"), []byte("package sub\nfunc X() int { return 42 }\n"), 0o600)
	_ = os.WriteFile(filepath.Join(subDir, "clean.go"), []byte("package sub\nfunc Clean() {}\n"), 0o600)
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("sub/x.go\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for label, wd := range map[string]string{"repo_root": repo, "subdir": subDir} {
		code, dryOut, diag := captureRun(t, "blade", "--via", "agy", "--worktree", wd, "--diff", "--dry-run", "--json")
		if code != 0 {
			t.Fatalf("%s dry-run failed: code=%d diag=%q", label, code, diag)
		}
		var plan bladePlan
		if err := json.Unmarshal([]byte(dryOut), &plan); err != nil {
			t.Fatalf("%s decode plan: %v (%s)", label, err, dryOut)
		}
		if plan.Coverage != "partial" || !slices.Contains(plan.OmittedFiles, "x.go (binary)") ||
			slices.Contains(plan.IncludedFiles, "x.go") || !slices.Contains(plan.IncludedFiles, "sub/clean.go") {
			t.Fatalf("%s must resolve git root and omit binary x.go while including sub/clean.go: %+v", label, plan)
		}
	}
}

func TestBladeB12R4RedactionAlteredTargetDowngradesToAdvisory(t *testing.T) {
	mockAGYLogin(t)
	origRunner, origLook := bladeStreamRunner, bladeLookPath
	t.Cleanup(func() { bladeStreamRunner, bladeLookPath = origRunner, origLook })
	bladeLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }

	var capturedPrompt string
	bladeStreamRunner = func(_ context.Context, _ string, spec seatExecSpec, emit deltaFunc) error {
		capturedPrompt = spec.Prompt
		emit("Reviewed.\nVERDICT: ACCEPT\nBLOCKERS: 0\n", false)
		return nil
	}

	sdir := testStateDir(t)
	sid := "tongtou-b12-r4-redact"
	repo := t.TempDir()
	runGitTest(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "base.go"), []byte("package base\n"), 0o600)
	runGitTest(t, repo, "add", "base.go")
	runGitTest(t, repo, "commit", "-q", "-m", "init")
	_ = os.WriteFile(filepath.Join(repo, "ok.go"), []byte("package base\nfunc OK() {}\n"), 0o600)

	// 1. Exact Codex R3 B12 cases: GET /v1/orders vs GET /v1/customers both redact to "GET [PATH]"!
	//    Redaction MUST remain active (no raw path leak), AND both MUST downgrade to target_bound=false,
	//    sealed=false, bus_kind="critique", failing bus seal --require-votes blade!
	tmpDir := t.TempDir()
	for _, tc := range []struct {
		name, body, leakedPath string
	}{
		{"orders", "GET /v1/orders", "/v1/orders"},
		{"customers", "GET /v1/customers", "/v1/customers"},
	} {
		tf := filepath.Join(tmpDir, tc.name+".md")
		_ = os.WriteFile(tf, []byte(tc.body), 0o600)
		rawSHA, shaErr := sealedDigest("bus-verdict", tc.body)
		if shaErr != nil {
			t.Fatal(shaErr)
		}

		code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo,
			"--target-file", tf, "--target-sha16", rawSHA, "--task-id", "t-"+tc.name,
			"--state-dir", sdir, "--bus-session", sid, "--json")
		if code != 0 {
			t.Fatalf("%s blade run failed: code=%d diag=%q", tc.name, code, diag)
		}
		if strings.Contains(capturedPrompt, tc.leakedPath) || !strings.Contains(capturedPrompt, "GET [PATH]") {
			t.Fatalf("%s must keep redaction in model prompt (no raw leak): %q", tc.name, capturedPrompt)
		}
		var resp struct {
			OK               bool   `json:"ok"`
			Sealed           bool   `json:"sealed"`
			TargetBound      bool   `json:"target_bound"`
			TargetRedacted   bool   `json:"target_redacted"`
			TargetSHA16      string `json:"target_sha16"`
			TargetVisibleSHA string `json:"target_visible_sha16"`
			AdvisoryNote     string `json:"advisory_note"`
			BusKind          string `json:"bus_kind"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("%s decode json: %v (%s)", tc.name, err, out)
		}
		if resp.TargetBound || !resp.TargetRedacted || resp.Sealed || resp.OK || resp.BusKind != "critique" ||
			resp.TargetSHA16 != rawSHA || resp.TargetVisibleSHA == rawSHA || !strings.Contains(resp.AdvisoryNote, "redaction") {
			t.Fatalf("%s redaction-altered target must downgrade to unsealed advisory critique: %+v", tc.name, resp)
		}
		if code, _, diag = captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
			"--file", tf, "--task-id", "t-"+tc.name, "--require-votes", "blade"); code == 0 || !strings.Contains(diag, "ERR_QUORUM_UNMET") {
			t.Fatalf("%s downgraded advisory critique must NOT satisfy bus seal --require-votes blade: code=%d diag=%q", tc.name, code, diag)
		}
	}

	// 2. Also verify --prompt with redaction-altered content cannot bind --target-sha16!
	ordersRawSHA, shaErr := sealedDigest("bus-verdict", "GET /v1/orders")
	if shaErr != nil {
		t.Fatal(shaErr)
	}
	code, out, diag := captureRun(t, "blade", "--via", "agy", "--worktree", repo,
		"--prompt", "GET /v1/orders", "--target-sha16", ordersRawSHA, "--task-id", "t-prompt-redact",
		"--state-dir", sdir, "--bus-session", sid, "--json")
	if code != 0 {
		t.Fatalf("prompt redaction blade run failed: %d %s", code, diag)
	}
	var pResp struct {
		Sealed         bool   `json:"sealed"`
		TargetBound    bool   `json:"target_bound"`
		TargetRedacted bool   `json:"target_redacted"`
		BusKind        string `json:"bus_kind"`
	}
	_ = json.Unmarshal([]byte(out), &pResp)
	if pResp.TargetBound || !pResp.TargetRedacted || pResp.Sealed || pResp.BusKind != "critique" {
		t.Fatalf("redaction-altered --prompt must also downgrade to advisory critique: %+v", pResp)
	}

	// 3. Normal unredacted-unchanged synthesis passes blade -> bus -> seal with matching visible/target/vote/seal SHA16!
	plan, _ := buildTrioPlan("tmux", sid, repo, "agy", "grok", "codex")
	_ = saveTrioManifestWithState(sdir, plan, map[string]string{"lead": "%0", "deputy_a": "%1", "deputy_b": "%2"})
	cleanFile := filepath.Join(tmpDir, "clean.md")
	cleanBody := "# Converged Plan\nExact unredacted bytes verified identically across prompt, vote, and seal.\n"
	_ = os.WriteFile(cleanFile, []byte(cleanBody), 0o600)
	cleanSHA, shaErr := sealedDigest("bus-verdict", cleanBody)
	if shaErr != nil {
		t.Fatal(shaErr)
	}

	code, out, diag = captureRun(t, "blade", "--via", "agy", "--worktree", repo, "--diff",
		"--target-file", cleanFile, "--target-sha16", cleanSHA, "--task-id", "t-clean",
		"--state-dir", sdir, "--bus-session", sid, "--json")
	if code != 0 {
		t.Fatalf("clean blade run failed: %d %s", code, diag)
	}
	if !strings.Contains(capturedPrompt, cleanBody) || !strings.Contains(capturedPrompt, "sha256_16="+cleanSHA) {
		t.Fatalf("expected exact clean target text and sha16 in prompt: %q", capturedPrompt)
	}
	var cResp struct {
		Sealed           bool   `json:"sealed"`
		TargetBound      bool   `json:"target_bound"`
		TargetRedacted   bool   `json:"target_redacted"`
		TargetSHA16      string `json:"target_sha16"`
		TargetVisibleSHA string `json:"target_visible_sha16"`
		BusKind          string `json:"bus_kind"`
	}
	_ = json.Unmarshal([]byte(out), &cResp)
	if !cResp.Sealed || !cResp.TargetBound || cResp.TargetRedacted || cResp.BusKind != "vote" ||
		cResp.TargetSHA16 != cleanSHA || cResp.TargetVisibleSHA != cleanSHA {
		t.Fatalf("expected clean target to bind and vote identically: %+v", cResp)
	}
	_, _, _ = captureRun(t, "bus", "send", "--state-dir", sdir, "--session", sid,
		"--from", "deputy_a", "--to", "all", "--task-id", "t-clean", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", cleanSHA, "--provider", "xai")
	code, sealOut, diag := captureRun(t, "bus", "seal", "--state-dir", sdir, "--session", sid,
		"--file", cleanFile, "--task-id", "t-clean", "--require-votes", "deputy_a,blade", "--require-cross-vendor", "--json")
	if code != 0 {
		t.Fatalf("clean blade->bus->seal cross-vendor pass failed: %d %s", code, diag)
	}
	var sResp struct {
		SHA16               string `json:"sha256_16"`
		CrossVendorVerified bool   `json:"cross_vendor_verified"`
	}
	_ = json.Unmarshal([]byte(sealOut), &sResp)
	if sResp.SHA16 != cleanSHA || !sResp.CrossVendorVerified {
		t.Fatalf("expected seal sha16=%s and cross_vendor_verified=true, got %+v", cleanSHA, sResp)
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeToolCallSSEAndEmptyStreamGuard(t *testing.T) {
	ssePayload := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"checking peers..."}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_peer_1","type":"function","function":{"name":"tongtou_","arguments":"{\"to\":\"all\","}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"peer","arguments":"\"task\":\"blind review\"}"}}]}}]}`,
		`data: [DONE]`,
		"",
	}, "\n")
	var reason string
	tcs, err := parseOpenAISSEStreamWithTools(strings.NewReader(ssePayload), "TestProvider", func(chunk string, reasoning bool) {
		if reasoning {
			reason += chunk
		}
	})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if len(tcs) != 1 || tcs[0].ID != "call_peer_1" || tcs[0].Function.Name != "tongtou_peer" {
		t.Fatalf("unexpected tool calls: %+v", tcs)
	}
	if !strings.Contains(tcs[0].Function.Arguments, `"blind review"`) || reason != "checking peers..." {
		t.Fatalf("unexpected args=%q reason=%q", tcs[0].Function.Arguments, reason)
	}
}

func TestPeerBridgeBusyIsolationOrderAndGradeRecompute(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"

	models := app.studio.models()
	byRoute := map[string]studioModel{}
	for _, m := range models {
		byRoute[m.Route] = m
	}

	rec := httptest.NewRecorder()
	sse := &sseWriter{w: rec, flush: rec}
	in := streamRequest{
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"}},
		PeerSeats: []streamSeatReq{
			{Role: "deputy_a", Route: "sim:offline", Model: "offline"},
			{Role: "deputy_b", Route: "sim:offline", Model: "offline"},
		},
	}
	sess := app.maybeOpenLeadPeerBridge(context.Background(), sse, "th-testpeer01", "run-lead01", "zh-CN", "", in, byRoute, nil)
	if sess == nil {
		t.Fatal("expected peerBridgeSession")
	}

	// Simulate deputy_a busy with its own independent turn -> peer dispatch must NOT clobber deputy_a!
	if !app.studio.tryAcquireSeatRun("th-testpeer01", "deputy_a", "run-independent-a") {
		t.Fatal("failed to acquire independent run for deputy_a")
	}
	replies, code, derr := sess.dispatchPeers(context.Background(), "all", "你好，请独立核查")
	if derr != nil || code != http.StatusOK || len(replies) != 2 {
		t.Fatalf("dispatchPeers failed: code=%d err=%v replies=%+v", code, derr, replies)
	}
	if replies[0].Role != "deputy_a" || replies[0].Status != "busy" {
		t.Fatalf("expected deputy_a busy isolation, got %+v", replies[0])
	}
	if replies[1].Role != "deputy_b" || replies[1].Status != "done" || replies[1].Output == "" {
		t.Fatalf("expected deputy_b done reply, got %+v", replies[1])
	}

	// Release deputy_a and run a 2nd hop to deputy_a -> verify deterministic batch order & in-turn history
	app.studio.releaseSeatRun("th-testpeer01", "deputy_a", "run-independent-a")
	replies2, _, derr2 := sess.dispatchPeers(context.Background(), "deputy_a", "第二跳补充核对")
	if derr2 != nil || len(replies2) != 1 || replies2[0].Status != "done" {
		t.Fatalf("second hop failed: err=%v replies=%+v", derr2, replies2)
	}

	app.closeLeadPeerBridge(sess)
	mergedTurns, mergedEnvs := sess.mergeIntoTurn([]threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Status: "done", Output: "lead summary"},
	}, nil)
	if len(mergedTurns) != 3 || mergedTurns[1].Role != "deputy_b" || mergedTurns[2].Role != "deputy_a" {
		t.Fatalf("expected deterministic dispatch order [lead, deputy_b, deputy_a], got %+v", mergedTurns)
	}
	if !strings.Contains(mergedTurns[1].Prompt, "你好，请独立核查") || !strings.Contains(mergedTurns[2].Prompt, "第二跳补充核对") {
		t.Fatalf("expected per-seat Prompt recorded on peer turns: %+v", mergedTurns)
	}
	// 2 dispatches (deputy_b + deputy_a) + 2 replies = 4 peer envelopes (zero duplicate draft envelopes!)
	if len(mergedEnvs) != 4 {
		t.Fatalf("expected exactly 4 peer envelopes, got %d", len(mergedEnvs))
	}
}

func TestClearWatermarkTruncatesHistoryAndWorktreeSessionIsolation(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-clearmark01"
	dirA := t.TempDir()
	dirB := t.TempDir()

	// Permission & worktree session slot strict isolation (read_only NEVER falls back to workspace session)
	app.studio.setCLISessionForWorkDir(tid, dirA, "deputy_a", "cli:grok", "workspace", "sess-grok-ws-dirA")
	if got := app.studio.getCLISessionForWorkDir(tid, dirA, "deputy_a", "cli:grok", "read_only"); got != "" {
		t.Fatalf("read_only must not inherit workspace CLI session, got %q", got)
	}
	if got := app.studio.getCLISessionForWorkDir(tid, dirB, "deputy_a", "cli:grok", "workspace"); got != "" {
		t.Fatalf("dirB must not inherit dirA CLI session, got %q", got)
	}

	// Upsert Turn 1 with a peer-specific Prompt, then /clear deputy_b and verify ClearedTurnIdx
	app.studio.upsertTurnWithWorktree(tid, "trio", dirA, threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "user root prompt",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Status: "done", Output: "lead answer 1"},
			{Role: "deputy_b", Route: "sim:offline", Prompt: "[主写席 → 本席] peer sub-task", Status: "done", Output: "peer answer 1"},
		},
	})
	app.studio.clearSeatContext(tid, "deputy_b")
	th := app.studio.getThread(tid)
	if th == nil || th.ClearedTurnIdx["deputy_b"] != 1 {
		t.Fatalf("expected ClearedTurnIdx[deputy_b]==1 after /clear, got %+v", th)
	}

	// Stream Turn 2 on deputy_b and verify single-mint envelopes + clean persistence
	body, _ := json.Marshal(streamRequest{
		ThreadID: tid,
		Prompt:   "post-clear fresh question",
		Mode:     "trio",
		Seats:    []streamSeatReq{{Role: "deputy_b", Route: "sim:offline", Model: "offline"}},
	})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/stream", bytes.NewReader(body))
	signTestRequest(app, req)
	rec := httptest.NewRecorder()
	app.handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("stream failed: %d %s", rec.Code, rec.Body.String())
	}
	th2 := app.studio.getThread(tid)
	lastTurn := th2.Turns[len(th2.Turns)-1]
	// Exactly 1 brief + 1 draft = 2 envelopes (no duplicate minting!)
	if len(lastTurn.Envelopes) != 2 {
		t.Fatalf("expected 2 envelopes (brief + single-mint draft), got %d: %+v", len(lastTurn.Envelopes), lastTurn.Envelopes)
	}
}

func TestReadOnlyCLIArgsEliminateShellGlobs(t *testing.T) {
	exe := selfBinaryPath()
	// 1. Downstream peer read_only (no TONGTOU_PEER_CAP): shell tools strictly disallowed across Grok & Claude!
	roPeerSpec := seatExecSpec{Permission: "read_only"}
	grokRO, _ := buildCLIInvocationArgs("grok", roPeerSpec, "prompt", "", "grok-4.7", "xhigh")
	grokJoined := strings.Join(grokRO, " ")
	if !strings.Contains(grokJoined, "run_terminal_command") || !strings.Contains(grokJoined, "--reasoning-effort xhigh") || strings.Contains(grokJoined, "*tongtou*") || strings.Contains(grokJoined, "git diff*") {
		t.Fatalf("grok strict read-only must disallow run_terminal_command and contain zero wildcards: %s", grokJoined)
	}
	claudeRO, _ := buildCLIInvocationArgs("claude", roPeerSpec, "prompt", "", "sonnet", "medium")
	claudeJoined := strings.Join(claudeRO, " ")
	if !strings.Contains(claudeJoined, "--disallowedTools Bash,Edit,Write") || strings.Contains(claudeJoined, "*tongtou*") {
		t.Fatalf("claude strict read-only must disallow Bash completely: %s", claudeJoined)
	}

	// 2. Top-level read_only caller EVEN WITH TONGTOU_PEER_CAP: all CLIs strictly disallow shell execution!
	roCallerSpec := seatExecSpec{
		Permission: "read_only",
		ExtraEnv:   []string{"TONGTOU_PEER_CAP=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
	}
	grokCaller, _ := buildCLIInvocationArgs("grok", roCallerSpec, "prompt", "", "grok-4.7", "medium")
	grokCallerStr := strings.Join(grokCaller, " ")
	if !strings.Contains(grokCallerStr, "run_terminal_command") || strings.Contains(grokCallerStr, "Bash(") {
		t.Fatalf("grok read-only must disallow run_terminal_command even with peer cap: %s", grokCallerStr)
	}
	claudeCaller, _ := buildCLIInvocationArgs("claude", roCallerSpec, "prompt", "", "sonnet", "medium")
	claudeCallerStr := strings.Join(claudeCaller, " ")
	if !strings.Contains(claudeCallerStr, "--disallowedTools Bash,Edit,Write") || strings.Contains(claudeCallerStr, "Bash("+exe) {
		t.Fatalf("claude read-only must disallow Bash completely even with peer cap: %s", claudeCallerStr)
	}
}

func TestCodexReadOnlySkipsPeerShellPromptInjection(t *testing.T) {
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"
	byRoute := map[string]studioModel{}
	for _, m := range app.studio.models() {
		byRoute[m.Route] = m
	}
	rec := httptest.NewRecorder()
	sse := &sseWriter{w: rec, flush: rec}
	in := streamRequest{
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex", Model: "gpt-6.3-astra"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline", Model: "offline"}},
	}
	sess := app.maybeOpenLeadPeerBridge(context.Background(), sse, "th-codex-ro", "run-codex-ro", "zh-CN", "", in, byRoute, nil)
	if sess == nil {
		t.Fatal("expected peerBridgeSession")
	}
	defer app.closeLeadPeerBridge(sess)

	for _, r := range []string{"cli:agy", "cli:claude", "cli:codex", "cli:grok", "cli:gemini", "cli:qwen", "cli:kimi"} {
		roSpec := seatExecSpec{Role: "lead", Route: r, Permission: "read_only"}
		sess.augmentLeadSpec("127.0.0.1:17788", &roSpec)
		if len(roSpec.ExtraEnv) != 0 || strings.Contains(roSpec.System, "peer ") {
			t.Fatalf("%s read_only must skip shell peer injection: env=%v system=%q", r, roSpec.ExtraEnv, roSpec.System)
		}
	}
	sess.callerOwnsWriteLock = true
	wsSpec := seatExecSpec{Role: "lead", Route: "cli:codex", Permission: "workspace"}
	sess.augmentLeadSpec("127.0.0.1:17788", &wsSpec)
	if !hasPeerBridgeEnv(wsSpec.ExtraEnv) || !strings.Contains(wsSpec.MeshLine, "peer ") {
		t.Fatalf("codex workspace mode must receive TONGTOU_PEER_CAP and peer prompt: env=%v system=%q", wsSpec.ExtraEnv, wsSpec.MeshLine)
	}
}

func TestIsPurePeerCommandAndPeerCapRedaction(t *testing.T) {
	if !isPurePeerCommand(`'/usr/local/bin/tongtou' peer --to all --task '打个招呼'`) {
		t.Fatal("expected valid pure peer command to return true")
	}
	for _, compound := range []string{
		`/usr/local/bin/tongtou peer --to all --task hi; rm -rf /tmp/x`,
		`/usr/local/bin/tongtou peer --to all --task hi && whoami`,
		`/usr/local/bin/tongtou peer --to all --task hi | cat`,
		`/usr/local/bin/tongtou peer --to all --task hi > /tmp/out`,
		"/usr/local/bin/tongtou peer --to all --task hi\nmkdir /tmp/pwn",
		"/usr/local/bin/tongtou peer --to all --task hi\rwhoami",
		"`whoami` /usr/local/bin/tongtou peer --to all --task hi",
		"$(id) /usr/local/bin/tongtou peer --to all --task hi",
	} {
		if isPurePeerCommand(compound) {
			t.Fatalf("expected compound shell command to be rejected by isPurePeerCommand: %q", compound)
		}
	}

	st := newStudioState("", "")
	leaked := "env TONGTOU_PEER_CAP=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef ran"
	scrubbed := st.scrubLocalText(leaked)
	if strings.Contains(scrubbed, "0123456789abcdef") {
		t.Fatalf("expected TONGTOU_PEER_CAP capability secret to be scrubbed, got %q", scrubbed)
	}
}

func TestWorktreeWriteLockBlocksParentChildOverlap(t *testing.T) {
	st := newStudioState("", "")
	parent := t.TempDir()
	child := filepath.Join(parent, "subpkg")
	if !st.tryAcquireWorktreeWrite(parent, "run-parent") {
		t.Fatal("expected parent acquire to succeed")
	}
	if st.tryAcquireWorktreeWrite(child, "run-child") {
		t.Fatal("expected child worktree write acquire to fail while parent is locked")
	}
	st.releaseWorktreeWrite(parent, "run-parent")
	if !st.tryAcquireWorktreeWrite(child, "run-child") {
		t.Fatal("expected child acquire to succeed after parent release")
	}
	if st.tryAcquireWorktreeWrite(parent, "run-parent-2") {
		t.Fatal("expected parent acquire to fail while child is locked")
	}
	st.releaseWorktreeWrite(child, "run-child")
}

func TestCancelSeatExecIsolationAndIncompleteSSERejection(t *testing.T) {
	st := newStudioState("", "")
	b1Stopped, b2Stopped := false, false
	st.registerSeatCancel("run-1:d0:deputy_a", "deputy_a", func() { b1Stopped = true })
	st.registerSeatCancel("run-1:d1:deputy_a", "deputy_a", func() { b2Stopped = true })

	// Stopping batch 0 by exact execID must NOT cancel batch 1 (Codex H-03)!
	if !st.cancelSeatExec("run-1", "deputy_a", "run-1:d0:deputy_a") {
		t.Fatal("expected cancelSeatExec for batch 0 to return true")
	}
	if !b1Stopped || b2Stopped {
		t.Fatalf("expected only batch 0 cancelled, got b1=%v b2=%v", b1Stopped, b2Stopped)
	}
	// Repeating stale stop for batch 0 returns false without touching batch 1
	if st.cancelSeatExec("run-1", "deputy_a", "run-1:d0:deputy_a") || b2Stopped {
		t.Fatal("stale stop must not cancel batch 1")
	}

	// Truncated SSE stream without [DONE] or finish_reason must fail (Codex H-05)!
	truncated := "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"
	if _, err := parseOpenAISSEStreamWithTools(strings.NewReader(truncated), "TestProv", func(string, bool) {}); err == nil {
		t.Fatal("expected incomplete SSE stream without [DONE] or finish_reason to error")
	}
}

func TestMidTurnClearEpochOversizedTurnStorageAndHandoffLock(t *testing.T) {
	sd := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", sd, "", false)
	if err != nil {
		t.Fatal(err)
	}
	tid := "th-epochtest01"
	ws := t.TempDir()
	app.studio.upsertTurnWithWorktree(tid, "trio", ws, threadTurn{
		ID: "turn-0", RunID: "run-0", Prompt: "init",
		Seats: []threadSeatTurn{{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "old"}},
	})
	app.studio.closeSliceGovernance(tid, "sealed slice summary", "abcdef0123456789", false)
	snap := app.studio.snapshotClearSeqs(tid)

	// Mid-turn /clear happens before in-flight turn finishes archiving (Codex H-08)
	app.studio.clearSeatContext(tid, "deputy_a")
	th := app.studio.upsertTurnWithClearSnapshot(tid, "trio", ws, threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "inflight",
		Seats: []threadSeatTurn{{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "stale-peer"}},
	}, snap)
	wantPreClearEpoch := snap["deputy_a"]
	if wantPreClearEpoch != 1 {
		t.Fatalf("expected closeSliceGovernance to bump deputy_a ClearSeq to 1, got %+v", snap)
	}
	if th.Turns[len(th.Turns)-1].Seats[0].ClearEpoch != wantPreClearEpoch || app.studio.seatClearSeq(tid, "deputy_a") != wantPreClearEpoch+1 {
		t.Fatalf("expected late-archived turn to retain pre-clear ClearEpoch=%d while current seq=%d, got %+v (cur=%d)", wantPreClearEpoch, wantPreClearEpoch+1, th.Turns[len(th.Turns)-1].Seats, app.studio.seatClearSeq(tid, "deputy_a"))
	}
	if got := prependLifecycleContext(app.studio.getThread(tid), "deputy_a", "fresh"); strings.Contains(got, "sealed slice summary") {
		t.Fatalf("expected manual /clear to suppress prior LatestHandoffBrief for deputy_a, got %q", got)
	}
	if gotLead := prependLifecycleContext(app.studio.getThread(tid), "lead", "fresh"); !strings.Contains(gotLead, "sealed slice summary") {
		t.Fatalf("expected deputy_a /clear NOT to wipe lead LatestHandoffBrief, got %q", gotLead)
	}

	// Pre-Turn-1 /clear + fresh post-clear turn BEFORE old turn archives late: fresh turn MUST be preserved (Codex H-08)
	firstTID := "th-prearchive01"
	preSnap := app.studio.snapshotClearSeqs(firstTID)
	app.studio.clearSeatContext(firstTID, "deputy_a")
	if app.studio.seatClearSeq(firstTID, "deputy_a") == 0 {
		t.Fatal("expected pre-Turn-1 clearSeatContext to record non-zero clear sequence")
	}
	app.studio.upsertTurnWithWorktree(firstTID, "trio", ws, threadTurn{
		ID: "turn-a-fresh", RunID: "run-a-fresh", Prompt: "a fresh post-clear",
		Seats: []threadSeatTurn{{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "a-keep"}},
	})
	firstTh := app.studio.upsertTurnWithClearSnapshot(firstTID, "trio", ws, threadTurn{
		ID: "turn-late", RunID: "run-late", Prompt: "late",
		Seats: []threadSeatTurn{
			{Role: "lead", Route: "sim:offline", Status: "done", Output: "lead-keep"},
			{Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "a-stale"},
		},
	}, preSnap)
	curSeqA := app.studio.seatClearSeq(firstTID, "deputy_a")
	if firstTh.Turns[0].Seats[0].ClearEpoch != curSeqA || firstTh.Turns[1].Seats[1].ClearEpoch >= curSeqA {
		t.Fatalf("expected post-clear turn ClearEpoch==%d and late turn ClearEpoch<%d, got %+v", curSeqA, curSeqA, firstTh.Turns)
	}

	// Fail-closed vote parser + unverified read-only CLI refusal (Codex H-05 & CLI read_only lock)
	for _, badVote := range []string{
		"暂无法判断",
		"VERDICT: ACCEPT 或 CONTEST\nBLOCKERS: 0",
		"VERDICT: DO NOT ACCEPT\nBLOCKERS: 0",
		"NOTE: ACCEPT without verdict header",
		"VERDICT: ACCEPT",
		"VERDICT: ACCEPT\nBLOCKERS: 未核实",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nBLOCKERS: 2",
		"VERDICT: CONTEST\nVERDICT: ACCEPT\nBLOCKERS: 0",
		"VERDICT: ACCEPT (blockers=2)\nBLOCKERS: 0",
		"VERDICT: ACCEPT - 未通过\nBLOCKERS: 0",
		"VERDICT: ACCEPT\nBLOCKER: 0",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: VERDICT: CONTEST",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: VERDICT:CONTEST, BLOCKERS=2",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: __VERDICT__: CONTEST, __BLOCKERS__: 2",
		"VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: **VERDICT**: CONTEST, **BLOCKERS**: 2",
	} {
		if vr := parseVoteOutput("deputy_a", "Grok", "xai", "0123456789abcdef", badVote); vr.Verdict == "ACCEPT" {
			t.Fatalf("expected fail-closed CONTEST for %q, got %+v", badVote, vr)
		}
	}
	if okVote := parseVoteOutput("deputy_a", "Grok", "xai", "0123456789abcdef", "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: clean"); okVote.Verdict != "ACCEPT" || okVote.Blockers != 0 {
		t.Fatalf("expected valid ACCEPT vote, got %+v", okVote)
	}
	if err := runStreamCLIOnce(context.Background(), "gemini", seatExecSpec{Permission: "read_only"}, func(string, bool) {}); err == nil || !strings.Contains(err.Error(), "lacks a verified read-only") {
		t.Fatalf("expected unverified gemini CLI to be refused in read_only mode, got %v", err)
	}

	// Oversized single turn with HTML "&" characters (>12 MiB if escaped) must persist cleanly (Codex H-10)
	hugeAmp := strings.Repeat("&", 1638400)
	origSeats := []threadSeatTurn{
		{Role: "lead", Status: "done", Output: hugeAmp, Reasoning: hugeAmp},
		{Role: "deputy_a", Status: "done", Output: hugeAmp, Reasoning: hugeAmp},
		{Role: "deputy_b", Status: "done", Output: hugeAmp, Reasoning: hugeAmp},
		{Role: "blade", Status: "done", Output: hugeAmp, Reasoning: hugeAmp},
	}
	app.studio.upsertTurnWithWorktree("th-hugeturn01", "quad", ws, threadTurn{
		ID: "turn-huge", RunID: "run-huge", Prompt: "huge", Synthesis: strings.Repeat("&", 512<<10),
		Seats: origSeats,
	})
	if len(origSeats[0].Output) != len(hugeAmp) {
		t.Fatalf("saveThreadsLocked must not mutate caller Seats slice in-place: got %d want %d", len(origSeats[0].Output), len(hugeAmp))
	}
	reloaded := newStudioState("", sd)
	if reloaded.getThread("th-hugeturn01") == nil {
		t.Fatal("expected oversized &-heavy turn state to cap cleanly and remain readable on restart")
	}

	// Consolidate duplicate roles before cross-exam (Codex H-03)
	cons := consolidateSeatsByRole([]threadSeatTurn{
		{Role: "lead", Status: "done", Output: "L1"},
		{Role: "deputy_a", Status: "done", Output: "A1"},
		{Role: "deputy_a", Status: "done", Output: "A2"},
	})
	if len(cons) != 2 || !strings.Contains(cons[1].Output, "A1") || !strings.Contains(cons[1].Output, "A2") {
		t.Fatalf("expected consolidateSeatsByRole to merge same-role peer batches: %+v", cons)
	}

	// Handoff endpoint must honor seat busy lock with 409 Conflict (Codex M-05)
	if !app.studio.tryAcquireSeatRun(tid, "deputy_b", "active-owner") {
		t.Fatal("failed to acquire deputy_b")
	}
	defer app.studio.releaseSeatRun(tid, "deputy_b", "active-owner")
	hBody, _ := json.Marshal(map[string]string{
		"thread_id": tid, "from_role": "lead", "to_role": "deputy_b",
		"to_route": "sim:offline", "content": "check this",
	})
	hReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/handoff", bytes.NewReader(hBody))
	signTestRequest(app, hReq)
	hRec := httptest.NewRecorder()
	app.handler().ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusConflict {
		t.Fatalf("expected handoff to busy seat to return 409, got %d %s", hRec.Code, hRec.Body.String())
	}

	// M-06 worktree binding mismatch & nonexistent worktree refusal
	wsOther := t.TempDir()
	if _, code, werr := app.studio.resolveRequestWorktree(wsOther, "th-hugeturn01", true); werr == nil || code != http.StatusConflict {
		t.Fatalf("expected 409 worktree mismatch for thread bound to ws, got code=%d err=%v", code, werr)
	}
	if _, code, werr := app.studio.resolveRequestWorktree(filepath.Join(ws, "nonexistent-sub"), "", true); werr == nil || code != http.StatusBadRequest {
		t.Fatalf("expected 400 on nonexistent explicit worktree, got code=%d err=%v", code, werr)
	}

	// M-13 truncation finish_reason & malformed SSE JSON frame refusal
	for _, badSSE := range []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"half\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\ndata: {corrupt\n\ndata: [DONE]\n\n",
	} {
		if _, err := parseOpenAISSEStreamWithTools(strings.NewReader(badSSE), "TestProv", func(string, bool) {}); err == nil {
			t.Fatalf("expected error on truncated/corrupt SSE %q", badSSE)
		}
	}

	// F-02 setSynthesis invalidates prior votes & evasion blocks Converged=true
	convTID := "th-f02check"
	app.studio.upsertTurnWithWorktree(convTID, "trio", ws, threadTurn{
		ID: "turn-c1", RunID: "run-c1", Prompt: "test",
		Seats: []threadSeatTurn{
			{Role: "lead", Provider: "google", Status: "done", Output: "L"},
			{Role: "deputy_a", Provider: "xai", Status: "done", Output: "A"},
		},
	})
	app.studio.setSynthesis(convTID, "run-c1", "First clean synthesis")
	shaFirst := app.studio.getThread(convTID).Turns[0].SynthesisSHA16
	freezeEmptyMatrix(t, app.studio.stateDir, "run-c1", app.studio.getThread(convTID).Turns[0].WholeFileSHA256, voteBallotSHA16([]seatVoteRecord{{Role: "lead", Provider: "google", AuthorAdopt: true, Verdict: "ACCEPT", Blockers: 0, SHA25616: shaFirst}, {Role: "deputy_a", Provider: "xai", Verdict: "ACCEPT", Blockers: 0, SHA25616: shaFirst}}), reviewBaseFor(app.studio.getThread(convTID).Turns[0]))
	app.studio.setVotes(convTID, "run-c1", []seatVoteRecord{
		{Role: "lead", Provider: "google", AuthorAdopt: true, Verdict: "ACCEPT", Blockers: 0, SHA25616: shaFirst},
		{Role: "deputy_a", Provider: "xai", Verdict: "ACCEPT", Blockers: 0, SHA25616: shaFirst},
	})
	if !app.studio.getThread(convTID).Turns[0].Converged {
		t.Fatal("expected clean unanimous synthesis to mark Converged=true")
	}
	app.studio.setSynthesis(convTID, "run-c1", "Second synthesis invalidates old votes")
	if app.studio.getThread(convTID).Turns[0].Converged || len(app.studio.getThread(convTID).Turns[0].Votes) != 0 {
		t.Fatal("expected setSynthesis to clear old votes and reset Converged=false")
	}
	app.studio.setSynthesis(convTID, "run-c1", "此处仍存保留意见")
	shaEvade := app.studio.getThread(convTID).Turns[0].SynthesisSHA16
	app.studio.setVotes(convTID, "run-c1", []seatVoteRecord{
		{Role: "lead", Verdict: "ACCEPT", Blockers: 0, SHA25616: shaEvade},
		{Role: "deputy_a", Verdict: "ACCEPT", Blockers: 0, SHA25616: shaEvade},
	})
	if app.studio.getThread(convTID).Turns[0].Converged {
		t.Fatal("expected semantic evasion phrase in synthesis to keep Converged=false")
	}

	// H-08 collectThreadMultiSeatDrafts rejects unknown explicit runID
	if tgt, _ := collectThreadMultiSeatDrafts(app.studio.getThread(convTID), "run-nonexistent"); tgt != nil {
		t.Fatal("expected unknown explicit runID to return nil target")
	}

	// M-06 GET /api/v1/workspace?worktree=/missing returns 404 instead of falling back to default /A
	wsGetReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/workspace?worktree="+filepath.Join(ws, "vanished"), nil)
	signTestRequest(app, wsGetReq)
	wsGetRec := httptest.NewRecorder()
	app.handler().ServeHTTP(wsGetRec, wsGetReq)
	if wsGetRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for vanished explicit worktree query, got %d", wsGetRec.Code)
	}
}

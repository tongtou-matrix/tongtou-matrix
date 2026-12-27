package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const parityID = "th-v090-lead"

func parityApp(t *testing.T, dir string) *webApp {
	t.Helper()
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func parityPost(t *testing.T, a *webApp, path string, in any, code int) string {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/"+path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	signTestRequest(a, req)
	rec := httptest.NewRecorder()
	a.handler().ServeHTTP(rec, req)
	if rec.Code != code {
		t.Fatalf("%s got %d want %d: %s", path, rec.Code, code, rec.Body)
	}
	return rec.Body.String()
}

func paritySwap(t *testing.T, a *webApp, from, to string, code int) string {
	t.Helper()
	return parityPost(t, a, "seat/swap", seatSwapRequest{ThreadID: parityID, Role: "lead", FromRoute: from, ToRoute: to, Permission: "workspace"}, code)
}

func seedParityThread(t *testing.T, a *webApp) {
	t.Helper()
	s := a.studio
	for i := range 4 {
		s.upsertTurn(parityID, "trio", threadTurn{RunID: fmt.Sprintf("run-old-%d", i), Prompt: "task",
			Seats: []threadSeatTurn{{Role: "lead", Route: "cli:agy", Status: "done", Output: "old-transcript"}}})
	}
	if err := s.setSynthesis(parityID, "run-old-3", "sealed conclusion"); err != nil {
		t.Fatal(err)
	}
	s.setCLISession(parityID, "lead", "cli:agy", "workspace", "old-session")
	s.setCLISession(parityID, "deputy_b", "cli:codex", "read_only", "keep-session")
	s.mu.Lock()
	defer s.mu.Unlock()
	th := s.findThreadLocked(parityID)
	lc := newDefaultLifecycle()
	lc.CompactedBrief = "original checkpoint"
	lc.LatestHandoffBrief = "closed brief"
	lc.HandoffTurnIdx = 4
	lc.ActiveStep = 2
	lc.Steps = []taskStepItem{{Index: 1, Status: "done", Title: "phase one"}, {Index: 2, Title: "phase two", Objective: "restore data", Status: "active"}}
	th.Lifecycle = lc
	if err := s.saveThreadsCandidateLocked(s.threads); err != nil {
		t.Fatal(err)
	}
}

func verifyParitySwap(t *testing.T, a *webApp, to, body string, seq uint64) string {
	t.Helper()
	var reply struct {
		State      string           `json:"swap_state"`
		Digest     string           `json:"handoff_sha16"`
		Lifecycle  *threadLifecycle `json:"lifecycle"`
		Permission string           `json:"effective_permission"`
		Warning    string           `json:"warning_zh"`
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		t.Fatal(err)
	}
	th := a.studio.getThread(parityID)
	if th == nil || th.Lifecycle == nil || th.PendingLead == nil || th.PendingLead.Route != to {
		t.Fatalf("lost lead %s", to)
	}
	lc := th.Lifecycle
	_, meta, err := seal.SealBytes([]byte(lc.CompactedBrief), "/tongtou/verdict/swap-"+parityID+".md")
	if err != nil || meta.SHA256_16 != reply.Digest || meta.SHA256_16 != lc.CompactedSHA16 || th.PendingSwapSHA16["lead"] != reply.Digest {
		t.Fatalf("invalid handoff seal %v %s", err, body)
	}
	if reply.State != "cross_vendor_handoff" || reply.Lifecycle == nil || reply.Lifecycle.CompactedBrief != lc.CompactedBrief || th.PendingSwapBriefs["lead"] != lc.CompactedBrief {
		t.Fatalf("swap response diverged from disk: %s", body)
	}
	for _, part := range []string{"original checkpoint", "closed brief", "phase one", "phase two", "restore data", "ActiveStep: 2", "sealed conclusion"} {
		if strings.Count(lc.CompactedBrief, part) != 1 {
			t.Fatalf("lost or duplicated %q in %q", part, lc.CompactedBrief)
		}
	}
	if th.ClearSeq["lead"] != seq || a.studio.seatClearSeq(parityID, "lead") != seq || th.ClearedTurnIdx["lead"] != 4 || !slices.Equal(th.ResetMarkers["lead"], []int{4}) {
		t.Fatalf("invalid epoch/marker %v %v %v", th.ClearSeq, th.ClearedTurnIdx, th.ResetMarkers)
	}
	if len(th.CLISessions) != 1 || a.studio.getCLISession(parityID, "deputy_b", "cli:codex", "read_only") != "keep-session" {
		t.Fatalf("session isolation %v", th.CLISessions)
	}
	if to == "api:deepseek" && (reply.Permission != "read_only" || !strings.Contains(reply.Warning, "纯对话模式")) {
		t.Fatal(body)
	}
	if to == "cli:codex" && (reply.Permission != "workspace" || lc.LeadWindow != 256000) {
		t.Fatal(body)
	}
	return lc.CompactedBrief
}

func TestV090LeadRestartAndDelivery(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	seedParityThread(t, a)
	from := "cli:agy"
	var brief string
	for i, to := range []string{"cli:codex", "api:deepseek"} {
		body := paritySwap(t, a, from, to, 200)
		if a.studio.threadClearSeq[parityID]["lead"] != uint64(i+1) {
			t.Fatal("epoch cache not published")
		}
		a = parityApp(t, dir)
		next := verifyParitySwap(t, a, to, body, uint64(i+1))
		if i > 0 && next != brief {
			t.Fatal("immediate swap nested the checkpoint")
		}
		brief, from = next, to
	}
	in := streamRequest{ThreadID: parityID, Prompt: "continue", Seats: []streamSeatReq{{Role: "lead", Route: from}}}
	for _, fail := range []bool{true, false} {
		if !fail {
			in.CommandID = "explicit-new-turn"
		}
		a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
			if len(spec.History) != 0 || strings.Contains(spec.Prompt, "old-transcript") || strings.Count(spec.Prompt, brief) != 1 || !strings.HasSuffix(spec.Prompt, "continue") {
				t.Errorf("unexpected retry prompt/history %q %v", spec.Prompt, spec.History)
			}
			if fail {
				return errors.New("unavailable")
			}
			emit("done", false)
			return nil
		}
		parityPost(t, a, "stream", in, 200)
		a = parityApp(t, dir)
		th := a.studio.getThread(parityID)
		if (th.PendingSwapBriefs["lead"] != "") != fail || (th.PendingSwapSHA16["lead"] != "") != fail || th.Lifecycle.CompactedBrief != brief {
			t.Fatal("handoff must survive failure and be acknowledged with a successful reply")
		}
	}
}

func TestV090SwapRollbackClearAndBusy(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	seedParityThread(t, a)
	s := a.studio
	s.markThreadRun(parityID, 1)
	paritySwap(t, a, "cli:agy", "cli:codex", 409)
	s.markThreadRun(parityID, -1)
	if !s.tryAcquireSeatRun(parityID, "deputy_b", "busy") {
		t.Fatal("seat lock")
	}
	paritySwap(t, a, "cli:agy", "cli:codex", 409)
	s.releaseSeatRun(parityID, "deputy_b", "busy")
	s.stateDir = filepath.Join(dir, "missing")
	paritySwap(t, a, "cli:agy", "cli:codex", 500)
	s.stateDir = dir
	for _, st := range []*studioState{s, newStudioState("", dir)} {
		th := st.getThread(parityID)
		if th.Lifecycle.CompactedBrief != "original checkpoint" || len(th.CLISessions) != 2 || st.seatClearSeq(parityID, "lead") != 0 || len(th.PendingSwapBriefs) != 0 || len(th.Turns[3].Envelopes) != 0 {
			t.Fatal("failed transaction leaked")
		}
	}
	paritySwap(t, a, "cli:agy", "cli:codex", 200)
	paritySwap(t, a, "cli:codex", "api:openai", 200)
	if s.seatClearSeq(parityID, "lead") != 1 {
		t.Fatal("same vendor advanced epoch")
	}
	if _, _, err := s.tryClearSeatContext(parityID, "lead"); err != nil {
		t.Fatal(err)
	}
	a = parityApp(t, dir)
	if a.studio.consumeSwapBrief(parityID, "lead") != "" {
		t.Fatal("manual clear left pending brief")
	}
	body := paritySwap(t, a, "api:openai", "local:ollama", 200)
	if strings.Contains(a.studio.consumeSwapBrief(parityID, "lead"), "sealed conclusion") || !strings.Contains(body, "纯对话模式") {
		t.Fatal("manual clear resurrected old conclusion or wrong permission")
	}
}

func TestV090Converge(t *testing.T) {
	for _, route := range []string{"cli:codex", "cli:grok", "cli:claude", "cli:agy", "api:deepseek", "api:qwen", "api:kimi", "api:gemini"} {
		t.Run(route, func(t *testing.T) {
			a := parityApp(t, testStateDir(t))
			a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
				if spec.Role == "lead" && spec.Route != route {
					t.Errorf("unexpected lead %s", spec.Route)
				}
				if spec.Permission != "read_only" {
					t.Error("read-only request escalated")
				}
				switch {
				case strings.Contains(spec.System, "Cast an explicit"):
					emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified"), false)
				case strings.Contains(spec.System, "Consensus Verdict"):
					emit("approved by "+route, false)
				case strings.Contains(spec.System, "cross-examination"):
					emit("review by "+spec.Role, false)
				default:
					emit("draft by "+spec.Role, false)
				}
				return nil
			}
			in := streamRequest{ThreadID: parityID, Prompt: "verify", Mode: "trio", Pipeline: "converge", Permission: "read_only",
				Seats: []streamSeatReq{{Role: "lead", Route: route}, {Role: "deputy_a", Route: "api:glm"}, {Role: "deputy_b", Route: "api:minimax"}}}
			body := parityPost(t, a, "stream", in, 200)
			for _, phase := range []string{"draft", "cross_exam", "verdict", "vote"} {
				if !strings.Contains(body, `"phase":"`+phase+`"`) {
					t.Fatalf("missing %s: %s", phase, body)
				}
			}
			th := a.studio.getThread(parityID)
			turn := th.Turns[0]
			if len(turn.Critiques) != 3 || turn.Synthesis != "approved by "+route || len(turn.Votes) != 3 || !turn.Converged || !verifyTurnVotesAndSynthesis(turn, a.studio.stateDir) || th.Lifecycle.SlicesClosed != 1 {
				t.Fatal(body)
			}
		})
	}
}

func TestV090UnverifiedReadOnly(t *testing.T) {
	for _, cli := range []string{"gemini", "qwen", "kimi"} {
		a := parityApp(t, testStateDir(t))
		route := "cli:" + cli
		seats := []threadSeatTurn{{Role: "lead", Route: route, Status: "done", Output: "draft"}, {Role: "deputy_a", Route: "sim:offline", Status: "done", Output: "draft2"}}
		a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "run-refusal", Prompt: "review", Seats: seats})
		a.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
			if spec.Role == "lead" {
				if spec.Permission != "read_only" {
					return errors.New("unexpected escalation")
				}
				return runStreamCLIOnce(ctx, cli, spec, emit)
			}
			emit("critic", false)
			return nil
		}
		rec := httptest.NewRecorder()
		ok, err := a.runCrossExamAndVerdict(context.Background(), &sseWriter{w: rec, flush: rec}, parityID, "run-refusal", "zh-CN", "", seats, nil)
		if ok || err != nil || !strings.Contains(rec.Body.String(), noSandboxCode) || strings.Contains(rec.Body.String(), `"phase":"verdict"`) {
			t.Fatalf("%s %v %s", cli, err, rec.Body)
		}
		events, err := a.state.audit.ListEvents("run-refusal", 10)
		if err != nil || len(events) != 1 || !strings.Contains(events[0].PayloadSummaryJSON, noSandboxCode) {
			t.Fatalf("missing audit %v %v", events, err)
		}
	}
}

func parityPlan(cli string) trioPlan {
	return trioPlan{Session: "tt-v090", Backend: "tmux", Worktree: "/demo", Panes: []trioPanePlan{
		{Role: "lead", CLI: cli}, {Role: "deputy_a", CLI: "grok"}, {Role: "deputy_b", CLI: "codex"},
	}}
}

func TestV090TrioNonAGYLaunch(t *testing.T) {
	const task = "review 'quoted' $(echo value)\n第二行"
	for _, cli := range []string{"codex", "grok", "claude", "gemini", "qwen", "kimi"} {
		plan := parityPlan(cli)
		cmd, delayed := tmuxTrioLeadCommand(plan, nil, false, false, task)
		args, pending := prepareTrioLead(plan, nil, false, false, task)
		brief := buildTrioLeadBriefWithPrompt(plan, nil, task)
		if !strings.Contains(brief, task) || !strings.Contains(brief, "lead="+cli) || !strings.Contains(brief, "deputy_a=grok") {
			t.Fatal(brief)
		}
		if delayed != pending || !strings.Contains(cmd, "TONGTOU_SEAT='lead'") {
			t.Fatal(cmd)
		}
		base, _ := trioSeatDefaultArgs(cli)
		if cli == "gemini" || cli == "qwen" || cli == "kimi" {
			if pending != brief || !slices.Equal(args, base) || !slices.Equal(trioSeatContinueArgs(cli), base) || strings.Contains(cmd, "$(echo") {
				t.Fatal(cli, cmd, pending)
			}
		} else if pending != "" || !slices.Contains(args, brief) || !strings.Contains(cmd, shellSingleQuote(brief)) {
			t.Fatal(cli, cmd)
		}
		if args, pending := prepareTrioLead(plan, nil, false, false, ""); pending != "" || !slices.Equal(args, base) {
			t.Fatal("blank launch", cli)
		}
		if _, p := prepareTrioLead(plan, nil, false, true, task); p != brief {
			t.Fatal("continue lost task", cli)
		}
	}
	for _, role := range []string{"lead", "deputy_a", "deputy_b"} {
		_, cmd, _, err := trioSeatCommand("claude", "tt-v090", role)
		if err != nil || strings.Count(cmd, "--autocompact auto") != 1 {
			t.Fatal(role, cmd, err)
		}
	}
}

func TestV090Probe(t *testing.T) {
	for _, screen := range []string{"› Ask Qwen...\nqwen3-coder-plus | 90% context left", "❯ Ask Kimi…\nkimi-k2.5 · ctx 8k", "❯ Ask Kimi\nmoonshot"} {
		if end, _, ok := findVerifiedInputBottom(strings.Split(screen, "\n")); !ok || end != 1 {
			t.Error("footer", screen, end)
		}
		if status, detail := classifyPaneScreen(screen); status != seatStatusReadyIdle {
			t.Error(screen, status, detail)
		}
	}
	for _, draft := range []string{"› Ask Qwen about this fix\nqwen3", "❯ Ask Kimi\nmoonshot should be tested"} {
		if status, _ := classifyPaneScreen(draft); status == seatStatusReadyIdle {
			t.Error("draft marked idle", draft)
		}
	}
	for _, args := range []string{"python3 -m kimi_cli", "uv run kimi-cli", "node /opt/@moonshot/cli/index.js", "python3 /usr/local/bin/kimi"} {
		if !processMatchesCLI(strings.Fields(args)[0], args, "kimi") {
			t.Error(args)
		}
	}
	if processMatchesCLI("python3", "python3 notes.py kimi", "kimi") {
		t.Error("matched unrelated script")
	}
}

func TestV090ColdResumeAndControlledSend(t *testing.T) {
	dir := testStateDir(t)
	plan := parityPlan("kimi")
	t.Setenv("TONGTOU_BUS_SESSION", "")
	t.Setenv("TONGTOU_SEAT", "")
	if err := saveTrioManifestWithState(dir, plan, map[string]string{"lead": "%3"}); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	msg := trioLeadBriefReference(filepath.Join(home, ".tongtou", "trio", "tt-v090-lead.md"))
	if sanitizeDispatchMessage(msg) != msg || !strings.Contains(msg, "tt-v090-lead.md") {
		t.Fatal(msg)
	}
	draft := "Ask Kimi…"
	enters := 0
	runner := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			return "%3|1234|kimi|tt-v090|lead|/demo|120", nil
		case "capture-pane":
			return "❯ " + draft + "\nkimi-k2", nil
		case "send-keys":
			if args[len(args)-1] == "Enter" {
				enters++
			} else {
				draft = args[len(args)-1]
			}
		}
		return "", nil
	}
	procs := mockFGProcList(procEntry{PID: 1234, Stat: "S+", Comm: "kimi", Args: "kimi"})
	err = runTrioControlledSendWithDeps(dir, plan.Session, "lead", msg, false, runner, procs)
	if err == nil || !strings.Contains(err.Error(), "ERR_CALLER_SEAT_UNKNOWN") || enters != 0 {
		t.Fatal(err, enters)
	}
	err = sendTrioDispatch(dir, plan.Session, "lead", msg, false, trioSendDeps{runner: runner, lister: procs}, callerLauncher, nil)
	if err != nil || enters != 1 || draft != msg {
		t.Fatal(err, enters, draft)
	}
	if got := reportColdResume(plan, dir, plan.Panes[0], true, "new task"); !strings.Contains(got, "tt-v090-lead.md") || !strings.HasSuffix(got, "new task") {
		t.Fatal(got)
	}
}

func TestV090LongDraftAndHandoffAfterDeputy(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	paritySwap(t, a, "cli:agy", "cli:codex", 404)
	s := a.studio
	out := "opening " + strings.Repeat("中文", 20000) + " final decision"
	s.upsertTurn(parityID, "trio", threadTurn{RunID: "run-long", Prompt: "write plan", Seats: []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Status: "done", Output: out},
	}})
	deputy := threadTurn{RunID: "run-comment", Prompt: "review only", Seats: []threadSeatTurn{
		{Role: "deputy_a", Route: "cli:grok", Status: "done", Output: "looks good"},
	}}
	s.upsertTurn(parityID, "trio", deputy)
	paritySwap(t, a, "cli:agy", "api:deepseek", 200)
	th := s.getThread(parityID)
	brief := th.Lifecycle.CompactedBrief
	if !strings.Contains(brief, "write plan") || strings.Contains(brief, "review only") || !strings.Contains(brief, "opening") ||
		!strings.Contains(brief, "final decision") || !strings.Contains(brief, digestHex([]byte(out))) || len(brief) > 70<<10 || th.Turns[0].Seats[0].Output != out {
		t.Fatal("large draft lost its task, boundaries, fingerprint or original")
	}
	deputy.RunID = "run-comment-2"
	s.upsertTurn(parityID, "trio", deputy)
	a = parityApp(t, dir)
	calls := 0
	a.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
		calls++
		if strings.Count(spec.Prompt, brief) != 1 {
			t.Error("pending checkpoint missing in direct handoff")
		}
		emit("received", false)
		return nil
	}
	parityPost(t, a, "handoff", map[string]string{"thread_id": parityID, "from_role": "deputy_a", "to_role": "lead", "to_route": "api:deepseek", "content": "proceed"}, 200)
	if calls != 1 || a.studio.getThread(parityID).PendingSwapBriefs["lead"] != "" {
		t.Fatal("handoff not acknowledged")
	}
}

func TestV090PlanOnlyAndClear(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.initThreadSteps(parityID, "", "plan", parseDecomposedSteps("1. prepare\n2. deliver", "plan"))
	paritySwap(t, a, "cli:agy", "cli:claude", 200)
	a.studio.initThreadSteps(parityID, "", "plan", parseDecomposedSteps("1. revised\n2. deliver", "plan"))
	paritySwap(t, a, "cli:claude", "sub:glm-coding", 200)
	th := a.studio.getThread(parityID)
	if !strings.Contains(th.Lifecycle.CompactedBrief, "revised") || strings.Count(th.Lifecycle.CompactedBrief, "ActiveStep:") != 1 || th.ClearSeq["lead"] != 2 {
		t.Fatal("stale plan", th.Lifecycle.CompactedBrief)
	}
	if _, _, err := a.studio.tryClearSeatContext(parityID, "lead"); err != nil {
		t.Fatal(err)
	}
	th = parityApp(t, dir).studio.getThread(parityID)
	if th.PendingLead == nil || th.PendingLead.Route != "sub:glm-coding" || th.Lifecycle.CompactedBrief != "" || len(th.PendingSwapBriefs) > 0 {
		t.Fatal("clear should preserve route only")
	}
}

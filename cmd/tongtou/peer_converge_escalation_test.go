package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNaturalLeadConvergeEscalationViaPeerCLI(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	meshHandlerTransport(t, http.HandlerFunc(app.servePeerDispatch))
	app.listenAddr = "127.0.0.1:0"
	if _, err := app.studio.setWorkspace(t.TempDir()); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TONGTOU_PEER_URL", "")
	t.Setenv("TONGTOU_PEER_CAP", "")
	t.Setenv("TONGTOU_PEER_STATE_DIR", dir)
	t.Setenv("TONGTOU_PEER_SESSION", "th-natconv01")

	var sawCrossExam, sawVerdict, sawVote atomic.Bool
	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		switch {
		case spec.Role == "lead" && hasPeerBridgeEnv(spec.ExtraEnv):
			for _, kv := range spec.ExtraEnv {
				if v, ok := strings.CutPrefix(kv, "TONGTOU_PEER_URL="); ok {
					_ = os.Setenv("TONGTOU_PEER_URL", v)
				} else if v, ok := strings.CutPrefix(kv, "TONGTOU_PEER_CAP="); ok {
					_ = os.Setenv("TONGTOU_PEER_CAP", v)
				}
			}
			if perr := runPeerCLI([]string{"--converge", "审查本仓库架构边界与安全隔离"}); perr != nil {
				return perr
			}
			emit("主写席已完成首轮独立方案与汇总。", false)
		case strings.Contains(spec.Prompt, "第二阶") || strings.Contains(spec.Prompt, "Phase 2"):
			sawCrossExam.Store(true)
			emit("已交叉核对全部席位草案，补充并发边界检查建议。", false)
		case strings.Contains(spec.Prompt, "第三阶") || strings.Contains(spec.Prompt, "Phase 3"):
			sawVerdict.Store(true)
			emit("## 三席一致综合定盘\n1. 严格维持 12 模块公开边界与单写手锁。\n2. 全部跨席通道走本地回环校验与零泄露脱敏。", false)
		case strings.Contains(spec.Prompt, "第四阶") || strings.Contains(spec.Prompt, "Phase 4"):
			sawVote.Store(true)
			emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: 口径 A 哈希一致，无阻塞项。"), false)
		default:
			emit("独立盲审草案（"+spec.Role+"）：边界清晰，建议补齐竞态验证。", false)
		}
		return nil
	}

	// Normal pipeline="blind" request (NO manual 5-Step UI switch!) with Lead + 2 idle peers.
	tid := "th-natconv01"
	body := `{
		"thread_id":"` + tid + `",
		"prompt":"请牵头三席对当前架构与安全边界做正式独立盲审并定盘",
		"mode":"trio",
		"pipeline":"blind",
		"permission":"workspace",
		"locale":"zh-CN",
		"seats":[{"role":"lead","route":"cli:agy","model":"gemini-4-neon"}],
		"configured_roles":["lead","deputy_a","deputy_b"],"peer_seats":[
			{"role":"deputy_a","route":"cli:grok","model":"grok-4.7"},
			{"role":"deputy_b","route":"cli:codex","model":"gpt-6.3-astra"}
		]
	}`
	rec := httptest.NewRecorder()
	app.serveStream(rec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(body)))
	sseOut := rec.Body.String()

	if !strings.Contains(sseOut, "已自动升档至五步交叉盲审定盘") {
		t.Fatalf("expected live convergence escalation trace on Lead SSE, got:\n%s", sseOut)
	}
	if !sawCrossExam.Load() || !sawVerdict.Load() || !sawVote.Load() {
		t.Fatalf("expected full 5-step convergence stages (crossExam=%v verdict=%v vote=%v)", sawCrossExam.Load(), sawVerdict.Load(), sawVote.Load())
	}
	if !strings.Contains(sseOut, `"complete":true`) {
		t.Fatalf("expected complete=true in done SSE event, got:\n%s", sseOut)
	}

	reloaded, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	th := reloaded.studio.getThread(tid)
	if th == nil || len(th.Turns) != 1 {
		t.Fatalf("expected persisted thread with 1 turn, got %+v", th)
	}
	turn := th.Turns[0]
	if turn.Pipeline != "converge" || !turn.Converged {
		t.Fatalf("expected escalated converged turn, got pipeline=%q converged=%v", turn.Pipeline, turn.Converged)
	}
	if len(turn.SynthesisSHA16) != 16 || strings.TrimSpace(turn.Synthesis) == "" {
		t.Fatalf("expected non-empty synthesis with 16-char Caliber-A sha256_16, got sha=%q synth=%q", turn.SynthesisSHA16, turn.Synthesis)
	}
	if len(turn.Votes) != 3 {
		t.Fatalf("expected 3 unanimous seat votes, got %+v", turn.Votes)
	}
	for _, v := range turn.Votes {
		if v.Verdict != "ACCEPT" || v.Blockers != 0 || v.SHA25616 != turn.SynthesisSHA16 {
			t.Fatalf("expected ACCEPT blockers=0 matching sha16 %q, got %+v", turn.SynthesisSHA16, v)
		}
	}
	if th.Lifecycle == nil || th.Lifecycle.SlicesClosed != 1 {
		t.Fatalf("expected SlicesClosed=1 after natural escalation sign-off, got %+v", th.Lifecycle)
	}
}

func TestNaturalLeadConvergeEscalationViaNativeToolEN(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"

	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		switch {
		case spec.Role == "lead" && spec.PeerTool != nil:
			if _, perr := spec.PeerTool(ctx, "all", "Blind architectural review", true); perr != nil {
				return perr
			}
			emit("Lead Round-1 synthesis ready.", false)
		case strings.Contains(spec.Prompt, "Phase 2"):
			emit("Cross-exam completed; checked concurrency boundaries.", false)
		case strings.Contains(spec.Prompt, "Phase 3"):
			emit("## Consensus Plan\n1. Enforce strict loopback boundaries.\n2. Keep 12-module isolation green.", false)
		case strings.Contains(spec.Prompt, "Phase 4"):
			emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: Verified matching sha256_16."), false)
		default:
			emit("Independent draft from "+spec.Role, false)
		}
		return nil
	}

	tid := "th-natconv-en01"
	body := `{
		"thread_id":"` + tid + `",
		"prompt":"Run a formal 3-seat blind review and converge on the plan",
		"mode":"trio",
		"pipeline":"blind",
		"locale":"en",
		"seats":[{"role":"lead","route":"api:deepseek"}],
		"configured_roles":["lead","deputy_a","deputy_b"],"peer_seats":[
			{"role":"deputy_a","route":"api:glm","model":"glm-5"},
			{"role":"deputy_b","route":"api:minimax","model":"MiniMax-M4"}
		]
	}`
	rec := httptest.NewRecorder()
	app.serveStream(rec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(body)))
	if !strings.Contains(rec.Body.String(), "Escalated to 5-step cross-exam convergence") {
		t.Fatalf("expected EN escalation trace on Lead SSE, got:\n%s", rec.Body.String())
	}
	th := app.studio.getThread(tid)
	if th == nil || len(th.Turns) != 1 || !th.Turns[0].Converged || th.Lifecycle == nil || th.Lifecycle.SlicesClosed != 1 {
		t.Fatalf("expected converged turn with SlicesClosed=1, got %+v", th)
	}
}

func TestNaturalPeerConsultationWithoutConvergeStaysSingleRound(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"

	var sawCrossExam atomic.Bool
	app.execSeatHook = func(ctx context.Context, spec seatExecSpec, emit deltaFunc) error {
		switch {
		case spec.Role == "lead" && spec.PeerTool != nil:
			if _, perr := spec.PeerTool(ctx, "all", "Quick greeting check", false); perr != nil {
				return perr
			}
			emit("Teammates checked in and are ready.", false)
		case strings.Contains(spec.Prompt, "Phase 2"):
			sawCrossExam.Store(true)
			emit("unexpected cross exam", false)
		default:
			emit("Hello from "+spec.Role, false)
		}
		return nil
	}

	tid := "th-quickpeer01"
	body := `{
		"thread_id":"` + tid + `",
		"prompt":"Say hi to teammates",
		"mode":"trio",
		"pipeline":"blind",
		"locale":"en",
		"seats":[{"role":"lead","route":"api:deepseek"}],
		"configured_roles":["lead","deputy_a","deputy_b"],"peer_seats":[
			{"role":"deputy_a","route":"api:glm","model":"glm-5"},
			{"role":"deputy_b","route":"api:minimax","model":"MiniMax-M4"}
		]
	}`
	rec := httptest.NewRecorder()
	app.serveStream(rec, httptest.NewRequest(http.MethodPost, "/api/v1/stream", bytes.NewBufferString(body)))
	if sawCrossExam.Load() {
		t.Fatal("quick peer consultation (converge=false) must NOT escalate into cross-exam")
	}
	th := app.studio.getThread(tid)
	if th == nil || len(th.Turns) != 1 || th.Turns[0].Converged || th.Turns[0].Pipeline != "blind" {
		t.Fatalf("expected single-round blind turn without convergence, got %+v", th)
	}
	if th.Lifecycle != nil && th.Lifecycle.SlicesClosed != 0 {
		t.Fatalf("expected SlicesClosed=0 for quick consultation, got %+v", th.Lifecycle)
	}
}

func TestPeerCLIParseAndNativeToolSchemaConverge(t *testing.T) {
	to, task, conv, err := parsePeerCLIArgs([]string{"--to", "all", "--converge", "blind review brief"})
	if err != nil || to != "all" || task != "blind review brief" || !conv {
		t.Fatalf("unexpected parse result: to=%q task=%q conv=%v err=%v", to, task, conv, err)
	}
	to2, task2, conv2, err2 := parsePeerCLIArgs([]string{"trailing flag brief", "--converge"})
	if err2 != nil || to2 != "all" || task2 != "trailing flag brief" || !conv2 {
		t.Fatalf("trailing --converge failed: to=%q task=%q conv=%v err=%v", to2, task2, conv2, err2)
	}
	if _, _, _, err := parsePeerCLIArgs([]string{"--converge"}); err == nil {
		t.Fatal("expected error when prompt text is missing")
	}
	if !isPurePeerCommand(`'/usr/local/bin/tongtou' peer --converge 'formal architecture review'`) {
		t.Fatal("expected pure peer --converge command to pass isPurePeerCommand")
	}
	raw, _ := json.Marshal(peerToolSchemaDefinition())
	if !strings.Contains(string(raw), `"converge":{"description":`) && !strings.Contains(string(raw), `"converge":{`) {
		t.Fatalf("expected converge boolean property in tongtou_peer schema, got %s", raw)
	}
}

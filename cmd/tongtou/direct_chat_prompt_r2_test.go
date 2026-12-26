package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func p3Inputs(in streamRequest, tid string, bridge *peerBridgeSession, byRoute map[string]studioModel) streamInputs {
	return streamInputs{
		threadID: tid, permission: in.Permission, mode: in.Mode, locale: in.Locale,
		prompt: in.Prompt, models: byRoute, bridge: bridge,
	}
}

func openP3Bridge(t *testing.T, app *webApp, byRoute map[string]studioModel, in streamRequest, ownsWrite bool) *peerBridgeSession {
	t.Helper()
	rec := httptest.NewRecorder()
	sess := app.maybeOpenLeadPeerBridge(context.Background(), &sseWriter{w: rec, flush: rec}, "th-p3", "run-p3", in.Locale, "", in, byRoute, nil)
	if sess != nil {
		t.Cleanup(func() { app.closeLeadPeerBridge(sess) })
		sess.callerOwnsWriteLock = ownsWrite
	}
	return sess
}

func bindFresh(t *testing.T, app *webApp, spec *seatExecSpec) {
	t.Helper()
	spec.OnSession = nil
	spec.replayRules = false
	app.studio.bindMeshSession(spec)
	if spec.OnSession == nil {
		t.Fatal("bindMeshSession did not install OnSession")
	}
}

func rememberSession(t *testing.T, spec *seatExecSpec, id string) {
	t.Helper()
	if spec.SessionID != "" {
		t.Fatalf("cold bind reused %q", spec.SessionID)
	}
	spec.OnSession(id)
}

func succeedBoundTurn(t *testing.T, app *webApp, spec seatExecSpec) {
	t.Helper()
	prev := app.execSeatHook
	app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		emit("confirmed answer", false)
		return nil
	}
	t.Cleanup(func() { app.execSeatHook = prev })
	if err := app.execSeatStream(context.Background(), spec, func(string, bool) {}); err != nil {
		t.Fatal(err)
	}
}

func messageText(msgs []map[string]any) string {
	var b strings.Builder
	for _, msg := range msgs {
		text, _ := msg["content"].(string)
		b.WriteString(text)
		b.WriteString("\n")
	}
	return b.String()
}

func TestDirectToCollabReplaysRoleRulesOnce(t *testing.T) {
	app, byRoute := directChatApp(t)
	const tid = "th-p301-a"
	const sid = "sess-deputy-b1"
	question := "副席先单独问登录，再进入多席"
	coldIn := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: question,
		Seats:     []streamSeatReq{{Role: "deputy_b", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}},
	}
	cold := app.streamSpecs(coldIn, p3Inputs(coldIn, tid, nil, byRoute))[0]
	if !cold.DirectChat {
		t.Fatal("single deputy must be direct chat")
	}
	bindFresh(t, app, &cold)
	rememberSession(t, &cold, sid)
	if app.studio.rulesAlreadyDelivered(tid, sid) {
		t.Fatal("direct turn consumed the collaboration replay")
	}

	child := cold
	child.PeerChild = true
	child.DirectChat = false
	child.SessionID = ""
	bindFresh(t, app, &child)
	child.OnSession("sess-peer-child1")
	if app.studio.rulesAlreadyDelivered(tid, sid) || child.SessionID != "" {
		t.Fatalf("peer child disturbed the root session: id=%q", child.SessionID)
	}

	again := cold
	again.SessionID = ""
	bindFresh(t, app, &again)
	if again.SessionID != sid || again.replayRules || !again.DirectChat {
		t.Fatalf("direct resume changed the session: id=%q replay=%v direct=%v", again.SessionID, again.replayRules, again.DirectChat)
	}
	directResume := buildCLIFullPrompt(again)
	assertUserMessageSeparated(t, directResume, question)
	if strings.Contains(directResume, "未表决") || strings.Contains(directResume, singlePassReviewRuleZH) || !strings.Contains(directResume, "直接、自然地回答") {
		t.Fatalf("direct resume replayed collaboration rules: %q", directResume)
	}

	multi := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: question,
		Seats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}, {Role: "deputy_b", Route: "cli:codex"}},
	}
	var collab seatExecSpec
	for _, spec := range app.streamSpecs(multi, p3Inputs(multi, tid, nil, byRoute)) {
		if spec.Role == "deputy_b" {
			collab = spec
		}
	}
	if collab.Role == "" || collab.DirectChat || collab.MeshLine != "" {
		t.Fatalf("multi-seat deputy is not bridge-less collaboration: %+v", collab)
	}
	bindFresh(t, app, &collab)
	if collab.SessionID != sid || !collab.replayRules {
		t.Fatalf("first collab resume missed the direct session: id=%q replay=%v", collab.SessionID, collab.replayRules)
	}
	full := buildCLIFullPrompt(collab)
	assertUserMessageSeparated(t, full, question)
	for _, want := range []string{"[Read-Only Turn]", "[Role]", "deputy_b", "未表决", "全票", singlePassReviewRuleZH} {
		if !strings.Contains(full, want) {
			t.Fatalf("collab resume missing %q: %q", want, full)
		}
	}
	if strings.Contains(full, directChatWaitLine) || strings.Contains(full, "当前窗格直聊") {
		t.Fatalf("bridge-less collab resume grew a mesh or stayed direct: %q", full)
	}
	held := collab
	held.SessionID = ""
	bindFresh(t, app, &held)
	if held.SessionID != sid || !held.replayRules {
		t.Fatalf("replay consumed before a successful collab turn: id=%q replay=%v", held.SessionID, held.replayRules)
	}
	succeedBoundTurn(t, app, held)

	next := collab
	next.SessionID = ""
	bindFresh(t, app, &next)
	if next.SessionID != sid || next.replayRules {
		t.Fatalf("same-mode collab replayed rules: id=%q replay=%v", next.SessionID, next.replayRules)
	}
	if warm := buildCLIFullPrompt(next); warm != "[Read-Only Turn]\n[User Message]\n"+question {
		t.Fatalf("same-mode resume = %q", warm)
	}
}

func TestLeadDirectToDispatchReplaysRulesOnce(t *testing.T) {
	app, byRoute := directChatApp(t)
	const tid = "th-p301-b"
	const sid = "sess-lead-b1"
	question := "what model is answering this turn"
	alone := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "en", Prompt: question,
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
	}
	spec := app.streamSpecs(alone, p3Inputs(alone, tid, nil, byRoute))[0]
	if !spec.DirectChat || spec.Permission != "workspace" {
		t.Fatalf("idle lead is not writable direct chat: %+v", spec)
	}
	bindFresh(t, app, &spec)
	rememberSession(t, &spec, sid)

	withPeer := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "en", Prompt: question,
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}},
	}
	sess := openP3Bridge(t, app, byRoute, withPeer, true)
	if sess == nil {
		t.Fatal("dispatchable lead bridge missing")
	}
	next := app.streamSpecs(withPeer, p3Inputs(withPeer, tid, sess, byRoute))[0]
	if next.DirectChat {
		t.Fatal("dispatchable lead became direct chat")
	}
	sess.augmentLeadSpec(app.listenAddr, &next)
	if next.Permission != "workspace" || !strings.Contains(next.MeshLine, directChatWaitLine) || !strings.Contains(next.MeshLine, " peer ") {
		t.Fatalf("dispatch mesh missing: perm=%q mesh=%q", next.Permission, next.MeshLine)
	}
	bindFresh(t, app, &next)
	if next.SessionID != sid || !next.replayRules {
		t.Fatalf("lead collab resume: id=%q replay=%v", next.SessionID, next.replayRules)
	}
	full := buildCLIFullPrompt(next)
	assertUserMessageSeparated(t, full, question)
	for _, want := range []string{"[Workspace Writable]", "[Role]", "lead", "Unvoted", "unanimous", next.MeshLine} {
		if !strings.Contains(full, want) {
			t.Fatalf("missing %q in %q", want, full)
		}
	}
	held := next
	held.SessionID = ""
	bindFresh(t, app, &held)
	if !held.replayRules {
		t.Fatal("lead replay consumed before a successful dispatch turn")
	}
	succeedBoundTurn(t, app, held)
	third := next
	third.SessionID = ""
	bindFresh(t, app, &third)
	if third.replayRules || third.SessionID != sid {
		t.Fatalf("same-mode lead replay: id=%q replay=%v", third.SessionID, third.replayRules)
	}
	warm := buildCLIFullPrompt(third)
	if want := "[Workspace Writable]\n" + third.MeshLine + "\n[User Message]\n" + question; warm != want || strings.Contains(warm, "Unvoted") {
		t.Fatalf("same-mode lead resume = %q", warm)
	}
}

func TestWorkspaceCollabPromotesDirectReadOnlySession(t *testing.T) {
	app, byRoute := directChatApp(t)
	const tid = "th-p301-promote"
	const sid = "sess-promote1"
	question := "continue the read-only chat as a dispatch"
	ro := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: question,
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
	}
	spec := app.streamSpecs(ro, p3Inputs(ro, tid, nil, byRoute))[0]
	bindFresh(t, app, &spec)
	rememberSession(t, &spec, sid)

	ws := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "zh-CN", Prompt: question,
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:agy"}},
	}
	sess := openP3Bridge(t, app, byRoute, ws, true)
	if sess == nil {
		t.Fatal("promotion bridge missing")
	}
	promoted := app.streamSpecs(ws, p3Inputs(ws, tid, sess, byRoute))[0]
	sess.augmentLeadSpec(app.listenAddr, &promoted)
	bindFresh(t, app, &promoted)
	if promoted.DirectChat || promoted.SessionID != sid || !promoted.replayRules || promoted.Permission != "workspace" {
		t.Fatalf("promotion missed: direct=%v id=%q replay=%v perm=%q", promoted.DirectChat, promoted.SessionID, promoted.replayRules, promoted.Permission)
	}
	full := buildCLIFullPrompt(promoted)
	assertUserMessageSeparated(t, full, question)
	for _, want := range []string{"[Workspace Writable]", "未表决", "全票", promoted.MeshLine} {
		if !strings.Contains(full, want) {
			t.Fatalf("missing %q in %q", want, full)
		}
	}
}

func TestLeadPromptFollowsBridgeCapability(t *testing.T) {
	app, byRoute := directChatApp(t)
	readOnly := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: "只读看登录失败",
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}},
	}
	roBridge := openP3Bridge(t, app, byRoute, readOnly, true)
	if roBridge == nil {
		t.Fatal("read-only bridge missing")
	}
	ro := app.streamSpecs(readOnly, p3Inputs(readOnly, "", roBridge, byRoute))[0]
	roBridge.augmentLeadSpec(app.listenAddr, &ro)
	if !ro.DirectChat || ro.Permission != "read_only" || strings.Contains(ro.MeshLine, directChatWaitLine) {
		t.Fatalf("read-only CLI lead: direct=%v perm=%q mesh=%q", ro.DirectChat, ro.Permission, ro.MeshLine)
	}
	for _, sid := range []string{"", "warm-ro-lead"} {
		ro.SessionID = sid
		full := buildCLIFullPrompt(ro)
		assertUserMessageSeparated(t, full, readOnly.Prompt)
		if !strings.Contains(full, "不得修改、创建或删除") || strings.Contains(full, "未表决") || strings.Contains(full, "[Workspace Writable]") {
			t.Fatalf("read-only lead prompt %s: %q", sid, full)
		}
	}

	locked := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "zh-CN", Prompt: "没有写锁还想改",
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}},
	}
	lockBridge := openP3Bridge(t, app, byRoute, locked, false)
	if lockBridge == nil {
		t.Fatal("lock-downgrade bridge missing")
	}
	downgraded := app.streamSpecs(locked, p3Inputs(locked, "", lockBridge, byRoute))[0]
	if !downgraded.DirectChat || downgraded.Permission != "read_only" {
		t.Fatalf("lock downgrade classified before augment: direct=%v perm=%q", downgraded.DirectChat, downgraded.Permission)
	}
	lockBridge.augmentLeadSpec(app.listenAddr, &downgraded)
	if downgraded.Permission != "read_only" || strings.Contains(downgraded.MeshLine, directChatWaitLine) || !strings.Contains(downgraded.MeshLine, "无法通过命令派发") {
		t.Fatalf("lock downgrade mesh: perm=%q mesh=%q", downgraded.Permission, downgraded.MeshLine)
	}
	for _, sid := range []string{"", "warm-lock"} {
		downgraded.SessionID = sid
		full := buildCLIFullPrompt(downgraded)
		assertUserMessageSeparated(t, full, locked.Prompt)
		if !strings.Contains(full, "不得修改、创建或删除") || strings.Contains(full, directChatWaitLine) || strings.Contains(full, "[Workspace Writable]") {
			t.Fatalf("downgrade prompt %s: %q", sid, full)
		}
	}

	live := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "en", Prompt: "dispatch this turn",
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}},
	}
	liveBridge := openP3Bridge(t, app, byRoute, live, true)
	if liveBridge == nil {
		t.Fatal("dispatch bridge missing")
	}
	got := app.streamSpecs(live, p3Inputs(live, "", liveBridge, byRoute))[0]
	liveBridge.augmentLeadSpec(app.listenAddr, &got)
	if got.DirectChat || got.Permission != "workspace" || !strings.Contains(got.MeshLine, directChatWaitLine) || !strings.Contains(got.System, singlePassReviewRuleEN) {
		t.Fatalf("dispatchable lead: direct=%v perm=%q mesh=%q", got.DirectChat, got.Permission, got.MeshLine)
	}
	if cold := buildCLIFullPrompt(got); !strings.Contains(cold, "[Task]\n"+live.Prompt) || !strings.Contains(cold, directChatWaitLine) {
		t.Fatalf("cold dispatch prompt: %q", cold)
	}
	got.SessionID = "warm-dispatch"
	warm := buildCLIFullPrompt(got)
	if strings.Contains(warm, singlePassReviewRuleEN) || strings.Contains(warm, got.System) || !strings.Contains(warm, got.MeshLine) || !strings.Contains(warm, "[User Message]\n"+live.Prompt) {
		t.Fatalf("warm dispatch replayed system: %q", warm)
	}

	apiIn := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "en", Prompt: "hello api",
		Seats:     []streamSeatReq{{Role: "lead", Route: "api:deepseek"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}},
	}
	apiBridge := openP3Bridge(t, app, byRoute, apiIn, false)
	if apiBridge == nil {
		t.Fatal("api bridge missing")
	}
	api := app.streamSpecs(apiIn, p3Inputs(apiIn, "", apiBridge, byRoute))[0]
	apiBridge.augmentLeadSpec(app.listenAddr, &api)
	if api.DirectChat || api.Permission != "read_only" || api.PeerTool == nil || !strings.Contains(api.MeshLine, "tongtou_peer") || strings.Contains(api.System, "Direct pane chat") {
		t.Fatalf("read-only API collaboration lost the native tool: direct=%v perm=%q tool=%v mesh=%q", api.DirectChat, api.Permission, api.PeerTool != nil, api.MeshLine)
	}
	for _, sid := range []string{"", "warm-api"} {
		api.SessionID = sid
		blob := messageText(openAIMessages(api, func(s string) string { return s }))
		if !strings.Contains(blob, "Unvoted") || !strings.Contains(blob, "no local file-write tools") || strings.Contains(blob, "Direct pane chat") {
			t.Fatalf("api messages %s: %q", sid, blob)
		}
	}

	self := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "zh-CN", Prompt: "只有自己",
		Seats:           []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats:       []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		ConfiguredRoles: []string{"lead"},
	}
	if openP3Bridge(t, app, byRoute, self, true) != nil {
		t.Fatal("self-only roster opened a bridge")
	}
	solo := app.streamSpecs(self, p3Inputs(self, "", nil, byRoute))[0]
	if !solo.DirectChat || strings.Contains(solo.System, singlePassReviewRuleZH) || !strings.Contains(buildCLIFullPrompt(solo), "[User Message]\n只有自己") {
		t.Fatalf("empty bridge stayed in collaboration: direct=%v system=%q", solo.DirectChat, solo.System)
	}
}

func TestNonCLIDirectChatKeepsOnlyWriteBoundary(t *testing.T) {
	app, byRoute := directChatApp(t)
	for _, locale := range []string{"zh-CN", "en"} {
		in := streamRequest{
			Mode: "solo", Permission: "workspace", Locale: locale, Prompt: "hello",
			Seats: []streamSeatReq{{Role: "lead", Route: "local:ollama"}},
		}
		spec := app.streamSpecs(in, p3Inputs(in, "", nil, byRoute))[0]
		if !spec.DirectChat || spec.Permission != "read_only" {
			t.Fatalf("%s direct non-CLI: direct=%v perm=%q", locale, spec.DirectChat, spec.Permission)
		}
		blob := messageText(openAIMessages(spec, func(s string) string { return s }))
		if !strings.Contains(blob, "hello") {
			t.Fatalf("%s dropped the user text: %q", locale, blob)
		}
		for _, banned := range []string{"评审发现", "方案分析", "review findings", "plan analysis", "code examples"} {
			if strings.Contains(blob, banned) {
				t.Fatalf("%s still limits the answer type with %q: %q", locale, banned, blob)
			}
		}
		if locale == "zh-CN" && !strings.Contains(blob, "本席无本机写文件工具。不得修改本地文件，也不得声称已落盘。") {
			t.Fatalf("zh boundary missing: %q", blob)
		}
		if locale != "zh-CN" && !strings.Contains(blob, "This seat has no local file-write tools. Do not modify local files or claim to have changed them.") {
			t.Fatalf("en boundary missing: %q", blob)
		}
		kept := "本席无本机写文件工具"
		if locale != "zh-CN" {
			kept = "no local file-write tools"
		}
		collab := roleSystemPromptForSeat("lead", "api:deepseek", "trio", "read_only", locale, false)
		downgraded := roleSystemPromptForSeat("deputy_a", "local:ollama", "trio", "read_only", locale, false)
		if !strings.Contains(collab, kept) || !strings.Contains(downgraded, kept) {
			t.Fatalf("%s collaboration lost the no-write sentence", locale)
		}
	}
	multi := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "zh-CN", Prompt: "review the boundary",
		Seats: []streamSeatReq{{Role: "lead", Route: "local:ollama"}, {Role: "deputy_a", Route: "api:deepseek"}},
	}
	for _, spec := range app.streamSpecs(multi, p3Inputs(multi, "", nil, byRoute)) {
		if spec.DirectChat || spec.Permission != "read_only" || !strings.Contains(spec.System, "本席无本机写文件工具") || !strings.Contains(spec.System, "评审发现") {
			t.Fatalf("tool downgrade changed the collaboration sentence: role=%s direct=%v perm=%q", spec.Role, spec.DirectChat, spec.Permission)
		}
	}
}

func TestWaitSentenceDoesNotRewritePathBytes(t *testing.T) {
	const poison = "'/opt/Wait synchronously for write access to return./bin'"
	direct := cliPeerMeshLine("在席队友：deputy_a。", poison, true)
	if !strings.Contains(direct, poison) || strings.HasSuffix(direct, directChatWaitLine) {
		t.Fatalf("direct mesh rewrote the path: %q", direct)
	}
	if !strings.HasSuffix(cliPeerMeshLine("Teammates: deputy_a. ", poison, false), " "+directChatWaitLine) {
		t.Fatal("collaboration mesh lost the wait suffix")
	}
	body := strings.TrimSuffix(cliPeerMeshLine("Teammates: deputy_a. ", poison, false), " "+directChatWaitLine)
	if !strings.Contains(body, poison) {
		t.Fatalf("collaboration mesh rewrote the path: %q", body)
	}

	app, byRoute := directChatApp(t)
	quoted := shellSingleQuote(selfBinaryPath())
	in := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "en", Prompt: "path",
		Seats:     []streamSeatReq{{Role: "deputy_b", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}},
	}
	spec := app.streamSpecs(in, p3Inputs(in, "", nil, byRoute))[0]
	sess := openP3Bridge(t, app, byRoute, in, true)
	if sess == nil {
		t.Fatal("deputy bridge missing")
	}
	sess.augmentLeadSpec(app.listenAddr, &spec)
	if !spec.DirectChat || !strings.Contains(spec.MeshLine, quoted) || strings.Contains(spec.MeshLine, directChatWaitLine) {
		t.Fatalf("production direct mesh: %q", spec.MeshLine)
	}
}

func TestResumeCuesNameThisTurnAndHandshake(t *testing.T) {
	zh := buildCLIFullPrompt(seatExecSpec{DirectChat: true, Locale: "zh-CN", Permission: "workspace", SessionID: "resume-zh-ws", Prompt: "hello"})
	if !strings.Contains(zh, "只有用户在本轮明确要求改代码时才改文件") || !strings.Contains(zh, "工作区已可读写，等待具体任务") {
		t.Fatalf("zh writable resume: %q", zh)
	}
	en := buildCLIFullPrompt(seatExecSpec{DirectChat: true, Locale: "en", Permission: "read_only", SessionID: "resume-en-ro", Prompt: "hello"})
	if !strings.Contains(en, "do NOT modify, create, or delete user files") || !strings.Contains(en, "工作区已可读写，等待具体任务") || strings.Contains(en, "[Workspace Writable]") {
		t.Fatalf("en read-only resume: %q", en)
	}
}

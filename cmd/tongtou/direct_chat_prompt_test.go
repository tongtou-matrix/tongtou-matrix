package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

const directChatWaitLine = "Wait synchronously for write access to return."

func directChatApp(t *testing.T) (*webApp, map[string]studioModel) {
	t.Helper()
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"
	byRoute := map[string]studioModel{}
	for _, m := range app.studio.models() {
		byRoute[m.Route] = m
	}
	return app, byRoute
}

func directChatSpecs(t *testing.T, app *webApp, byRoute map[string]studioModel, in streamRequest) []seatExecSpec {
	t.Helper()
	return app.streamSpecs(in, streamInputs{
		permission: in.Permission, mode: in.Mode, locale: in.Locale, prompt: in.Prompt, models: byRoute,
	})
}

func openDirectBridge(t *testing.T, app *webApp, byRoute map[string]studioModel, in streamRequest, ownsWrite bool) *peerBridgeSession {
	t.Helper()
	rec := httptest.NewRecorder()
	sess := app.maybeOpenLeadPeerBridge(context.Background(), &sseWriter{w: rec, flush: rec}, "th-direct", "run-direct", in.Locale, "", in, byRoute, nil)
	if sess == nil {
		t.Fatal("expected a peer bridge when the client attaches peer seats")
	}
	t.Cleanup(func() { app.closeLeadPeerBridge(sess) })
	sess.callerOwnsWriteLock = ownsWrite
	return sess
}

func assertUserMessageSeparated(t *testing.T, full, question string) {
	t.Helper()
	header := "[User Message]\n"
	at := strings.Index(full, header)
	if at < 0 || !strings.HasPrefix(full[at+len(header):], question) {
		t.Fatalf("user text is not separated by [User Message]: %q", full)
	}
	if strings.Contains(full, "[Workspace Writable] "+question) || strings.Contains(full, "[Read-Only Turn] "+question) {
		t.Fatalf("workspace marker is glued to the user text: %q", full)
	}
}

func TestDeputyDirectChatWritableTurns(t *testing.T) {
	app, byRoute := directChatApp(t)
	question := "为啥agy和grok都登陆不上去？你帮我查查"
	in := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "zh-CN", Prompt: question,
		Seats:     []streamSeatReq{{Role: "deputy_b", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}, {Role: "deputy_a", Route: "cli:grok"}},
	}
	specs := directChatSpecs(t, app, byRoute, in)
	if len(specs) != 1 || !specs[0].DirectChat {
		t.Fatalf("deputy pane is direct chat: %+v", specs)
	}
	sess := openDirectBridge(t, app, byRoute, in, true)
	sess.augmentLeadSpec(app.listenAddr, &specs[0])
	spec := specs[0]
	if spec.Permission != "workspace" || !hasPeerBridgeEnv(spec.ExtraEnv) || !strings.Contains(spec.MeshLine, "--delegate-write") || strings.Contains(spec.MeshLine, directChatWaitLine) {
		t.Fatalf("writable direct chat changed capability: perm=%q env=%v mesh=%q", spec.Permission, spec.ExtraEnv, spec.MeshLine)
	}
	for _, turn := range []struct {
		name, session string
	}{
		{"turn1", ""},
		{"turn2", "codex-session-2"},
	} {
		t.Run(turn.name, func(t *testing.T) {
			spec.SessionID = turn.session
			full := buildCLIFullPrompt(spec)
			assertUserMessageSeparated(t, full, question)
			if !strings.Contains(full, "直接、自然地回答") || !strings.Contains(full, "工作区已可读写，等待具体任务") {
				t.Fatalf("%s missing direct-reply guidance: %q", turn.name, full)
			}
			if strings.Contains(full, directChatWaitLine) || strings.Contains(full, singlePassReviewRuleZH) {
				t.Fatalf("%s injected collaboration copy: %q", turn.name, full)
			}
			if strings.Contains(full, "不得修改、创建或删除") {
				t.Fatalf("%s loosened into a read-only denial or over-tightened a writable turn: %q", turn.name, full)
			}
			if !strings.Contains(full, "只有用户在本轮明确要求") {
				t.Fatalf("%s missing explicit-edit boundary: %q", turn.name, full)
			}
		})
	}
}

func TestDirectChatReadOnlyStaysStrict(t *testing.T) {
	app, byRoute := directChatApp(t)
	question := "只看不改，登录失败的原因是什么？"
	in := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: question,
		Seats:     []streamSeatReq{{Role: "deputy_b", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}},
	}
	specs := directChatSpecs(t, app, byRoute, in)
	sess := openDirectBridge(t, app, byRoute, in, true)
	sess.augmentLeadSpec(app.listenAddr, &specs[0])
	spec := specs[0]
	if spec.Permission != "read_only" || spec.ExtraEnv != nil || strings.Contains(spec.MeshLine, directChatWaitLine) {
		t.Fatalf("read-only direct chat: perm=%q env=%v mesh=%q", spec.Permission, spec.ExtraEnv, spec.MeshLine)
	}
	for _, session := range []string{"", "resume-ro"} {
		spec.SessionID = session
		full := buildCLIFullPrompt(spec)
		assertUserMessageSeparated(t, full, question)
		if !strings.Contains(full, "不得修改、创建或删除") || strings.Contains(full, directChatWaitLine) {
			t.Fatalf("read-only constraint missing: %q", full)
		}
		if strings.Contains(full, "[Workspace Writable]") {
			t.Fatalf("read-only turn advertised write access: %q", full)
		}
	}
	locked := spec
	locked.Permission = "workspace"
	locked.SessionID = ""
	sess.callerOwnsWriteLock = false
	sess.augmentLeadSpec(app.listenAddr, &locked)
	if locked.Permission != "read_only" || strings.Contains(locked.MeshLine, directChatWaitLine) {
		t.Fatalf("missing write lock must stay read-only without the wait line: %+v", locked)
	}
}

func TestMultiSeatAndLeadPeerKeepDiscipline(t *testing.T) {
	app, byRoute := directChatApp(t)
	multi := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "zh-CN", Prompt: "审查认证边界",
		Seats: []streamSeatReq{{Role: "lead", Route: "cli:agy"}, {Role: "deputy_b", Route: "cli:codex"}},
	}
	specs := directChatSpecs(t, app, byRoute, multi)
	if len(specs) != 2 {
		t.Fatal(len(specs))
	}
	for _, spec := range specs {
		if spec.DirectChat || !strings.Contains(spec.System, singlePassReviewRuleZH) || strings.Contains(spec.System, "当前窗格直聊") {
			t.Fatalf("multi-seat lost review discipline: role=%s direct=%v system=%q", spec.Role, spec.DirectChat, spec.System)
		}
	}
	if specs[1].Permission != "read_only" || specs[0].Permission != "workspace" {
		t.Fatalf("multi-seat write boundary changed: lead=%s deputy=%s", specs[0].Permission, specs[1].Permission)
	}

	leadIn := streamRequest{
		Mode: "trio", Permission: "workspace", Locale: "en", Prompt: "你现在使用的是什么模型？",
		Seats:     []streamSeatReq{{Role: "lead", Route: "cli:codex"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}, {Role: "deputy_b", Route: "sim:offline"}},
	}
	sess := openDirectBridge(t, app, byRoute, leadIn, true)
	leadSpecs := app.streamSpecs(leadIn, streamInputs{
		permission: leadIn.Permission, mode: leadIn.Mode, locale: leadIn.Locale, prompt: leadIn.Prompt, models: byRoute, bridge: sess,
	})
	if leadSpecs[0].DirectChat || !strings.Contains(leadSpecs[0].System, singlePassReviewRuleEN) {
		t.Fatalf("active lead peer became direct chat: %q", leadSpecs[0].System)
	}
	sess.augmentLeadSpec(app.listenAddr, &leadSpecs[0])
	lead := leadSpecs[0]
	if lead.Permission != "workspace" || !strings.Contains(lead.MeshLine, directChatWaitLine) || !strings.Contains(lead.MeshLine, "peer ") {
		t.Fatalf("lead mesh lost: perm=%q mesh=%q", lead.Permission, lead.MeshLine)
	}
	cold := buildCLIFullPrompt(lead)
	if !strings.Contains(cold, "[Task]\n"+leadIn.Prompt) || !strings.Contains(cold, directChatWaitLine) {
		t.Fatalf("cold lead prompt lost mesh or task body: %q", cold)
	}
	lead.SessionID = "lead-warm"
	warm := buildCLIFullPrompt(lead)
	if !strings.Contains(warm, "[User Message]\n"+leadIn.Prompt) || !strings.Contains(warm, lead.MeshLine) || strings.Contains(warm, lead.System) {
		t.Fatalf("warm lead resume lost mesh or replayed system: %q", warm)
	}
}

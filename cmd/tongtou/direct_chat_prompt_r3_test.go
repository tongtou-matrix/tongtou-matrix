package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestP3PromptSink(t *testing.T) {
	if os.Getenv("TT_P3_SINK") != "on" {
		return
	}
	prompt := ""
	if i := slices.Index(os.Args, "--"); i >= 0 {
		args := os.Args[i+1:]
		if len(args) > 1 {
			prompt = args[len(args)-1]
		}
	}
	if dest := os.Getenv("TT_P3_PROMPT"); dest != "" {
		if err := os.WriteFile(dest, []byte(prompt), 0600); err != nil {
			os.Exit(1)
		}
	}
	fmt.Println(`{"type":"item.completed","thread_id":"direct-codex","item":{"type":"agent_message","text":"ok"}}`)
	os.Exit(0)
}

func installP3Codex(t *testing.T, promptPath string) string {
	t.Helper()
	bin := t.TempDir()
	exe, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport TT_P3_SINK=on\nexec " + shellSingleQuote(exe) + " '-test.run=^TestP3PromptSink$' -- codex \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TT_P3_PROMPT", promptPath)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	return bin
}

func p3Models(app *webApp) map[string]studioModel {
	by := map[string]studioModel{}
	for _, m := range app.studio.models() {
		by[m.Route] = m
	}
	return by
}

func p3App(t *testing.T, locale, dir, work string) *webApp {
	t.Helper()
	app, err := newConfiguredWebApp(locale, dir, work, false)
	if err != nil {
		t.Fatal(err)
	}
	app.listenAddr = "127.0.0.1:17788"
	return app
}

func p3Seat(t *testing.T, app *webApp, by map[string]studioModel, in streamRequest, tid, work, role string) seatExecSpec {
	t.Helper()
	specs := app.streamSpecs(in, streamInputs{
		threadID: tid, workDir: work, permission: in.Permission, mode: in.Mode,
		locale: in.Locale, prompt: in.Prompt, models: by,
	})
	for _, spec := range specs {
		if spec.Role == role {
			return spec
		}
	}
	t.Fatalf("missing %s", role)
	return seatExecSpec{}
}

func p3Run(t *testing.T, app *webApp, spec seatExecSpec) {
	t.Helper()
	if err := app.execSeatStream(context.Background(), spec, func(string, bool) {}); err != nil {
		t.Fatal(err)
	}
}

func p3ReadPrompt(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertReplay(t *testing.T, prompt, question string, replay bool) {
	t.Helper()
	assertUserMessageSeparated(t, prompt, question)
	for _, term := range []string{"[Role]", "未表决", "全票"} {
		if strings.Contains(prompt, term) != replay {
			t.Fatalf("replay=%v term %q prompt=%q", replay, term, prompt)
		}
	}
}

func directDeputy(question string) streamRequest {
	return streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: question,
		Seats: []streamSeatReq{{Role: "deputy_b", Route: "cli:codex"}},
	}
}

func collabDeputy(question string) streamRequest {
	return streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: question,
		Seats: []streamSeatReq{{Role: "deputy_a", Route: "cli:grok"}, {Role: "deputy_b", Route: "cli:codex"}},
	}
}

func TestCollabRulesReplayOnceAfterReload(t *testing.T) {
	dir, work := testStateDir(t), t.TempDir()
	promptPath := filepath.Join(t.TempDir(), "prompt.txt")
	installP3Codex(t, promptPath)
	const tid = "th-p3reload"
	const question = "继续这个只读问题"
	app := p3App(t, "zh-CN", dir, work)
	by := p3Models(app)
	app.studio.upsertTurn(tid, "trio", threadTurn{RunID: "run-seed", Prompt: "seed"})
	cold := p3Seat(t, app, by, directDeputy(question), tid, work, "deputy_b")
	if !cold.DirectChat {
		t.Fatal("single deputy stayed in collaboration")
	}
	p3Run(t, app, cold)
	if app.studio.rulesAlreadyDelivered(tid, "direct-codex") {
		t.Fatal("direct success consumed the replay")
	}
	if got := app.studio.getCLISessionForWorkDir(tid, work, "deputy_b", "cli:codex", "read_only"); got != "direct-codex" {
		t.Fatalf("session = %q", got)
	}

	app = p3App(t, "zh-CN", dir, work)
	by = p3Models(app)
	if app.studio.rulesAlreadyDelivered(tid, "direct-codex") {
		t.Fatal("delivery mark was persisted")
	}
	_ = os.Remove(promptPath)
	first := p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b")
	if first.DirectChat {
		t.Fatal("multi-seat deputy became direct chat")
	}
	p3Run(t, app, first)
	assertReplay(t, p3ReadPrompt(t, promptPath), question, true)
	if !app.studio.rulesAlreadyDelivered(tid, "direct-codex") {
		t.Fatal("successful collab resume did not record delivery")
	}
	_ = os.Remove(promptPath)
	second := p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b")
	p3Run(t, app, second)
	warm := p3ReadPrompt(t, promptPath)
	if warm != "[Read-Only Turn]\n[User Message]\n"+question || strings.Contains(warm, "未表决") {
		t.Fatalf("same-mode resume after reload = %q", warm)
	}
}

func TestEmptyPathFailureDoesNotConsumeReplay(t *testing.T) {
	dir, work := testStateDir(t), t.TempDir()
	promptPath := filepath.Join(t.TempDir(), "prompt.txt")
	bin := installP3Codex(t, promptPath)
	const tid = "th-p3empty1"
	const question = "启动失败后还要带上规则"
	app := p3App(t, "zh-CN", dir, work)
	by := p3Models(app)
	app.studio.upsertTurn(tid, "trio", threadTurn{RunID: "run-empty", Prompt: "seed"})
	p3Run(t, app, p3Seat(t, app, by, directDeputy(question), tid, work, "deputy_b"))
	_ = os.Remove(promptPath)
	t.Setenv("PATH", "")
	failed := p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b")
	err := app.execSeatStream(context.Background(), failed, func(string, bool) {})
	if err == nil || !strings.Contains(err.Error(), "codex CLI not installed") {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(promptPath); !os.IsNotExist(statErr) {
		t.Fatal("failed start still built a prompt")
	}
	if app.studio.rulesAlreadyDelivered(tid, "direct-codex") {
		t.Fatal("failed start consumed the replay")
	}
	t.Setenv("PATH", bin)
	_ = os.Remove(promptPath)
	p3Run(t, app, p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b"))
	assertReplay(t, p3ReadPrompt(t, promptPath), question, true)
	_ = os.Remove(promptPath)
	p3Run(t, app, p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b"))
	warm := p3ReadPrompt(t, promptPath)
	if warm != "[Read-Only Turn]\n[User Message]\n"+question {
		t.Fatalf("retry then same-mode resume = %q", warm)
	}
}

func TestLateCallbackDoesNotPolluteDelivery(t *testing.T) {
	dir, work := testStateDir(t), t.TempDir()
	promptPath := filepath.Join(t.TempDir(), "prompt.txt")
	installP3Codex(t, promptPath)
	const tid = "th-p3late01"
	const question = "清席之后的协同仍要补规则"
	app := p3App(t, "zh-CN", dir, work)
	by := p3Models(app)
	app.studio.upsertTurn(tid, "trio", threadTurn{RunID: "run-late", Prompt: "seed"})
	p3Run(t, app, p3Seat(t, app, by, directDeputy(question), tid, work, "deputy_b"))
	stale := p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b")
	bindFresh(t, app, &stale)
	if !stale.replayRules || stale.OnSession == nil {
		t.Fatal("collab resume was not armed")
	}
	cb := stale.OnSession
	app.studio.clearSeatContext(tid, "deputy_b")
	cb("late-codex-id")
	th := app.studio.getThread(tid)
	if th == nil || len(th.CLISessions) != 0 {
		t.Fatalf("late callback restored sessions: %+v", th)
	}
	if app.studio.rulesAlreadyDelivered(tid, "late-codex-id") || app.studio.rulesAlreadyDelivered(tid, "direct-codex") {
		t.Fatal("late callback wrote a delivery mark")
	}
	_ = os.Remove(promptPath)
	cold := p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b")
	if cold.DirectChat {
		t.Fatal("cold collab became direct chat")
	}
	p3Run(t, app, cold)
	coldPrompt := p3ReadPrompt(t, promptPath)
	for _, term := range []string{"[Role]", "未表决", "全票", "[Task]\n" + question} {
		if !strings.Contains(coldPrompt, term) {
			t.Fatalf("cold collab missing %q: %q", term, coldPrompt)
		}
	}
	if !app.studio.rulesAlreadyDelivered(tid, "direct-codex") {
		t.Fatal("cold collab success did not record delivery")
	}
	_ = os.Remove(promptPath)
	p3Run(t, app, p3Seat(t, app, by, collabDeputy(question), tid, work, "deputy_b"))
	warm := p3ReadPrompt(t, promptPath)
	if strings.Contains(warm, "未表决") || strings.Contains(warm, "[Role]") || !strings.HasPrefix(warm, "[Read-Only Turn]\n[User Message]\n"+question) {
		t.Fatalf("resume after cold success = %q", warm)
	}
}

func TestAnthropicCompatLeadIsDirectChat(t *testing.T) {
	app := gatewayApp(t)
	anth := addGateway(t, app, gatewayAnthropic, "https://relay.example/v1", "claude-test")
	oai := addGateway(t, app, gatewayOpenAI, "https://openai.example/v1", "relay-chat")
	by := p3Models(app)
	for _, tc := range []struct {
		route  string
		direct bool
	}{
		{anth.route(), true},
		{oai.route(), false},
	} {
		in := streamRequest{
			Mode: "trio", Permission: "read_only", Locale: "zh-CN", Prompt: "hello",
			Seats:     []streamSeatReq{{Role: "lead", Route: tc.route}},
			PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}},
		}
		bridge := openP3Bridge(t, app, by, in, false)
		if bridge == nil {
			t.Fatal("lead bridge missing")
		}
		spec := app.streamSpecs(in, p3Inputs(in, "th-p3anth1", bridge, by))[0]
		bridge.augmentLeadSpec(app.listenAddr, &spec)
		if spec.DirectChat != tc.direct || spec.leadAlone != true {
			t.Fatalf("%s direct=%v alone=%v", tc.route, spec.DirectChat, spec.leadAlone)
		}
		if tc.direct {
			if spec.PeerTool != nil || strings.Contains(spec.System, "评审发现") || strings.Contains(spec.System, "方案分析") || !strings.Contains(spec.System, "本席无本机写文件工具。不得修改本地文件，也不得声称已落盘。") {
				t.Fatalf("anthropic system: tool=%v %q", spec.PeerTool != nil, spec.System)
			}
			continue
		}
		if spec.PeerTool == nil || !strings.Contains(spec.System, "未表决") || strings.Contains(spec.System, "当前窗格直聊") {
			t.Fatalf("openai custom lost collaboration: tool=%v %q", spec.PeerTool != nil, spec.System)
		}
	}
}

func TestUnsupportedToolsRetrySwitchesToDirectChat(t *testing.T) {
	app, by := directChatApp(t)
	in := streamRequest{
		Mode: "trio", Permission: "read_only", Locale: "en", Prompt: "hello",
		Seats:     []streamSeatReq{{Role: "lead", Route: "local:ollama"}},
		PeerSeats: []streamSeatReq{{Role: "deputy_a", Route: "sim:offline"}},
	}
	bridge := openP3Bridge(t, app, by, in, false)
	if bridge == nil {
		t.Fatal("ollama bridge missing")
	}
	base := app.streamSpecs(in, p3Inputs(in, "th-p3http1", bridge, by))[0]
	bridge.augmentLeadSpec(app.listenAddr, &base)
	base.Model = "test"
	if base.DirectChat || !base.leadAlone || base.PeerTool == nil || !strings.Contains(base.System, "Unvoted") {
		t.Fatalf("native tool lead did not start as collaboration: %+v", base.System)
	}
	run := func(t *testing.T, spec seatExecSpec, reject bool) []string {
		t.Helper()
		var systems []string
		meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				ollamaFixture(t, w, r, "test:latest", 32768)
				return
			}
			var body struct {
				Tools    []any
				Messages []map[string]any
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			sys, _ := body.Messages[0]["content"].(string)
			systems = append(systems, sys)
			if reject && len(systems) == 1 {
				if len(body.Tools) == 0 {
					t.Error("first send stripped tools")
				}
				http.Error(w, "unsupported tools", 400)
				return
			}
			if len(body.Tools) != 0 {
				t.Error("unexpected tools")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"done"}}]}`)
		}))
		if err := app.runStreamHTTP(context.Background(), "ollama", spec, func(string, bool) {}); err != nil {
			t.Fatal(err)
		}
		return systems
	}
	rejected := run(t, base, true)
	if len(rejected) != 2 || !strings.Contains(rejected[0], "Unvoted") || strings.Contains(rejected[0], "Direct pane chat") {
		t.Fatalf("first send: %q", rejected)
	}
	retry := rejected[1]
	if strings.Contains(retry, "Unvoted") || strings.Contains(retry, "review findings") || strings.Contains(retry, "plan analysis") || !strings.Contains(retry, "Direct pane chat") || !strings.Contains(retry, "no local file-write tools") {
		t.Fatalf("retry: %q", retry)
	}
	kept := base
	kept.leadAlone = false
	multi := run(t, kept, true)
	if len(multi) != 2 || !strings.Contains(multi[1], "Unvoted") || strings.Contains(multi[1], "Direct pane chat") {
		t.Fatalf("non-solo retry changed the collaboration prompt: %q", multi)
	}
}

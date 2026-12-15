package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const peerCLIUsage = `usage: tongtou peer [--to all|deputy_a|deputy_b|blade] [--mode blind|chat] --task TEXT
Dispatch a live neutral blind-review brief or direct message from the Lead seat to right-hand teammate panes.`

type peerBridgeSession struct {
	secret      string
	parentCtx   context.Context
	sse         *sseWriter
	threadID    string
	runID       string
	locale      string
	workDir     string
	peerSeats   []streamSeatReq
	byRoute     map[string]studioModel
	priorByRole map[string][]chatMessage
	calls       atomic.Int32

	mu         sync.Mutex
	dispatched []threadSeatTurn
	envelopes  []protocol.Envelope
}

type peerDispatchReply struct {
	Role   string `json:"role"`
	Label  string `json:"label"`
	Model  string `json:"model"`
	Status string `json:"status"`
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
}

func (a *webApp) maybeOpenLeadPeerBridge(
	ctx context.Context,
	sse *sseWriter,
	threadID, runID, locale, workDir string,
	in streamRequest,
	byRoute map[string]studioModel,
	priorByRole map[string][]chatMessage,
) *peerBridgeSession {
	if a.listenAddr == "" || len(in.Seats) != 1 || in.Seats[0].Role != "lead" || len(in.PeerSeats) == 0 {
		return nil
	}
	if !strings.HasPrefix(in.Seats[0].Route, "cli:") {
		return nil
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil
	}
	secret := hex.EncodeToString(raw[:])
	sess := &peerBridgeSession{
		secret:      secret,
		parentCtx:   ctx,
		sse:         sse,
		threadID:    threadID,
		runID:       runID,
		locale:      locale,
		workDir:     workDir,
		peerSeats:   append([]streamSeatReq(nil), in.PeerSeats...),
		byRoute:     byRoute,
		priorByRole: priorByRole,
	}
	a.studio.mu.Lock()
	if a.studio.peerBridges == nil {
		a.studio.peerBridges = make(map[string]*peerBridgeSession)
	}
	a.studio.peerBridges[secret] = sess
	a.studio.mu.Unlock()
	return sess
}

func (a *webApp) closeLeadPeerBridge(sess *peerBridgeSession) {
	if sess == nil || sess.secret == "" {
		return
	}
	a.studio.mu.Lock()
	delete(a.studio.peerBridges, sess.secret)
	a.studio.mu.Unlock()
}

func (b *peerBridgeSession) augmentLeadSpec(listenAddr string, spec *seatExecSpec) {
	if b == nil || spec == nil || spec.Role != "lead" {
		return
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		exe = "tongtou"
	}
	spec.ExtraEnv = append(spec.ExtraEnv,
		"TONGTOU_PEER_URL=http://"+listenAddr,
		"TONGTOU_PEER_TOKEN="+b.secret,
	)
	var peerNames []string
	for _, p := range b.peerSeats {
		m := b.byRoute[p.Route]
		mdl := normalizeModelChoice(p.Model, m.ActiveModel)
		peerNames = append(peerNames, fmt.Sprintf("%s (%s · %s)", p.Role, m.Label, mdl))
	}
	peersDesc := strings.Join(peerNames, ", ")
	if b.locale == "zh-CN" {
		guide := fmt.Sprintf(
			"\n【一窗三屏直通协同工具（对齐终端三屏体验）】当前右侧在席队友：%s。\n"+
				"- 当用户让你和队友打招呼、传话、或要求多席独立盲审/联合审查时，直接用命令行工具执行：\n"+
				"  `%q peer --to all --mode blind --task \"<发给右两席的中立无选项盲审题面>\"`（打招呼/自由对话用 `--mode chat`，单发某席用 `--to deputy_a` 或 `--to deputy_b`）。\n"+
				"- 执行后右侧分屏会在界面上实时并行亮起、背靠背独立运行（`--mode blind` 下绝不泄露你的草稿，100%% 真独立盲审），并把右两席真实回复直接返回给你；你拿到后立即在左屏完成交叉核对与无异议汇总！\n"+
				"- 严禁对用户说“我现在看不到他俩/他俩看不到我/请去点顶部交叉质询按钮”等内部界面说教；普通单人小问题直接作答即可，无需呼叫右两席。",
			peersDesc, exe,
		)
		spec.System += guide
		// Ensure already-resumed warm CLI sessions also know the live peer tool is ready
		spec.Prompt = fmt.Sprintf("[三屏直通已就绪：如需呼叫右侧队友 (%s) 独立盲审或互动，可直接执行 `%q peer --to all --mode blind|chat --task \"...\"`；严禁让用户手工点界面按钮]\n%s",
			peersDesc, exe, spec.Prompt)
	} else {
		guide := fmt.Sprintf(
			"\n[Live 3-Pane Peer Bridge] Active right-pane teammates: %s.\n"+
				"- When asked to greet teammates or run a multi-seat blind review, execute `%q peer --to all --mode blind|chat --task \"<neutral brief>\"`.\n"+
				"- Right panes will stream live on screen and return their independent outputs directly to you for synthesis. Never tell the user to click UI buttons manually.",
			peersDesc, exe,
		)
		spec.System += guide
		spec.Prompt = fmt.Sprintf("[Peer Bridge Ready: run `%q peer --to all --mode blind|chat --task \"...\"` to coordinate live with %s]\n%s",
			exe, peersDesc, spec.Prompt)
	}
}

func (b *peerBridgeSession) mergeIntoTurn(results []threadSeatTurn, envs []protocol.Envelope) ([]threadSeatTurn, []protocol.Envelope) {
	if b == nil {
		return results, envs
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.dispatched) > 0 {
		results = append(results, b.dispatched...)
	}
	if len(b.envelopes) > 0 {
		envs = append(envs, b.envelopes...)
	}
	return results, envs
}

func (a *webApp) lookupPeerBridge(provided string) *peerBridgeSession {
	if len(provided) != 64 {
		return nil
	}
	var provBuf [64]byte
	copy(provBuf[:], provided)
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	for k, sess := range a.studio.peerBridges {
		if len(k) != 64 {
			continue
		}
		var keyBuf [64]byte
		copy(keyBuf[:], k)
		if subtle.ConstantTimeCompare(provBuf[:], keyBuf[:]) == 1 {
			return sess
		}
	}
	return nil
}

func (a *webApp) servePeerDispatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if !loopbackHost(host) || len(r.Header.Values("Origin")) > 0 {
		http.Error(w, "loopback CLI bridge only", http.StatusForbidden)
		return
	}
	sess := a.lookupPeerBridge(strings.TrimSpace(r.Header.Get("X-Tongtou-Peer-Token")))
	if sess == nil || sess.parentCtx.Err() != nil {
		http.Error(w, "expired or invalid peer bridge token", http.StatusUnauthorized)
		return
	}
	if sess.calls.Add(1) > 2 {
		http.Error(w, "max 2 peer dispatches per turn reached", http.StatusTooManyRequests)
		return
	}
	var in struct {
		To   string `json:"to"`
		Mode string `json:"mode"`
		Task string `json:"task"`
	}
	if !readJSON(w, r, &in) || strings.TrimSpace(in.Task) == "" {
		http.Error(w, "task required", http.StatusBadRequest)
		return
	}
	target := strings.ToLower(strings.TrimSpace(in.To))
	if target == "" {
		target = "all"
	}
	var targets []streamSeatReq
	for _, p := range sess.peerSeats {
		if target == "all" || target == "*" || p.Role == target {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		http.Error(w, "no matching peer seat active", http.StatusBadRequest)
		return
	}
	modeTag := strings.ToLower(strings.TrimSpace(in.Mode))
	isChat := modeTag == "chat" || modeTag == "greet"
	cleanTask := a.studio.scrubLocalText(strings.TrimSpace(in.Task))
	displayBubble := "[来自主写席盲审题面] " + cleanTask
	peerWrapper := "【主写席派发·独立盲审任务】（请背靠背独立核查并直接给出你的真实发现，严禁客套附和）：\n\n" + cleanTask
	if isChat {
		displayBubble = "[来自主写席] " + cleanTask
		peerWrapper = "【来自左屏主写席的实时消息】（请直接自然回应队友与用户，简明扼要）：\n\n" + cleanTask
	}

	replies := make([]peerDispatchReply, len(targets))
	turns := make([]threadSeatTurn, len(targets))
	var localEnvs []protocol.Envelope
	var envMu sync.Mutex
	for _, t := range targets {
		if bEnv, ok := mintBusEnvelope(sess.runID, "peer-dispatch", "lead", t.Role, "handoff", cleanTask); ok {
			localEnvs = append(localEnvs, bEnv)
			sess.sse.send("envelope", bEnv)
		}
	}

	var wg sync.WaitGroup
	for i, seat := range targets {
		i, seat := i, seat
		m := sess.byRoute[seat.Route]
		mdl := normalizeModelChoice(seat.Model, m.ActiveModel)
		eff := normalizeModelChoice(seat.Effort, m.DefaultEffort)
		wg.Add(1)
		go func() {
			defer wg.Done()
			started := time.Now()
			sess.sse.send("seat_start", map[string]any{
				"role": seat.Role, "route": seat.Route, "label": m.Label,
				"model": mdl, "effort": eff, "phase": "peer",
				"permission": "read_only", "prompt": displayBubble,
			})
			var outBuf, reasonBuf strings.Builder
			reportedTokens := 0
			err := a.execSeatStream(sess.parentCtx, seatExecSpec{
				ThreadID:   sess.threadID,
				Role:       seat.Role,
				Route:      seat.Route,
				Model:      mdl,
				Effort:     eff,
				OnUsage:    func(inT, outT int) { reportedTokens = max(reportedTokens, inT+outT) },
				System:     roleSystemPromptForSeat(seat.Role, seat.Route, "trio", "read_only", sess.locale, true),
				Prompt:     peerWrapper,
				History:    sess.priorByRole[seat.Role],
				Permission: "read_only",
				WorkDir:    sess.workDir,
				Locale:     sess.locale,
			}, func(chunk string, reasoning bool) {
				const maxBytes = 2 << 20
				if reasoning {
					if reasonBuf.Len() < maxBytes {
						reasonBuf.WriteString(chunk)
					}
				} else if outBuf.Len() < maxBytes {
					outBuf.WriteString(chunk)
				}
				sess.sse.send("delta", map[string]any{"role": seat.Role, "chunk": chunk, "reasoning": reasoning, "phase": "peer"})
			})
			elapsed := time.Since(started).Milliseconds()
			status, errMsg := "done", ""
			if err != nil {
				if sess.parentCtx.Err() != nil {
					status = "stopped"
				} else {
					status, errMsg = "error", redact.RedactCrashText(err.Error())
				}
			}
			turns[i] = threadSeatTurn{
				Role: seat.Role, Route: seat.Route, Label: m.Label, Model: mdl, Effort: eff,
				Provider: m.Provider, Status: status, Reasoning: reasonBuf.String(),
				Output: outBuf.String(), Error: errMsg, ElapsedMS: elapsed, Tokens: reportedTokens,
			}
			replies[i] = peerDispatchReply{
				Role: seat.Role, Label: m.Label, Model: mdl, Status: status,
				Output: outBuf.String(), Error: errMsg,
			}
			if status == "done" && outBuf.Len() > 0 {
				if rEnv, ok := mintBusEnvelope(sess.runID, "peer-reply", seat.Role, "lead", "critique", outBuf.String()); ok {
					envMu.Lock()
					localEnvs = append(localEnvs, rEnv)
					envMu.Unlock()
					sess.sse.send("envelope", rEnv)
				}
			}
			sess.sse.send("seat_done", map[string]any{"role": seat.Role, "status": status, "elapsed_ms": elapsed, "error": errMsg, "phase": "peer"})
		}()
	}
	wg.Wait()

	sess.mu.Lock()
	sess.dispatched = append(sess.dispatched, turns...)
	sess.envelopes = append(sess.envelopes, localEnvs...)
	sess.mu.Unlock()

	jsonReply(w, map[string]any{"ok": true, "replies": replies})
}

func runPeerCLI(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, peerCLIUsage)
		return nil
	}
	fs := flag.NewFlagSet("peer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "all", "all, deputy_a, deputy_b, or blade")
	mode := fs.String("mode", "blind", "blind or chat")
	task := fs.String("task", "", "neutral blind-review brief or direct message")
	msgAlias := fs.String("message", "", "alias for --task")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(peerCLIUsage)
	}
	bodyText := strings.TrimSpace(*task)
	if bodyText == "" {
		bodyText = strings.TrimSpace(*msgAlias)
	}
	if bodyText == "" {
		return errors.New("--task is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("TONGTOU_PEER_URL")), "/")
	tok := strings.TrimSpace(os.Getenv("TONGTOU_PEER_TOKEN"))
	if baseURL == "" || len(tok) != 64 {
		return errors.New("tongtou peer requires an active Web 3-Pane Lead session (TONGTOU_PEER_URL / TONGTOU_PEER_TOKEN)")
	}
	payload, _ := json.Marshal(map[string]string{"to": *to, "mode": *mode, "task": bodyText})
	client := &http.Client{Timeout: 7 * time.Minute}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/peer/dispatch", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tongtou-Peer-Token", tok)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("peer dispatch failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("peer dispatch HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Replies []peerDispatchReply `json:"replies"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	for _, r := range parsed.Replies {
		fmt.Fprintf(os.Stdout, "=== [%s · %s (%s) · status=%s] ===\n", r.Role, r.Label, r.Model, r.Status)
		if r.Error != "" {
			fmt.Fprintf(os.Stdout, "ERROR: %s\n\n", r.Error)
		} else {
			fmt.Fprintf(os.Stdout, "%s\n\n", strings.TrimSpace(r.Output))
		}
	}
	return nil
}

package main

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

func appendBoundedLocked(mu *sync.Mutex, dst *strings.Builder, chunk string, limit int) {
	mu.Lock()
	if dst.Len() < limit {
		dst.WriteString(chunk)
	}
	mu.Unlock()
}

var peerDispatchTimeout = 7 * time.Minute

var roleShortZHMap = map[string]string{
	"lead": "主写席", "deputy_a": "审席 A", "deputy_b": "审席 B", "blade": "第 4 屏",
}

func roleShortZH(role string) string {
	if s, ok := roleShortZHMap[role]; ok {
		return s
	}
	return role
}

var roleShortENMap = map[string]string{
	"lead": "Lead", "deputy_a": "Deputy A", "deputy_b": "Deputy B", "blade": "Blade",
}

func roleShortEN(role string) string {
	if s, ok := roleShortENMap[role]; ok {
		return s
	}
	return role
}

func peerDisplayName(role, locale string) string {
	if locale == "zh-CN" {
		return roleShortZH(role)
	}
	return roleShortEN(role)
}

func peerTimeoutErrorMessage(locale string) string {
	if locale == "zh-CN" {
		return "席位响应超时，未在限定时间内返回"
	}
	return "Seat timed out before replying"
}

func formatPeerDispatchStartLine(locale string, roles []string) string {
	names := make([]string, 0, len(roles))
	for _, r := range roles {
		names = append(names, peerDisplayName(r, locale))
	}
	if locale == "zh-CN" {
		joined := strings.Join(names, "、")
		if len(names) > 1 {
			return fmt.Sprintf("⇄ 协同总线 · 正在并行征询 %s…", joined)
		}
		return fmt.Sprintf("⇄ 协同总线 · 正在征询 %s…", joined)
	}
	joined := strings.Join(names, ", ")
	if len(names) > 1 {
		return fmt.Sprintf("⇄ Mesh Bus · Consulting %s in parallel…", joined)
	}
	return fmt.Sprintf("⇄ Mesh Bus · Consulting %s…", joined)
}

func formatPeerBusyLine(locale, role string) string {
	name := peerDisplayName(role, locale)
	if locale == "zh-CN" {
		return fmt.Sprintf("⚠ %s 正忙，已跳过", name)
	}
	return fmt.Sprintf("⚠ %s busy, skipped", name)
}

func formatPeerResultLine(locale, role, status, errMsg string, timedOut bool, elapsedMS int64) string {
	name := peerDisplayName(role, locale)
	sec := fmt.Sprintf("%.1fs", float64(elapsedMS)/1000.0)
	switch status {
	case "done":
		if locale == "zh-CN" {
			return fmt.Sprintf("✓ %s 已回执 (%s)", name, sec)
		}
		return fmt.Sprintf("✓ %s replied (%s)", name, sec)
	case "stopped":
		if locale == "zh-CN" {
			return fmt.Sprintf("⚠ %s 已停止 (%s)", name, sec)
		}
		return fmt.Sprintf("⚠ %s stopped (%s)", name, sec)
	default:
		reason := truncateUTF8(strings.TrimSpace(errMsg), 140)
		if timedOut {
			if locale == "zh-CN" {
				return fmt.Sprintf("⚠ %s 响应超时 (%s): %s", name, sec, reason)
			}
			return fmt.Sprintf("⚠ %s timed out (%s): %s", name, sec, reason)
		}
		if locale == "zh-CN" {
			return fmt.Sprintf("⚠ %s 失败 (%s): %s", name, sec, reason)
		}
		return fmt.Sprintf("⚠ %s failed (%s): %s", name, sec, reason)
	}
}

func (sess *peerBridgeSession) setCallerTrace(execID string, fn func(string)) {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	sess.callerExecID = execID
	sess.onCallerTrace = fn
	sess.mu.Unlock()
}

func (sess *peerBridgeSession) emitCallerTrace(line string) {
	if sess == nil || line == "" {
		return
	}
	sess.mu.Lock()
	execID := sess.callerExecID
	fn := sess.onCallerTrace
	sess.mu.Unlock()
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	if fn != nil {
		fn(line)
	}
	if sess.sse != nil {
		payload := map[string]any{
			"role":      sess.callerRole,
			"chunk":     line,
			"reasoning": true,
		}
		if execID != "" {
			payload["exec_id"] = execID
		}
		sess.sse.send("delta", payload)
	}
}

func (a *webApp) lookupPeerBridge(provided string) *peerBridgeSession {
	if len(provided) != 64 {
		return nil
	}
	a.studio.mu.RLock()
	sess := a.studio.peerBridges[provided]
	a.studio.mu.RUnlock()
	return sess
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
	if sess == nil {
		http.Error(w, "expired or invalid peer bridge token", http.StatusUnauthorized)
		return
	}
	var in struct {
		To   string `json:"to"`
		Task string `json:"task"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	replies, code, derr := sess.dispatchPeers(r.Context(), in.To, in.Task)
	if derr != nil {
		http.Error(w, derr.Error(), code)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "replies": replies})
}

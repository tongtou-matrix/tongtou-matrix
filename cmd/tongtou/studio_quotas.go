package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type routeQuotaInfo struct {
	Route       string `json:"route"`
	BadgeZH     string `json:"badge_zh"`
	BadgeEN     string `json:"badge_en"`
	DetailZH    string `json:"detail_zh,omitempty"`
	DetailEN    string `json:"detail_en,omitempty"`
	UsedPctMax  int    `json:"used_pct_max"` // highest bucket used% for green/warn/danger coloring
	Source      string `json:"source"`       // "local_snapshot" | "balance_api" | "not_queried" | "ratelimit_header" | "session_meter"
	UsageSource string `json:"usage_source,omitempty"`
}

type providerRuntimeUsage struct {
	SessionTokens int
	RemainingReqs string
	BalanceText   string
	BalanceAt     time.Time
}

func formatResetCountdown(sec int64) string {
	if sec <= 0 {
		return ""
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	if d > 0 {
		return fmt.Sprintf("%dd%dh", d, h)
	}
	if h > 0 {
		return fmt.Sprintf("%dh%dm", h, m)
	}
	return fmt.Sprintf("%dm", max(1, int(m)))
}

func readTailBytes(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size := info.Size()
	offset := int64(0)
	if size > maxBytes {
		offset = size - maxBytes
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func agyCacheSnapshotPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("LOCALAPPDATA"); appData != "" {
			return filepath.Join(appData, "agy-usage", "quota_snapshots.jsonl")
		}
	}
	return filepath.Join(home, ".cache", "agy-usage", "quota_snapshots.jsonl")
}

// readAGYLocalQuota reads the read-only local statusline snapshot written by agy-usage (if installed).
func readAGYLocalQuota() (agyInfo *routeQuotaInfo, agyClaudeInfo *routeQuotaInfo) {
	p := agyCacheSnapshotPath()
	if p == "" {
		return nil, nil
	}
	raw, err := readTailBytes(p, 16<<10)
	if err != nil || len(raw) == 0 {
		return nil, nil
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		ln := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var snap struct {
			Quota map[string]struct {
				RemainingFraction *float64 `json:"remaining_fraction"`
				ResetInSeconds    int64    `json:"reset_in_seconds"`
			} `json:"quota"`
		}
		if json.Unmarshal([]byte(ln), &snap) != nil || len(snap.Quota) == 0 {
			continue
		}
		usedPct := func(key string) (int, string, bool) {
			b, ok := snap.Quota[key]
			if !ok || b.RemainingFraction == nil || *b.RemainingFraction < 0 || *b.RemainingFraction > 1 {
				return 0, "", false
			}
			u := int(math.Round((1.0 - *b.RemainingFraction) * 100))
			u = max(0, min(100, u))
			return u, formatResetCountdown(b.ResetInSeconds), true
		}
		g5, g5Rst, okG5 := usedPct("gemini-5h")
		gw, gwRst, okGW := usedPct("gemini-weekly")
		c5, c5Rst, okC5 := usedPct("3p-5h")
		cw, cwRst, okCW := usedPct("3p-weekly")

		pctText := func(pct int, available bool) (string, string) {
			if !available {
				return "未知", "unknown"
			}
			text := fmt.Sprintf("%d%%", pct)
			return text, text
		}
		resetText := func(reset string) (string, string) {
			if reset == "" {
				return "", ""
			}
			return " (" + reset + "重置)", " (resets " + reset + ")"
		}
		g5ZH, g5EN := pctText(g5, okG5)
		gwZH, gwEN := pctText(gw, okGW)
		c5ZH, c5EN := pctText(c5, okC5)
		cwZH, cwEN := pctText(cw, okCW)
		g5RZH, g5REN := resetText(g5Rst)
		gwRZH, gwREN := resetText(gwRst)
		c5RZH, c5REN := resetText(c5Rst)
		cwRZH, cwREN := resetText(cwRst)

		if okG5 || okGW {
			zh := fmt.Sprintf("G5h 已用 %s · G周 %s", g5ZH, gwZH)
			en := fmt.Sprintf("G5h %s · GWk %s", g5EN, gwEN)
			if okCW {
				zh += fmt.Sprintf(" | C周 %s", cwZH)
				en += fmt.Sprintf(" | CWk %s", cwEN)
			}
			detZH := fmt.Sprintf("AGY 实时四桶额度：Gemini 5h 已用 %s%s · Gemini 周 已用 %s%s · 内置 Claude 5h 已用 %s%s · 内置 Claude 周 已用 %s%s",
				g5ZH, g5RZH, gwZH, gwRZH, c5ZH, c5RZH, cwZH, cwRZH)
			detEN := fmt.Sprintf("AGY 4-Bucket Quota: Gemini 5h %s%s · Gemini Wk %s%s · Built-in Claude 5h %s%s · Claude Wk %s%s",
				g5EN, g5REN, gwEN, gwREN, c5EN, c5REN, cwEN, cwREN)
			agyInfo = &routeQuotaInfo{
				Route: "cli:agy", BadgeZH: zh, BadgeEN: en,
				DetailZH: detZH, DetailEN: detEN,
				UsedPctMax: max(g5, gw), Source: "local_snapshot",
			}
		}
		if okC5 || okCW {
			zh := fmt.Sprintf("C5h 已用 %s · C周 %s", c5ZH, cwZH)
			en := fmt.Sprintf("C5h %s · CWk %s", c5EN, cwEN)
			detZH := fmt.Sprintf("AGY 内置 Claude 专席额度：5h窗口 已用 %s%s · 周额度 已用 %s%s", c5ZH, c5RZH, cwZH, cwRZH)
			detEN := fmt.Sprintf("AGY Built-in Claude Quota: 5h %s%s · Weekly %s%s", c5EN, c5REN, cwEN, cwREN)
			agyClaudeInfo = &routeQuotaInfo{
				Route: "cli:agy-claude", BadgeZH: zh, BadgeEN: en,
				DetailZH: detZH, DetailEN: detEN,
				UsedPctMax: max(c5, cw), Source: "local_snapshot",
			}
		}
		return agyInfo, agyClaudeInfo
	}
	return nil, nil
}

func newestCodexSessionFile() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	root := filepath.Join(home, ".codex", "sessions")
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return ""
	}
	var newestPath string
	var newestMod time.Time
	cutoff := time.Now().Add(-14 * 24 * time.Hour)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		st, serr := d.Info()
		if serr == nil && st.ModTime().After(cutoff) && st.ModTime().After(newestMod) {
			newestMod = st.ModTime()
			newestPath = path
		}
		return nil
	})
	return newestPath
}

// readCodexLocalQuota parses the read-only rate_limits event recorded by Codex CLI in ~/.codex/sessions.
func readCodexLocalQuota() *routeQuotaInfo {
	p := newestCodexSessionFile()
	if p == "" {
		return nil
	}
	raw, err := readTailBytes(p, 48<<10)
	if err != nil || len(raw) == 0 {
		return nil
	}
	type bucket struct {
		UsedPercent   float64 `json:"used_percent"`
		WindowMinutes int     `json:"window_minutes"`
		ResetsAt      int64   `json:"resets_at"`
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	nowUnix := time.Now().Unix()
	for i := len(lines) - 1; i >= 0; i-- {
		ln := lines[i]
		if !strings.Contains(ln, `"rate_limits"`) {
			continue
		}
		var ev struct {
			Payload struct {
				RateLimits *struct {
					Primary   *bucket `json:"primary"`
					Secondary *bucket `json:"secondary"`
					PlanType  string  `json:"plan_type"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(ln), &ev) != nil || ev.Payload.RateLimits == nil || ev.Payload.RateLimits.Primary == nil {
			continue
		}
		rl := ev.Payload.RateLimits
		winLabel := func(mins int, zh bool) string {
			if mins >= 10000 {
				if zh {
					return "周"
				}
				return "Wk"
			}
			if mins >= 240 && mins <= 360 {
				return "5h"
			}
			return fmt.Sprintf("%dm", mins)
		}
		pUsed := int(math.Round(rl.Primary.UsedPercent))
		pRst := formatResetCountdown(rl.Primary.ResetsAt - nowUnix)
		zh := fmt.Sprintf("%s 已用 %d%%", winLabel(rl.Primary.WindowMinutes, true), pUsed)
		en := fmt.Sprintf("%s %d%%", winLabel(rl.Primary.WindowMinutes, false), pUsed)
		maxUsed := pUsed
		detZH := fmt.Sprintf("Codex 官方额度：%s窗口 已用 %d%% (%s重置)", winLabel(rl.Primary.WindowMinutes, true), pUsed, pRst)
		detEN := fmt.Sprintf("Codex Quota: %s used %d%% (resets %s)", winLabel(rl.Primary.WindowMinutes, false), pUsed, pRst)
		if rl.Secondary != nil {
			sUsed := int(math.Round(rl.Secondary.UsedPercent))
			zh += fmt.Sprintf(" · %s %d%%", winLabel(rl.Secondary.WindowMinutes, true), sUsed)
			en += fmt.Sprintf(" · %s %d%%", winLabel(rl.Secondary.WindowMinutes, false), sUsed)
			maxUsed = max(maxUsed, sUsed)
		}
		return &routeQuotaInfo{
			Route: "cli:codex", BadgeZH: zh, BadgeEN: en,
			DetailZH: detZH, DetailEN: detEN,
			UsedPctMax: maxUsed, Source: "local_snapshot",
		}
	}
	return nil
}

func (s *studioState) recordHTTPQuotaHeaders(providerName string, h http.Header, approxTokens int) {
	rem := strings.TrimSpace(h.Get("x-ratelimit-remaining-requests"))
	if rem == "" {
		rem = strings.TrimSpace(h.Get("anthropic-ratelimit-requests-remaining"))
	}
	s.mu.Lock()
	if s.usage == nil {
		s.usage = make(map[string]providerRuntimeUsage)
	}
	u := s.usage[providerName]
	u.SessionTokens += max(0, approxTokens)
	if rem != "" {
		u.RemainingReqs = rem
	}
	s.usage[providerName] = u
	s.mu.Unlock()
}

// quotaBalanceQuery is the only official balance dial used by GET /api/v1/quotas.
// The default handler calls it only after an explicit user request.
var quotaBalanceQuery = func(a *webApp, providerName, endpoint, key string) string {
	return a.queryOfficialAPIBalance(providerName, endpoint, key)
}

func (a *webApp) queryOfficialAPIBalance(providerName, endpoint, key string) string {
	if key == "" {
		return ""
	}
	a.studio.mu.RLock()
	cached := a.studio.usage[providerName]
	a.studio.mu.RUnlock()
	if cached.BalanceText != "" && time.Since(cached.BalanceAt) < 90*time.Second {
		return cached.BalanceText
	}
	client, err := adapter.NewHardenedGatewayClient(endpoint, false, a.listenAddr)
	if err != nil {
		return ""
	}
	client.Timeout = 2500 * time.Millisecond
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != 200 {
		if resp != nil {
			resp.Body.Close()
		}
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	resp.Body.Close()

	var label string
	if providerName == "deepseek" {
		var ds struct {
			BalanceInfos []struct {
				Currency     string `json:"currency"`
				TotalBalance string `json:"total_balance"`
			} `json:"balance_infos"`
		}
		if json.Unmarshal(raw, &ds) == nil && len(ds.BalanceInfos) > 0 && ds.BalanceInfos[0].TotalBalance != "" {
			sym := "¥"
			if ds.BalanceInfos[0].Currency == "USD" {
				sym = "$"
			}
			label = sym + ds.BalanceInfos[0].TotalBalance
		}
	} else if providerName == "kimi" {
		var km struct {
			Data struct {
				AvailableBalance float64 `json:"available_balance"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &km) == nil && km.Data.AvailableBalance > 0 {
			label = fmt.Sprintf("¥%.2f", km.Data.AvailableBalance)
		}
	}
	if label != "" {
		a.studio.mu.Lock()
		if a.studio.usage == nil {
			a.studio.usage = make(map[string]providerRuntimeUsage)
		}
		u := a.studio.usage[providerName]
		u.BalanceText = label
		u.BalanceAt = time.Now()
		a.studio.usage[providerName] = u
		a.studio.mu.Unlock()
	}
	return label
}

func (a *webApp) serveQuotas(w http.ResponseWriter, r *http.Request) {
	threadID := strings.TrimSpace(r.URL.Query().Get("thread_id"))
	refreshBalance := r.URL.Query().Get("refresh_balance") == "1" && strings.TrimSpace(r.Header.Get("X-Tongtou-User-Initiated")) == "1"
	var lc *threadLifecycle
	if threadID != "" {
		if th := a.studio.getThread(threadID); th != nil {
			lc = th.Lifecycle
		}
	}

	quotas := map[string]routeQuotaInfo{}
	if agyQ, agyClaudeQ := readAGYLocalQuota(); agyQ != nil || agyClaudeQ != nil {
		if agyQ != nil {
			quotas["cli:agy"] = *agyQ
		}
		if agyClaudeQ != nil {
			quotas["cli:agy-claude"] = *agyClaudeQ
		}
	}
	if codexQ := readCodexLocalQuota(); codexQ != nil {
		quotas["cli:codex"] = *codexQ
	}

	// Grok CLI neutral session context meter ("measured" | "estimated" | "unknown")
	quotas["cli:grok"] = buildGrokNeutralQuotaInfo(lc)

	// Local zero-key Ollama
	quotas["local:ollama"] = routeQuotaInfo{
		Route: "local:ollama", BadgeZH: "本机无限免额", BadgeEN: "Local Unlimited",
		DetailZH: "本机离线推理，零额度限制", DetailEN: "Local inference, zero quota limit",
		Source: "session_meter",
	}

	// Configured Subscriptions & APIs: live balance (DeepSeek/Kimi) + HTTP rate-limit headers + session tokens
	for _, m := range a.studio.models() {
		if strings.HasPrefix(m.Route, "custom:") {
			quotas[m.Route] = routeQuotaInfo{Route: m.Route, BadgeZH: "自定义网关直连", BadgeEN: "Direct custom gateway",
				DetailZH: m.Host, DetailEN: m.Host, Source: "custom_gateway"}
			continue
		}
		if m.Group != "subscription" && m.Group != "api" {
			continue
		}
		if !m.Ready {
			continue
		}
		p, ok := lookupStudioHTTPPreset(m.Name, a.studio)
		if !ok {
			continue
		}
		key, _, _ := a.studio.lookupKey(p)
		a.studio.mu.RLock()
		u := a.studio.usage[m.Name]
		a.studio.mu.RUnlock()

		bal := u.BalanceText
		balanceRoute := m.Route == "api:deepseek" || m.Route == "api:kimi"
		if balanceRoute && refreshBalance && key != "" {
			endpoint := "https://api.deepseek.com/user/balance"
			provider := "deepseek"
			if m.Route == "api:kimi" {
				endpoint = "https://api.moonshot.cn/v1/users/me/balance"
				provider = "kimi"
			}
			bal = quotaBalanceQuery(a, provider, endpoint, key)
		}

		var partsZH, partsEN []string
		if bal != "" {
			partsZH = append(partsZH, "余额 "+bal)
			partsEN = append(partsEN, "Bal "+bal)
		}
		if u.RemainingReqs != "" {
			if _, err := strconv.Atoi(u.RemainingReqs); err == nil {
				partsZH = append(partsZH, "余 "+u.RemainingReqs+"次")
				partsEN = append(partsEN, u.RemainingReqs+" reqs")
			}
		}
		if u.SessionTokens > 0 || len(partsZH) == 0 {
			kTok := fmt.Sprintf("%.1fk tok", float64(u.SessionTokens)/1000.0)
			partsZH = append(partsZH, "本轮 "+kTok)
			partsEN = append(partsEN, kTok)
		}
		src := "session_meter"
		if bal != "" {
			src = "balance_api"
		} else if balanceRoute && !refreshBalance {
			src = "not_queried"
		} else if u.RemainingReqs != "" {
			src = "ratelimit_header"
		}
		detailZH, detailEN := m.Label+" 实时用量与窗口状态", m.Label+" live usage & rate-limit status"
		if src == "not_queried" {
			detailZH, detailEN = m.Label+" 余额未查询", m.Label+" balance not queried"
		}
		quotas[m.Route] = routeQuotaInfo{
			Route:    m.Route,
			BadgeZH:  strings.Join(partsZH, " · "),
			BadgeEN:  strings.Join(partsEN, " · "),
			DetailZH: detailZH,
			DetailEN: detailEN,
			Source:   src,
		}
	}

	leadCtxPct := 0
	if lc != nil {
		leadCtxPct = lc.LeadPct
	}
	reply := map[string]any{
		"lead_ctx_pct": leadCtxPct,
		"quotas":       quotas,
	}
	if lc != nil {
		reply["lifecycle"] = lc
	}
	jsonReply(w, reply)
}

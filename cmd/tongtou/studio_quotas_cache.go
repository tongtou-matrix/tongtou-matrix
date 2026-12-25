package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

const balanceCacheTTL = 90 * time.Second

var newQuotaHTTPClient = func(endpoint, listenAddr string) (*http.Client, error) {
	return adapter.NewHardenedGatewayClient(endpoint, false, listenAddr)
}

func balanceKeyHash(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func (s *studioState) rotateCredLocked(name string) {
	if s.usage == nil {
		s.usage = make(map[string]providerRuntimeUsage)
	}
	u := s.usage[name]
	u.CredGen++
	u.BalanceText = ""
	u.BalanceAt = time.Time{}
	u.BalanceKeyHash = ""
	u.BalanceFailed = false
	u.BalanceValid = false
	s.usage[name] = u
}

func (s *studioState) beginBalanceQueryLocked(name string) (uint64, uint64, string) {
	if s.usage == nil {
		s.usage = make(map[string]providerRuntimeUsage)
	}
	u := s.usage[name]
	u.RefreshSeq++
	s.usage[name] = u
	return u.CredGen, u.RefreshSeq, balanceKeyHash(s.balanceKeyLocked(name))
}

func (s *studioState) balanceKeyLocked(name string) string {
	if c, ok := s.creds[name]; ok && strings.TrimSpace(c.apiKey) != "" {
		return strings.TrimSpace(c.apiKey)
	}
	p, ok := adapter.LookupOpenAICompatPreset(name)
	if !ok || p.APIKeyEnv == "" {
		return ""
	}
	v, exists := os.LookupEnv(p.APIKeyEnv)
	if !exists {
		return ""
	}
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v, " \t\n\r") {
		return ""
	}
	return v
}

func (a *webApp) queryOfficialAPIBalance(providerName, endpoint string) (bool, providerRuntimeUsage) {
	a.studio.mu.Lock()
	key := a.studio.balanceKeyLocked(providerName)
	credGen, reqSeq, sent := a.studio.beginBalanceQueryLocked(providerName)
	a.studio.mu.Unlock()
	fail := func() (bool, providerRuntimeUsage) {
		return a.finishBalance(providerName, credGen, reqSeq, sent, "", false)
	}
	if key == "" || sent == "" {
		return fail()
	}
	client, err := newQuotaHTTPClient(endpoint, a.listenAddr)
	if err != nil {
		return fail()
	}
	client.Timeout = 2500 * time.Millisecond
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return fail()
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return fail()
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 8193))
	resp.Body.Close()
	if readErr != nil || len(raw) > 8192 {
		return fail()
	}
	label, ok := parseOfficialBalance(providerName, raw)
	if !ok {
		return fail()
	}
	return a.finishBalance(providerName, credGen, reqSeq, sent, label, true)
}

func (a *webApp) finishBalance(name string, credGen, reqSeq uint64, sent, label string, ok bool) (bool, providerRuntimeUsage) {
	a.studio.mu.Lock()
	defer a.studio.mu.Unlock()
	if a.studio.usage == nil {
		a.studio.usage = make(map[string]providerRuntimeUsage)
	}
	u := a.studio.usage[name]
	if u.CredGen != credGen || u.RefreshSeq != reqSeq || balanceKeyHash(a.studio.balanceKeyLocked(name)) != sent {
		return false, providerRuntimeUsage{CredGen: credGen, RefreshSeq: reqSeq, BalanceKeyHash: sent}
	}
	u.BalanceKeyHash = sent
	u.BalanceAt = time.Now()
	if !ok {
		u.BalanceText = ""
		u.BalanceFailed = true
		u.BalanceValid = false
	} else {
		u.BalanceText = label
		u.BalanceFailed = false
		u.BalanceValid = true
	}
	a.studio.usage[name] = u
	return true, u
}

func parseOfficialBalance(provider string, raw []byte) (string, bool) {
	switch provider {
	case "deepseek":
		var ds struct {
			BalanceInfos []struct {
				Currency     string `json:"currency"`
				TotalBalance string `json:"total_balance"`
			} `json:"balance_infos"`
		}
		if json.Unmarshal(raw, &ds) != nil || len(ds.BalanceInfos) == 0 || ds.BalanceInfos[0].TotalBalance == "" {
			return "", false
		}
		sym := "¥"
		if ds.BalanceInfos[0].Currency == "USD" {
			sym = "$"
		}
		return sym + ds.BalanceInfos[0].TotalBalance, true
	case "kimi":
		var km struct {
			Data struct {
				AvailableBalance *float64 `json:"available_balance"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &km) != nil || km.Data.AvailableBalance == nil {
			return "", false
		}
		return fmt.Sprintf("¥%.2f", *km.Data.AvailableBalance), true
	default:
		return "", false
	}
}

func (a *webApp) balanceQuota(m studioModel, key string, u providerRuntimeUsage, refresh bool) routeQuotaInfo {
	hash := balanceKeyHash(key)
	provider, endpoint := "deepseek", "https://api.deepseek.com/user/balance"
	if m.Route == "api:kimi" {
		provider, endpoint = "kimi", "https://api.moonshot.cn/v1/users/me/balance"
	}
	srcOverride := ""
	if refresh {
		wrote, snap := a.queryOfficialAPIBalance(provider, endpoint)
		switch {
		case !wrote:
			srcOverride = "not_queried"
			u.BalanceText = ""
			u.BalanceValid = false
		case snap.BalanceValid && !snap.BalanceFailed && snap.BalanceText != "":
			srcOverride = "balance_api"
			u = snap
		case snap.BalanceFailed:
			srcOverride = "balance_failed"
			u = snap
			u.BalanceText = ""
		default:
			srcOverride = "not_queried"
		}
	}
	text, src := cachedBalanceView(u, hash, time.Now())
	if srcOverride != "" {
		src = srcOverride
		if src != "balance_api" {
			text = ""
		} else {
			text = u.BalanceText
		}
	}
	var partsZH, partsEN []string
	if text != "" {
		labelZH, labelEN := "余额 ", "Bal "
		if src == "balance_api_cached" {
			labelZH, labelEN = "缓存余额 ", "Cached bal "
		}
		partsZH = append(partsZH, labelZH+text)
		partsEN = append(partsEN, labelEN+text)
	}
	if u.RemainingReqs != "" {
		if _, err := fmt.Sscanf(u.RemainingReqs, "%d", new(int)); err == nil {
			partsZH = append(partsZH, "余 "+u.RemainingReqs+"次")
			partsEN = append(partsEN, u.RemainingReqs+" reqs")
		}
	}
	if u.SessionTokens > 0 || len(partsZH) == 0 {
		kTok := fmt.Sprintf("%.1fk tok", float64(u.SessionTokens)/1000.0)
		partsZH = append(partsZH, "本轮 "+kTok)
		partsEN = append(partsEN, kTok)
	}
	detailZH, detailEN := balanceDetail(m.Label, src)
	info := routeQuotaInfo{
		Route: m.Route, BadgeZH: strings.Join(partsZH, " · "), BadgeEN: strings.Join(partsEN, " · "),
		DetailZH: detailZH, DetailEN: detailEN, Source: src,
	}
	if src == "balance_api" || src == "balance_api_cached" {
		info.SampledAt = u.BalanceAt.UTC().Format(time.RFC3339)
	}
	return info
}

func cachedBalanceView(u providerRuntimeUsage, hash string, now time.Time) (string, string) {
	if hash == "" || u.BalanceKeyHash != hash {
		return "", "not_queried"
	}
	if u.BalanceFailed || !u.BalanceValid {
		return "", "balance_failed"
	}
	if u.BalanceAt.IsZero() || now.Sub(u.BalanceAt) >= balanceCacheTTL {
		return "", "expired"
	}
	return u.BalanceText, "balance_api_cached"
}

func balanceDetail(label, src string) (string, string) {
	switch src {
	case "balance_api":
		return label + " 已采样余额", label + " sampled balance"
	case "balance_api_cached":
		return label + " 缓存余额", label + " cached balance"
	case "expired":
		return label + " 余额已过期", label + " balance expired"
	case "balance_failed":
		return label + " 余额查询失败", label + " balance query failed"
	default:
		return label + " 余额未查询", label + " balance not queried"
	}
}

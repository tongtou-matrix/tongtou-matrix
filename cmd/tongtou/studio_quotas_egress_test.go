package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestQuotaDefaultRefreshDoesNotEgress(t *testing.T) {
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "fixture-ds-key")
	t.Setenv("TONGTOU_KIMI_API_KEY", "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"balance_infos":[{"currency":"USD","total_balance":"1.00"}]}`)
	}))
	t.Cleanup(srv.Close)
	old := quotaBalanceQuery
	t.Cleanup(func() { quotaBalanceQuery = old })
	quotaBalanceQuery = func(_ *webApp, providerName, endpoint, key string) string {
		if providerName != "deepseek" || endpoint != "https://api.deepseek.com/user/balance" || key != "fixture-ds-key" {
			t.Errorf("dial %s %s", providerName, endpoint)
		}
		resp, err := http.Get(srv.URL + "/user/balance")
		if err != nil {
			t.Errorf("local balance: %v", err)
			return ""
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return "$1.00"
	}
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	get := func(rawURL string, header string) routeQuotaInfo {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		if header != "" {
			req.Header.Set("X-Tongtou-User-Initiated", header)
		}
		signTestRequest(app, req)
		rec := httptest.NewRecorder()
		app.handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", rawURL, rec.Code, rec.Body.String())
		}
		var body struct {
			Quotas map[string]routeQuotaInfo `json:"quotas"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		q, ok := body.Quotas["api:deepseek"]
		if !ok {
			t.Fatalf("missing deepseek quota: %s", rec.Body.String())
		}
		return q
	}
	origin := "http://127.0.0.1/api/v1/quotas"
	q := get(origin, "")
	if hits.Load() != 0 || q.Source != "not_queried" || !strings.Contains(q.DetailZH, "余额未查询") || !strings.Contains(q.DetailEN, "balance not queried") {
		t.Fatalf("default hits=%d quota=%+v", hits.Load(), q)
	}
	q = get(origin+"?refresh_balance=1", "")
	if hits.Load() != 0 || q.Source != "not_queried" {
		t.Fatalf("query without header hits=%d source=%s", hits.Load(), q.Source)
	}
	q = get(origin, "1")
	if hits.Load() != 0 || q.Source != "not_queried" {
		t.Fatalf("header without query hits=%d source=%s", hits.Load(), q.Source)
	}
	q = get(origin+"?refresh_balance=1", "true")
	if hits.Load() != 0 || q.Source != "not_queried" {
		t.Fatalf("wrong header hits=%d source=%s", hits.Load(), q.Source)
	}
	q = get(origin+"?refresh_balance=1", "1")
	if hits.Load() != 1 || q.Source != "balance_api" || !strings.Contains(q.BadgeZH, "$1.00") {
		t.Fatalf("confirmed hits=%d quota=%+v", hits.Load(), q)
	}
	q = get(origin, "")
	if hits.Load() != 1 || q.Source != "not_queried" {
		t.Fatalf("follow-up hits=%d source=%s", hits.Load(), q.Source)
	}
}

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQuotaCacheDoesNotCrossAccountsOrRefreshSilently(t *testing.T) {
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "acct-a")
	t.Setenv("TONGTOU_KIMI_API_KEY", "")
	var hits atomic.Int32
	var body atomic.Value
	body.Store(`{"balance_infos":[{"currency":"USD","total_balance":"1.25"}]}`)
	oldClient := newQuotaHTTPClient
	t.Cleanup(func() { newQuotaHTTPClient = oldClient })
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			payload, _ := body.Load().(string)
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(payload)),
				Request:    r,
			}, nil
		})}, nil
	}
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	get := func(rawURL, header string) routeQuotaInfo {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		if header != "" {
			req.Header.Set("X-Tongtou-User-Initiated", header)
		}
		signTestRequest(app, req)
		rec := httptest.NewRecorder()
		app.handler().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s %d %s", rawURL, rec.Code, rec.Body.String())
		}
		var parsed struct {
			Quotas map[string]routeQuotaInfo `json:"quotas"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &parsed) != nil {
			t.Fatal(rec.Body.String())
		}
		return parsed.Quotas["api:deepseek"]
	}
	origin := "http://127.0.0.1/api/v1/quotas"
	q := get(origin, "")
	if hits.Load() != 0 || q.Source != "not_queried" || strings.Contains(q.BadgeZH, "1.25") || strings.Contains(q.DetailZH, "实时") {
		t.Fatalf("default %+v hits=%d", q, hits.Load())
	}
	if get(origin+"?refresh_balance=1", "").Source != "not_queried" || hits.Load() != 0 {
		t.Fatal("header missing")
	}
	if get(origin, "1").Source != "not_queried" || hits.Load() != 0 {
		t.Fatal("query missing")
	}
	q = get(origin+"?refresh_balance=1", "1")
	if hits.Load() != 1 || q.Source != "balance_api" || !strings.Contains(q.BadgeZH, "$1.25") || q.SampledAt == "" || strings.Contains(q.DetailZH, "实时") {
		t.Fatalf("fresh %+v", q)
	}
	q = get(origin, "")
	if hits.Load() != 1 || q.Source != "balance_api_cached" || !strings.Contains(q.DetailZH, "缓存余额") || !strings.Contains(q.BadgeZH, "$1.25") {
		t.Fatalf("cache %+v hits=%d", q, hits.Load())
	}
	app.studio.mu.Lock()
	u := app.studio.usage["deepseek"]
	u.BalanceAt = time.Now().Add(-91 * time.Second)
	app.studio.usage["deepseek"] = u
	app.studio.mu.Unlock()
	q = get(origin, "")
	if hits.Load() != 1 || q.Source != "expired" || strings.Contains(q.BadgeZH, "1.25") {
		t.Fatalf("expired %+v", q)
	}
	body.Store(`{"balance_infos":[{"currency":"USD","total_balance":"0.00"}]}`)
	q = get(origin+"?refresh_balance=1", "1")
	if hits.Load() != 2 || q.Source != "balance_api" || !strings.Contains(q.BadgeZH, "$0.00") {
		t.Fatalf("zero %+v hits=%d", q, hits.Load())
	}
	if err := app.studio.setKey("deepseek", "acct-b", "", false); err != nil {
		t.Fatal(err)
	}
	q = get(origin, "")
	if hits.Load() != 2 || q.Source != "not_queried" || strings.Contains(q.BadgeZH, "0.00") {
		t.Fatalf("switched %+v", q)
	}
	body.Store(`{"balance_infos":[{"currency":"USD","total_balance":"9.00"}]}`)
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			if err := app.studio.setKey("deepseek", "acct-c", "", false); err != nil {
				t.Errorf("swap %v", err)
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"balance_infos":[{"currency":"USD","total_balance":"9.00"}]}`)), Request: r}, nil
		})}, nil
	}
	q = get(origin+"?refresh_balance=1", "1")
	if strings.Contains(q.BadgeZH, "9.00") || q.Source == "balance_api" {
		t.Fatalf("late %+v", q)
	}
	app.studio.clearKey("deepseek")
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "acct-env")
	q = get(origin, "")
	if strings.Contains(q.BadgeZH, "9.00") || q.Source == "balance_api_cached" {
		t.Fatalf("env %+v", q)
	}
	t.Setenv("TONGTOU_KIMI_API_KEY", "kimi-a")
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			if strings.Contains(r.URL.Host, "moonshot") {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"available_balance":0}}`)), Request: r}, nil
			}
			return &http.Response{StatusCode: 500, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("no")), Request: r}, nil
		})}, nil
	}
	before := hits.Load()
	req := httptest.NewRequest(http.MethodGet, origin+"?refresh_balance=1", nil)
	req.Header.Set("X-Tongtou-User-Initiated", "1")
	signTestRequest(app, req)
	rec := httptest.NewRecorder()
	app.handler().ServeHTTP(rec, req)
	var parsed struct {
		Quotas map[string]routeQuotaInfo `json:"quotas"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &parsed) != nil {
		t.Fatal(rec.Body.String())
	}
	ds, km := parsed.Quotas["api:deepseek"], parsed.Quotas["api:kimi"]
	if ds.Source != "balance_failed" || strings.Contains(ds.BadgeZH, "$") || km.Source != "balance_api" || !strings.Contains(km.BadgeZH, "¥0.00") {
		t.Fatalf("ds=%+v kimi=%+v", ds, km)
	}
	if hits.Load() < before+2 {
		t.Fatalf("hits %d", hits.Load())
	}
	failed := get(origin, "")
	if failed.Source != "balance_failed" || strings.Contains(failed.BadgeZH, "0.00") || strings.Contains(failed.BadgeZH, "1.25") {
		t.Fatalf("failed sticks %+v", failed)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type errReadCloser struct{}

func (errReadCloser) Read([]byte) (int, error) { return 0, errors.New("read") }
func (errReadCloser) Close() error             { return nil }

type quotaGate struct {
	ready chan struct{}
	goOn  chan struct{}
	code  int
	body  string
	bad   bool
	huge  bool
}

func TestQuotaGenerationOrderAndTruncation(t *testing.T) {
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "acct-a")
	t.Setenv("TONGTOU_KIMI_API_KEY", "")
	var mu sync.Mutex
	var planned []*quotaGate
	oldClient := newQuotaHTTPClient
	t.Cleanup(func() { newQuotaHTTPClient = oldClient })
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			g := planned[0]
			planned = planned[1:]
			mu.Unlock()
			close(g.ready)
			<-g.goOn
			if g.bad {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: errReadCloser{}, Request: r}, nil
			}
			body := g.body
			if g.huge {
				body = `{"balance_infos":[{"currency":"USD","total_balance":"1.00"}]}` + strings.Repeat(" ", 8200)
			}
			code := g.code
			if code == 0 {
				code = 200
			}
			return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})}, nil
	}
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://127.0.0.1/api/v1/quotas"
	get := func(raw, header string) routeQuotaInfo {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, raw, nil)
		if header != "" {
			req.Header.Set("X-Tongtou-User-Initiated", header)
		}
		signTestRequest(app, req)
		rec := httptest.NewRecorder()
		app.handler().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s %d %s", raw, rec.Code, rec.Body.String())
		}
		var parsed struct {
			Quotas map[string]routeQuotaInfo `json:"quotas"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &parsed) != nil {
			t.Fatal(rec.Body.String())
		}
		return parsed.Quotas["api:deepseek"]
	}
	start := func(g *quotaGate) <-chan routeQuotaInfo {
		t.Helper()
		g.ready, g.goOn = make(chan struct{}), make(chan struct{})
		mu.Lock()
		planned = append(planned, g)
		mu.Unlock()
		done := make(chan routeQuotaInfo, 1)
		go func() { done <- get(origin+"?refresh_balance=1", "1") }()
		<-g.ready
		return done
	}
	finish := func(g *quotaGate, done <-chan routeQuotaInfo) routeQuotaInfo {
		t.Helper()
		close(g.goOn)
		return <-done
	}
	g := &quotaGate{body: `{"balance_infos":[{"currency":"USD","total_balance":"9.00"}]}`}
	done := start(g)
	if err := app.studio.setKey("deepseek", "acct-b", "", false); err != nil {
		t.Fatal(err)
	}
	if err := app.studio.setKey("deepseek", "acct-a", "", false); err != nil {
		t.Fatal(err)
	}
	q := finish(g, done)
	if strings.Contains(q.BadgeZH, "9.00") || q.Source == "balance_api" || q.Source == "balance_api_cached" {
		t.Fatalf("A-B-A %+v", q)
	}
	if err := app.studio.setKey("deepseek", "acct-a", "", false); err != nil {
		t.Fatal(err)
	}
	g = &quotaGate{body: `{"balance_infos":[{"currency":"USD","total_balance":"8.00"}]}`}
	done = start(g)
	app.studio.clearKey("deepseek")
	q = finish(g, done)
	if strings.Contains(q.BadgeZH, "8.00") || q.Source == "balance_api" || q.Source == "balance_api_cached" {
		t.Fatalf("env fallback %+v", q)
	}
	oldFail := &quotaGate{code: 500, body: "no"}
	newOK := &quotaGate{body: `{"balance_infos":[{"currency":"USD","total_balance":"4.00"}]}`}
	d1 := start(oldFail)
	d2 := start(newOK)
	q2 := finish(newOK, d2)
	q1 := finish(oldFail, d1)
	if q2.Source != "balance_api" || !strings.Contains(q2.BadgeZH, "$4.00") || q1.Source == "balance_api" || strings.Contains(q1.BadgeZH, "4.00") {
		t.Fatalf("old fail q1=%+v q2=%+v", q1, q2)
	}
	if cached := get(origin, ""); cached.Source != "balance_api_cached" || !strings.Contains(cached.BadgeZH, "$4.00") {
		t.Fatalf("kept success %+v", cached)
	}
	oldOK := &quotaGate{body: `{"balance_infos":[{"currency":"USD","total_balance":"3.00"}]}`}
	newFail := &quotaGate{code: 500, body: "no"}
	d1 = start(oldOK)
	d2 = start(newFail)
	q2 = finish(newFail, d2)
	q1 = finish(oldOK, d1)
	if q2.Source != "balance_failed" || strings.Contains(q2.BadgeZH, "3.00") || q1.Source == "balance_api" || strings.Contains(q1.BadgeZH, "3.00") {
		t.Fatalf("old success q1=%+v q2=%+v", q1, q2)
	}
	if cached := get(origin, ""); cached.Source != "balance_failed" || strings.Contains(cached.BadgeZH, "3.00") || strings.Contains(cached.BadgeZH, "4.00") {
		t.Fatalf("kept failure %+v", cached)
	}
	bad := &quotaGate{bad: true}
	q = finish(bad, start(bad))
	if q.Source != "balance_failed" {
		t.Fatalf("read %+v", q)
	}
	huge := &quotaGate{huge: true}
	q = finish(huge, start(huge))
	if q.Source != "balance_failed" || strings.Contains(q.BadgeZH, "1.00") {
		t.Fatalf("truncated %+v", q)
	}
}

func TestQuotaSendsKeyReadUnderTheSameLock(t *testing.T) {
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "")
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = app.studio.setKey("deepseek", "acct-a", "", false); err != nil {
		t.Fatal(err)
	}
	var auth atomic.Value
	oldClient := newQuotaHTTPClient
	t.Cleanup(func() { newQuotaHTTPClient = oldClient })
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			auth.Store(r.Header.Get("Authorization"))
			body := `{"balance_infos":[{"currency":"USD","total_balance":"2.00"}]}`
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})}, nil
	}
	app.studio.mu.RLock()
	stale := app.studio.balanceKeyLocked("deepseek")
	app.studio.mu.RUnlock()
	if stale != "acct-a" {
		t.Fatal(stale)
	}
	if err = app.studio.setKey("deepseek", "acct-b", "", false); err != nil {
		t.Fatal(err)
	}
	wrote, snap := app.queryOfficialAPIBalance("deepseek", "https://api.deepseek.com/user/balance")
	if !wrote || auth.Load() != "Bearer acct-b" || snap.BalanceKeyHash != balanceKeyHash("acct-b") || snap.BalanceKeyHash == balanceKeyHash("acct-a") || !strings.Contains(snap.BalanceText, "2.00") {
		t.Fatalf("wrote=%v auth=%v snap=%+v", wrote, auth.Load(), snap)
	}
}

func TestQuotaRefreshReturnsItsOwnSnapshot(t *testing.T) {
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "")
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = app.studio.setKey("deepseek", "acct-a", "", false); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var planned []*quotaGate
	oldClient := newQuotaHTTPClient
	t.Cleanup(func() { newQuotaHTTPClient = oldClient })
	newQuotaHTTPClient = func(string, string) (*http.Client, error) {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			g := planned[0]
			planned = planned[1:]
			mu.Unlock()
			close(g.ready)
			<-g.goOn
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(g.body)), Request: r}, nil
		})}, nil
	}
	start := func(body string) (*quotaGate, <-chan struct {
		wrote bool
		snap  providerRuntimeUsage
	}) {
		g := &quotaGate{body: body, ready: make(chan struct{}), goOn: make(chan struct{})}
		mu.Lock()
		planned = append(planned, g)
		mu.Unlock()
		done := make(chan struct {
			wrote bool
			snap  providerRuntimeUsage
		}, 1)
		go func() {
			wrote, snap := app.queryOfficialAPIBalance("deepseek", "https://api.deepseek.com/user/balance")
			done <- struct {
				wrote bool
				snap  providerRuntimeUsage
			}{wrote, snap}
		}()
		<-g.ready
		return g, done
	}
	g1, d1 := start(`{"balance_infos":[{"currency":"USD","total_balance":"1.25"}]}`)
	close(g1.goOn)
	first := <-d1
	g2, d2 := start(`{"balance_infos":[{"currency":"USD","total_balance":"9.00"}]}`)
	close(g2.goOn)
	second := <-d2
	if !first.wrote || !strings.Contains(first.snap.BalanceText, "1.25") || strings.Contains(first.snap.BalanceText, "9.00") {
		t.Fatalf("first %+v", first.snap)
	}
	if !second.wrote || !strings.Contains(second.snap.BalanceText, "9.00") {
		t.Fatalf("second %+v", second.snap)
	}
	app.studio.mu.RLock()
	live := app.studio.usage["deepseek"]
	app.studio.mu.RUnlock()
	if !strings.Contains(live.BalanceText, "9.00") || strings.Contains(first.snap.BalanceText, "9.00") {
		t.Fatalf("live %+v first %+v", live, first.snap)
	}
}

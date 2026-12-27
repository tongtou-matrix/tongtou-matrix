package main

import (
	"context"
	"net/http"
	"testing"
)

func domesticBriefApp(t *testing.T) *webApp {
	t.Helper()
	t.Setenv("TONGTOU_DISABLE_BRIEF_REVIEW", "0")
	t.Setenv("TONGTOU_DEEPSEEK_API_KEY", "fixture-ds")
	t.Setenv("TONGTOU_QWEN_API_KEY", "fixture-qw")
	t.Setenv("TONGTOU_GLM_API_KEY", "fixture-glm")
	t.Setenv("TONGTOU_MINIMAX_API_KEY", "fixture-mm")
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	app.briefs.reviewRunner = func(context.Context, briefSeatDispatch) (briefSeatResult, error) {
		return briefSeatResult{Summary: "independent note"}, nil
	}
	return app
}

func TestBriefDomesticProviders(t *testing.T) {
	app := domesticBriefApp(t)
	wantURL := map[string]string{"glm": "https://chatglm.cn/", "minimax": "https://www.minimaxi.com/"}
	w := recordBrief(app, briefRequest(app, http.MethodGet, "/providers", nil))
	data := briefObject(t, w)
	raw, _ := data["providers"].([]any)
	if len(raw) != 10 {
		t.Fatalf("provider count = %d", len(raw))
	}
	seen := map[string]bool{}
	for _, item := range raw {
		p := item.(map[string]any)
		id, _ := p["id"].(string)
		url, ok := wantURL[id]
		if !ok {
			continue
		}
		seen[id] = true
		if p["url"] != url || p["primary"] != false {
			t.Fatalf("official page %+v", p)
		}
		if _, allowed := validateBriefHomepageURL(url); !allowed {
			t.Fatalf("whitelist rejected %s", url)
		}
	}
	if len(seen) != len(wantURL) {
		t.Fatalf("missing domestic providers: %+v", seen)
	}
	wantRoute := map[string]string{
		"api:glm": "glm", "sub:glm-coding": "glm",
		"api:minimax": "minimax", "sub:minimax-coding": "minimax",
	}
	found := map[string]string{}
	for _, m := range app.studio.models() {
		want, ok := wantRoute[m.Route]
		if !ok {
			continue
		}
		found[m.Route] = effectiveSeatProvider(m, m.DefaultModel)
		if m.Provider != want || found[m.Route] != want {
			t.Fatalf("%s catalog %s effective %s", m.Route, m.Provider, found[m.Route])
		}
	}
	if len(found) != len(wantRoute) {
		t.Fatalf("route map %+v", found)
	}
}

func TestBriefDomesticOutbound(t *testing.T) {
	app := domesticBriefApp(t)
	for id, url := range map[string]string{"glm": "https://chatglm.cn/", "minimax": "https://www.minimaxi.com/"} {
		got := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]string{
			"direction": "outbound", "text": "public brief", "provider_id": id,
		})))
		if got["provider_url"] != url {
			t.Fatalf("%s url %v", id, got["provider_url"])
		}
	}
	for _, id := range []string{"https://chatglm.cn/", "https://evil.example/chatglm.cn/", "glm.evil", "https://www.minimaxi.com.evil/"} {
		briefStatus(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]string{
			"direction": "outbound", "text": "public brief", "provider_id": id,
		})), 400)
	}
}

func TestBriefDomesticSameSource(t *testing.T) {
	type seat = streamSeatReq
	cases := []struct {
		name, source, grade string
		seats               []seat
		sameRole            string
		warn                bool
	}{
		{"glm-same", "glm", "same_vendor_warning", []seat{
			{Role: "deputy_a", Route: "api:glm", Model: "glm-4-plus"},
			{Role: "deputy_b", Route: "api:qwen", Model: "qwen-plus"},
		}, "deputy_a", true},
		{"minimax-same", "minimax", "same_vendor_warning", []seat{
			{Role: "deputy_a", Route: "api:minimax", Model: "MiniMax-M1"},
			{Role: "deputy_b", Route: "api:deepseek", Model: "deepseek-chat"},
		}, "deputy_a", true},
		{"glm-cross", "glm", "cross_vendor_blind", []seat{
			{Role: "deputy_a", Route: "api:deepseek", Model: "deepseek-chat"},
			{Role: "deputy_b", Route: "api:qwen", Model: "qwen-plus"},
		}, "", false},
		{"minimax-cross", "minimax", "cross_vendor_blind", []seat{
			{Role: "lead", Route: "api:qwen", Model: "qwen-plus"},
			{Role: "deputy_a", Route: "api:deepseek", Model: "deepseek-chat"},
		}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := domesticBriefApp(t)
			prev := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]any{
				"direction": "inbound", "text": "domestic authored brief", "source_provider": tc.source,
				"readonly_seats": tc.seats, "budget_cap": 2,
			})))
			if prev["source_provider"] != tc.source || prev["source_provenance"] != "user_declared" {
				t.Fatalf("preview provenance %+v", prev)
			}
			sp := tc.source
			got := reviewResult(t, reviewCommit(app, briefCommitRequest{
				PreviewID: prev["preview_id"].(string), Action: "review", RequestID: "dom-1",
				ReadonlySeats: tc.seats, SourceProvider: &sp,
			}))
			if got.ReviewGrade != tc.grade || got.SourceProvenance != "user_declared" || got.SameSourceWarning != tc.warn || got.ModelCalls != 2 {
				t.Fatalf("grade=%s warn=%v calls=%d", got.ReviewGrade, got.SameSourceWarning, got.ModelCalls)
			}
			if tc.grade == "cross_vendor_blind" && got.SameSourceWarning {
				t.Fatal("cross-vendor vote counted a same-source seat")
			}
			for role, entry := range map[string]briefLedgerEntry{
				tc.seats[0].Role: got.DispatchLedger[got.ID+":blind_review:"+tc.seats[0].Role],
				tc.seats[1].Role: got.DispatchLedger[got.ID+":blind_review:"+tc.seats[1].Role],
			} {
				same := role == tc.sameRole
				if entry.State != "done" || entry.SameSourceWarning != same || (same && entry.SameSourceNotice != briefSameSourceNotice) || (!same && entry.SameSourceNotice != "") {
					t.Fatalf("ledger %s %+v", role, entry)
				}
			}
		})
	}
}

func packageBriefApp(t *testing.T) *webApp {
	t.Helper()
	t.Setenv("TONGTOU_GLM_CODING_KEY", "fixture-glm-sub")
	t.Setenv("TONGTOU_MINIMAX_CODING_KEY", "fixture-mm-sub")
	t.Setenv("TONGTOU_ARK_CODING_KEY", "fixture-ark")
	return domesticBriefApp(t)
}

func TestBriefDomesticPackageMatrix(t *testing.T) {
	type row struct {
		name, source, route, model, channel, grade string
		warn                                       bool
	}
	qwen := streamSeatReq{Role: "deputy_a", Route: "api:qwen", Model: "qwen-plus"}
	rows := []row{
		{"glm-coding-glm-5", "glm", "sub:glm-coding", "glm-5", "glm", "same_vendor_warning", true},
		{"minimax-coding-m4", "minimax", "sub:minimax-coding", "MiniMax-M4", "minimax", "same_vendor_warning", true},
		{"doubao-glm-4-plus", "glm", "sub:doubao-coding", "glm-4-plus", "doubao", "same_vendor_warning", true},
		{"minimax-deepseek-chat", "deepseek", "sub:minimax-coding", "deepseek-chat", "minimax", "same_vendor_warning", true},
		{"doubao-kimi-k2", "kimi", "sub:doubao-coding", "kimi-k2", "doubao", "same_vendor_warning", true},
		{"doubao-deepseek-v3", "deepseek", "sub:doubao-coding", "deepseek-v3", "doubao", "same_vendor_warning", true},
		{"doubao-seed-not-glm", "glm", "sub:doubao-coding", "doubao-seed-code", "doubao", "cross_vendor_blind", false},
		{"minimax-channel-over-deepseek-model", "minimax", "sub:minimax-coding", "deepseek-chat", "minimax", "same_vendor_warning", true},
	}
	if len(rows) != 8 {
		t.Fatalf("package matrix = %d", len(rows))
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			app := packageBriefApp(t)
			lead := streamSeatReq{Role: "lead", Route: tc.route, Model: tc.model}
			seats := []streamSeatReq{lead, qwen}
			var seen string
			app.briefs.reviewRunner = func(_ context.Context, req briefSeatDispatch) (briefSeatResult, error) {
				if req.Role == "lead" {
					seen = req.Provider + "/" + req.Model
				}
				return briefSeatResult{Summary: "independent note"}, nil
			}
			prev := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]any{
				"direction": "inbound", "text": "packaged model brief", "source_provider": tc.source,
				"readonly_seats": seats, "budget_cap": 2,
			})))
			sp := tc.source
			got := reviewResult(t, reviewCommit(app, briefCommitRequest{
				PreviewID: prev["preview_id"].(string), Action: "review", RequestID: "pkg-1",
				ReadonlySeats: seats, SourceProvider: &sp,
			}))
			leadEntry := got.DispatchLedger[got.ID+":blind_review:lead"]
			qwenEntry := got.DispatchLedger[got.ID+":blind_review:deputy_a"]
			if seen != tc.channel+"/"+tc.model || leadEntry.Provider != tc.channel || got.ModelCalls != 2 ||
				got.ReviewGrade != tc.grade || got.SameSourceWarning != tc.warn || got.SourceProvenance != "user_declared" ||
				leadEntry.SameSourceWarning != tc.warn || qwenEntry.SameSourceWarning || qwenEntry.Provider != "qwen" {
				t.Fatalf("seen=%s grade=%s warn=%v lead=%+v qwen=%+v", seen, got.ReviewGrade, got.SameSourceWarning, leadEntry, qwenEntry)
			}
			if (tc.warn && leadEntry.SameSourceNotice != briefSameSourceNotice) || (!tc.warn && leadEntry.SameSourceNotice != "") {
				t.Fatalf("notice %+v", leadEntry)
			}
		})
	}
}

func TestBriefDomesticPackageResidualCross(t *testing.T) {
	app := packageBriefApp(t)
	seats := []streamSeatReq{
		{Role: "lead", Route: "sub:doubao-coding", Model: "glm-4-plus"},
		{Role: "deputy_a", Route: "api:qwen", Model: "qwen-plus"},
		{Role: "deputy_b", Route: "api:deepseek", Model: "deepseek-chat"},
	}
	prev := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview", map[string]any{
		"direction": "inbound", "text": "one packaged seat beside two vendors", "source_provider": "glm",
		"readonly_seats": seats, "budget_cap": 3,
	})))
	sp := "glm"
	got := reviewResult(t, reviewCommit(app, briefCommitRequest{
		PreviewID: prev["preview_id"].(string), Action: "review", RequestID: "pkg-3",
		ReadonlySeats: seats, SourceProvider: &sp,
	}))
	lead := got.DispatchLedger[got.ID+":blind_review:lead"]
	qwen := got.DispatchLedger[got.ID+":blind_review:deputy_a"]
	ds := got.DispatchLedger[got.ID+":blind_review:deputy_b"]
	if got.ReviewGrade != "cross_vendor_blind" || !got.SameSourceWarning || got.ModelCalls != 3 || got.SourceProvenance != "user_declared" ||
		lead.Provider != "doubao" || !lead.SameSourceWarning || lead.SameSourceNotice != briefSameSourceNotice ||
		qwen.SameSourceWarning || ds.SameSourceWarning || qwen.Provider != "qwen" || ds.Provider != "deepseek" {
		t.Fatalf("residual cross grade=%s warn=%v calls=%d lead=%+v qwen=%+v ds=%+v", got.ReviewGrade, got.SameSourceWarning, got.ModelCalls, lead, qwen, ds)
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestWebPrefsRoundTripAndValidation(t *testing.T) {
	dir := testStateDir(t)
	ws := t.TempDir()
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}

	got := workbenchRequest(app, http.MethodGet, "prefs", "", app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if got.Code != 200 {
		t.Fatalf("GET prefs: %d %s", got.Code, got.Body.String())
	}
	var initial webPrefs
	if err := json.Unmarshal(got.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Onboarded || initial.EnabledRoutes == nil || len(initial.EnabledRoutes) != 0 {
		t.Fatalf("unexpected initial prefs: %+v", initial)
	}

	payload := map[string]any{
		"onboarded":         true,
		"enabled_routes":    []string{"cli:claude", "api:deepseek", "cli:claude", "  "},
		"primary_seat":      map[string]string{"route": "cli:claude", "model": "sonnet", "effort": "high"},
		"default_workspace": ws,
		"theme":             "light",
		"locale":            "zh-CN",
	}
	raw, _ := json.Marshal(payload)
	put := workbenchRequest(app, http.MethodPut, "prefs", string(raw), app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if put.Code != 200 {
		t.Fatalf("PUT prefs: %d %s", put.Code, put.Body.String())
	}

	app2, err := newConfiguredWebApp("en", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	got2 := workbenchRequest(app2, http.MethodGet, "prefs", "", app2.token, "127.0.0.1:5001", "http://127.0.0.1:5001")
	if got2.Code != 200 {
		t.Fatalf("GET prefs after reload: %d", got2.Code)
	}
	var loaded webPrefs
	if err := json.Unmarshal(got2.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	if !loaded.Onboarded || len(loaded.EnabledRoutes) != 2 || loaded.PrimarySeat == nil || loaded.PrimarySeat.Route != "cli:claude" {
		t.Fatalf("unexpected persisted prefs: %+v", loaded)
	}
	if loaded.Theme != "light" || loaded.Locale != "zh-CN" {
		t.Fatalf("unexpected theme/locale: %+v", loaded)
	}

	if _, err := os.Stat(filepath.Join(dir, "web_prefs.json")); err != nil {
		t.Fatalf("expected web_prefs.json on disk: %v", err)
	}

	bad := workbenchRequest(app, http.MethodPut, "prefs", `{"theme":"neon"}`, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if bad.Code != 400 {
		t.Fatalf("expected 400 for invalid theme, got %d", bad.Code)
	}
	bad2 := workbenchRequest(app, http.MethodPut, "prefs", `{"unknown_field":true}`, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if bad2.Code != 400 {
		t.Fatalf("expected 400 for unknown field, got %d", bad2.Code)
	}
}

func TestThreadActiveSeatsAndDynamicVerdictLabel(t *testing.T) {
	dir := testStateDir(t)
	app, err := newConfiguredWebApp("zh-CN", dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	th := app.studio.upsertTurn("th-dynseats01", "solo", threadTurn{
		ID: "turn-1", RunID: "run-1", Prompt: "hi", Mode: "solo",
		Seats: []threadSeatTurn{{Role: "lead", Route: "sim:offline", Status: "done", Output: "ok"}},
	})
	if th == nil {
		t.Fatal("failed to seed thread")
	}
	body := `{"thread_id":"th-dynseats01","seats":[{"role":"lead","route":"sim:offline"},{"role":"deputy_a","route":"sim:offline"}]}`
	res := workbenchRequest(app, http.MethodPost, "threads/seats", body, app.token, "127.0.0.1:5000", "http://127.0.0.1:5000")
	if res.Code != 200 {
		t.Fatalf("POST threads/seats: %d %s", res.Code, res.Body.String())
	}
	updated := app.studio.getThread("th-dynseats01")
	if updated == nil || updated.Mode != "duo" || len(updated.ActiveSeats) != 2 {
		t.Fatalf("unexpected updated thread: %+v", updated)
	}

	duoDrafts := []threadSeatTurn{{Role: "lead"}, {Role: "deputy_a"}}
	duoVotes := []seatVoteRecord{{Role: "lead", Verdict: "ACCEPT"}, {Role: "deputy_a", Verdict: "ACCEPT"}}
	if got := convergenceVerdictLabelForSeats("zh-CN", true, duoDrafts, duoVotes); got != "主写采纳 + 1 席复核" {
		t.Fatalf("duo zh label: %q", got)
	}
	if got := convergenceVerdictLabelForSeats("en", true, duoDrafts, duoVotes); got != "Lead Adopted + 1-Seat Review" {
		t.Fatalf("duo en label: %q", got)
	}
	trioDrafts := []threadSeatTurn{{Role: "lead"}, {Role: "deputy_a"}, {Role: "deputy_b"}}
	if got := convergenceVerdictLabelForSeats("zh-CN", true, trioDrafts, duoVotes); got != "复核未齐" {
		t.Fatalf("trio missing vote label: %q", got)
	}
	trioVotes := append(duoVotes, seatVoteRecord{Role: "deputy_b", Verdict: "ACCEPT"})
	if got := convergenceVerdictLabelForSeats("zh-CN", true, trioDrafts, trioVotes); got != "主写采纳 + 两席复核" {
		t.Fatalf("trio full label: %q", got)
	}
	quadDrafts := append(trioDrafts, threadSeatTurn{Role: "blade"})
	quadVotes := append(trioVotes, seatVoteRecord{Role: "blade", Verdict: "ACCEPT"})
	if got := convergenceVerdictLabelForSeats("zh-CN", true, quadDrafts, quadVotes); got != "主写采纳 + 3 席复核" {
		t.Fatalf("quad full label: %q", got)
	}
}

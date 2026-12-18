package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func assertPreview(t *testing.T, in provenanceRequest, want string) {
	t.Helper()
	out, err := checkProvenance(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 || fields["grade"] != want ||
		!strings.Contains(fields["reason_en"], "Preview only") || !strings.Contains(fields["reason_zh"], "预演") {
		t.Fatalf("want bilingual preview %q, got %s", want, data)
	}
	if strings.Contains(string(data), "some-private-name") {
		t.Fatal("preview echoed input")
	}
}

func TestProvenancePreview(t *testing.T) {
	codex := provenanceSeat{Name: "codex", Provider: "openai", RouteType: "official_cli"}
	gpt := provenanceSeat{Name: "openai", Provider: "openai", RouteType: "official_api"}
	agy := provenanceSeat{Name: "agy", Provider: "google", RouteType: "official_cli"}
	gemini := provenanceSeat{Name: "gemini", Provider: "google", RouteType: "official_api"}
	grok := provenanceSeat{Name: "grok", Provider: "xai", RouteType: "official_cli"}
	custom := provenanceSeat{Name: "some-private-name", Provider: "anthropic", RouteType: "custom"}
	local := provenanceSeat{Name: "ollama", Provider: "ollama", RouteType: "local"}
	for _, tc := range []struct {
		name    string
		author  provenanceSeat
		reviews []provenanceSeat
		blade   *provenanceSeat
		want    string
	}{
		{"three providers", codex, []provenanceSeat{agy, grok}, nil, "cross_vendor_eligible"},
		{"mixed API and CLI", gpt, []provenanceSeat{gemini, grok}, nil, "cross_vendor_eligible"},
		{"no reviews", codex, nil, nil, "assisted_review"},
		{"one review", codex, []provenanceSeat{agy}, nil, "assisted_review"},
		{"blade cannot fill", codex, []provenanceSeat{agy}, &grok, "assisted_review"},
		{"same seat", codex, []provenanceSeat{codex, grok}, nil, "self_review_blocked"},
		{"author collision", codex, []provenanceSeat{grok, gpt}, nil, "self_review_blocked"},
		{"same vendor aliases", agy, []provenanceSeat{gemini, codex}, nil, "self_review_blocked"},
		{"author before duplicate", codex, []provenanceSeat{gpt, gpt}, nil, "self_review_blocked"},
		{"duplicate seat", codex, []provenanceSeat{agy, agy}, nil, "assisted_review"},
		{"duplicate vendor", codex, []provenanceSeat{agy, gemini}, &grok, "assisted_review"},
		{"local author", local, []provenanceSeat{agy, grok}, nil, "unverified_route"},
		{"custom reviewer", codex, []provenanceSeat{custom, grok}, nil, "unverified_route"},
		{"custom blade", codex, []provenanceSeat{agy, grok}, &custom, "unverified_route"},
		{"conflict after custom", codex, []provenanceSeat{custom, gpt}, nil, "self_review_blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertPreview(t, provenanceRequest{Mode: "multi", Author: tc.author, Reviewers: tc.reviews, FourthBlade: tc.blade}, tc.want)
		})
	}
	assertPreview(t, provenanceRequest{Mode: "solo", Author: custom}, "solo_draft")
}

func TestProvenancePreviewJSON(t *testing.T) {
	var in provenanceRequest
	err := json.Unmarshal([]byte(`{
		"mode":"multi",
		"author":{"name":"codex","provider":"openai","route_type":"official_cli"},
		"reviewers":[
			{"name":"grok","provider":"xai","route_type":"official_api"},
			{"name":"agy","provider":"google","route_type":"official_cli"}
		],
		"fourth_blade":{"name":"openai","provider":"openai","route_type":"official_api"}
	}`), &in)
	if err != nil {
		t.Fatal(err)
	}
	assertPreview(t, in, "self_review_blocked")
	in.FourthBlade = &provenanceSeat{Name: "claude", Provider: "anthropic", RouteType: "official_cli"}
	assertPreview(t, in, "cross_vendor_eligible")
}

func TestProvenanceCatalog(t *testing.T) {
	for _, p := range adapter.OpenAICompatPresets() {
		seat := provenanceSeat{Name: p.Name, Provider: p.Provider, RouteType: "official_api"}
		if seat.official() == p.LocalLoopback {
			t.Errorf("unexpected official API classification for %s", p.Name)
		}
	}
	codex := provenanceSeat{Name: "codex", Provider: "openai", RouteType: "official_cli"}
	grok := provenanceSeat{Name: "grok", Provider: "xai", RouteType: "official_api"}
	for _, seat := range []provenanceSeat{
		{Name: "codex", Provider: "google", RouteType: "official_cli"},
		{Name: "gemini", Provider: "anthropic", RouteType: "official_api"},
		{Name: "some-private-name", Provider: "anthropic", RouteType: "official_cli"},
		{Name: "some-private-name", Provider: "anthropic", RouteType: "official_api"},
		{Name: "claude", Provider: "anthropic", RouteType: "official_api"},
		{Name: "qwen", Provider: "qwen", RouteType: "official_cli"},
		{Name: "ollama", Provider: "ollama", RouteType: "official_api"},
		{Name: "gemini", Provider: "google", RouteType: "custom"},
		{Name: "gemini", Provider: "google", RouteType: "local"},
	} {
		assertPreview(t, provenanceRequest{Mode: "multi", Author: codex, Reviewers: []provenanceSeat{seat, grok}}, "unverified_route")
		assertPreview(t, provenanceRequest{Mode: "multi", Author: seat, Reviewers: []provenanceSeat{codex, grok}}, "unverified_route")
	}
}

func TestProvenanceInvalidInputs(t *testing.T) {
	seat := provenanceSeat{Name: "codex", Provider: "openai", RouteType: "official_cli"}
	bad := provenanceSeat{Name: "codex", Provider: "openai", RouteType: "some-private-name"}
	for _, in := range []provenanceRequest{
		{Mode: "unsupported", Author: seat},
		{Mode: "multi"},
		{Mode: "multi", Author: bad},
		{Mode: "multi", Author: seat, Reviewers: []provenanceSeat{{Name: " ", Provider: "xai", RouteType: "official_cli"}}},
		{Mode: "multi", Author: seat, Reviewers: []provenanceSeat{{Name: "grok", Provider: "", RouteType: "official_cli"}}},
		{Mode: "multi", Author: seat, Reviewers: []provenanceSeat{seat, seat, seat}},
		{Mode: "multi", Author: seat, FourthBlade: &bad},
	} {
		if got, err := checkProvenance(in); err == nil || got != nil || strings.Contains(err.Error(), "some-private-name") {
			t.Fatal("expected a generic validation error")
		}
	}
}

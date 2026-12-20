package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const validTestCharter = `# Workbench copy
project_name = "Example"
[charter]
summary = "Review changes"
tone = "Direct"
notes = ["first, with a comma", "second \"quoted\" note"]
[roles.lead]
title_en = "Coordinator"
title_zh = "统筹"
duty_en = "Review the plan"
duty_zh = "审核计划"
[roles.deputy_a]
title_en = ""
[roles.deputy_b]
title_zh = "后端"
[roles.blade]
duty_en = "Review on demand"
`

func writeTestCharter(t *testing.T, workspace, contents string) string {
	t.Helper()
	dir := filepath.Join(workspace, charterDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, charterFileName)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCharterMissing(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	workspace := t.TempDir()
	want := charterLoadResult{Source: "builtin"}
	for _, path := range []string{"", workspace} {
		if got := loadCharter(path); !reflect.DeepEqual(got, want) {
			t.Fatalf("missing charter: %+v", got)
		}
	}
	if err := os.Mkdir(filepath.Join(workspace, charterDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := loadCharter(workspace); !reflect.DeepEqual(got, want) {
		t.Fatalf("missing charter in existing directory: %+v", got)
	}
}

func TestCharterDisplayOnly(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	workspace := t.TempDir()
	writeTestCharter(t, workspace, validTestCharter)
	got := loadCharter(workspace)
	if got.Source != "file" || got.Rejected || got.FallbackToBuiltin || got.Disabled {
		t.Fatalf("valid charter: %+v", got)
	}
	c := got.Charter
	if c.ProjectName != "Example" || c.Summary != "Review changes" || c.Tone != "Direct" ||
		!slices.Equal(c.Notes, []string{"first, with a comma", "second \"quoted\" note"}) {
		t.Fatalf("project display copy: %+v", c)
	}

	base := defaultRoleCharters()
	want := slices.Clone(base)
	want[0].TitleEN, want[0].TitleZH = "Coordinator", "统筹"
	want[0].DefaultDutyEN, want[0].DefaultDutyZH = "Review the plan", "审核计划"
	want[1].TitleEN = ""
	want[2].TitleZH = "后端"
	want[3].DefaultDutyEN = "Review on demand"
	if seats := applyCharterToRoleCharters(base, got); !slices.Equal(seats, want) {
		t.Fatalf("seats differ outside the expected display overrides: %+v", seats)
	}
	if !slices.Equal(base, defaultRoleCharters()) {
		t.Fatal("input role charters were mutated")
	}
}

func TestCharterRejectsForbiddenKeys(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	keys := strings.Fields("permission permissions provenance seal homepage homepages allowlist budget redact " +
		"provider providers route routes default_route model models default_model default_effort effort " +
		"command exec shell url endpoint token secret auto_approve autonomous bypass sandbox worktree Permission SEAL Homepage")
	workspace := t.TempDir()
	for _, section := range []string{"", "[charter]\n", "[roles.lead]\n"} {
		for _, key := range keys {
			t.Run(strings.TrimSpace(section)+"/"+key, func(t *testing.T) {
				writeTestCharter(t, workspace, "project_name = \"ShouldNotLeak\"\n"+section+key+" = \"denied\"\n")
				got := assertCharterRejected(t, workspace)
				if !strings.Contains(got.RejectReason, "forbidden charter key") {
					t.Fatalf("unexpected reason: %s", got.RejectReason)
				}
			})
		}
	}
}

func TestCharterRejectsInvalidContent(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	workspace := t.TempDir()
	for _, tc := range []struct{ name, contents string }{
		{"unknown key", "label = \"unknown\""},
		{"unknown role key", "[roles.lead]\nlabel = \"unknown\""},
		{"unknown role", "[roles.admin]"},
		{"unknown section", "[security]"},
		{"duplicate key", "project_name = \"repeat\""},
		{"duplicate key across scopes", "[charter]\nproject_name = \"repeat\""},
		{"duplicate role key", "[roles.lead]\ntitle_en = \"a\"\ntitle_en = \"b\""},
		{"duplicate section", "[charter]\n[charter]"},
		{"duplicate role section", "[roles.lead]\n[roles.lead]"},
		{"malformed header", "[charter"},
		{"missing assignment", "summary"},
		{"bare string", "summary = bare"},
		{"single quoted string", "summary = 'bare'"},
		{"inline comment", "summary = \"text\" # comment"},
		{"missing array comma", "notes = [\"a\" \"b\"]"},
		{"empty array item", "notes = [\"a\",, \"b\"]"},
		{"too many notes", "notes = [" + strings.Repeat("\"a\",", 8) + "\"b\"]"},
		{"long note", "notes = [\"" + strings.Repeat("界", 201) + "\"]"},
		{"long tone", "tone = \"" + strings.Repeat("界", 81) + "\""},
		{"long summary", "summary = \"" + strings.Repeat("界", 241) + "\""},
		{"long title", "[roles.blade]\ntitle_en = \"" + strings.Repeat("界", 81) + "\""},
		{"long duty", "[roles.blade]\nduty_zh = \"" + strings.Repeat("界", 241) + "\""},
		{"oversized file", "#" + strings.Repeat("a", charterMaxBytes)},
		{"invalid UTF-8", "#\xff"},
		{"NUL", "#\x00"},
		{"control", "#\x1f"},
		{"DEL", "#\x7f"},
		{"escaped control", "summary = \"\\u0000\""},
		{"escaped invalid UTF-8", "summary = \"\\xff\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTestCharter(t, workspace, "project_name = \"ShouldNotLeak\"\n"+tc.contents)
			assertCharterRejected(t, workspace)
		})
	}
}

func assertCharterRejected(t *testing.T, workspace string) charterLoadResult {
	t.Helper()
	got := loadCharter(workspace)
	if got.Source != "builtin" || !got.Rejected || !got.FallbackToBuiltin ||
		got.RejectReason == "" || !reflect.DeepEqual(got.Charter, projectCharter{}) {
		t.Fatalf("expected whole-file rejection: %+v", got)
	}
	return got
}

func TestCharterRejectsSymlinks(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	target := writeTestCharter(t, t.TempDir(), validTestCharter)
	for _, tc := range []struct{ name, target string }{
		{charterDirName, filepath.Dir(target)},
		{filepath.Join(charterDirName, charterFileName), target},
		{filepath.Join(charterDirName, charterFileName), filepath.Join(t.TempDir(), "missing")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			link := filepath.Join(workspace, tc.name)
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, link); err != nil {
				if os.IsPermission(err) {
					t.Skipf("symlink permission unavailable: %v", err)
				}
				t.Fatal(err)
			}
			assertCharterRejected(t, workspace)
		})
	}
}

func TestCharterRejectsNonRegularFile(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	workspace := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspace, charterDirName, charterFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	assertCharterRejected(t, workspace)
}

func TestCharterSizeAndRuneLimits(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	workspace := t.TempDir()
	line := "project_name = \"" + strings.Repeat("界", 80) + "\"\r\n#"
	writeTestCharter(t, workspace, line+strings.Repeat("a", charterMaxBytes-len(line)))
	got := loadCharter(workspace)
	if got.Source != "file" || got.Charter.ProjectName != strings.Repeat("界", 80) {
		t.Fatalf("exact-limit charter: %+v", got)
	}
}

func TestCharterKillSwitch(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "1")
	workspace := t.TempDir()
	want := charterLoadResult{Source: "builtin", Disabled: true}
	for _, contents := range []string{validTestCharter, "permission = \"workspace\""} {
		writeTestCharter(t, workspace, contents)
		if got := loadCharter(workspace); !reflect.DeepEqual(got, want) {
			t.Fatalf("disabled charter: %+v", got)
		}
	}
}

func TestCharterEndpoints(t *testing.T) {
	t.Setenv("TONGTOU_DISABLE_CHARTER", "")
	workspace := t.TempDir()
	writeTestCharter(t, workspace, validTestCharter)
	app, err := newConfiguredWebApp("en", testStateDir(t), workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	handler := app.handler()
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Host = "127.0.0.1:5000"
		req.Header.Set("X-Tongtou-Token", app.token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	const path = "/api/v1/charter"
	for _, method := range []string{http.MethodPost, http.MethodHead} {
		if got := request(method, path); got.Code != http.StatusMethodNotAllowed || got.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("%s charter: %d, Allow %q", method, got.Code, got.Header().Get("Allow"))
		}
	}
	decode := func(path string, target any) {
		t.Helper()
		got := request(http.MethodGet, path)
		if got.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, got.Code, got.Body.String())
		}
		if err := json.Unmarshal(got.Body.Bytes(), target); err != nil {
			t.Fatal(err)
		}
	}
	var charter charterLoadResult
	decode(path, &charter)
	var lineup struct {
		ProjectCharter charterLoadResult `json:"project_charter"`
		Charters       []seatRoleCharter `json:"charters"`
	}
	decode("/api/v1/lineup", &lineup)
	if charter.Source != "file" || charter.Charter.ProjectName != "Example" ||
		!reflect.DeepEqual(lineup.ProjectCharter, charter) ||
		!slices.Equal(lineup.Charters, applyCharterToRoleCharters(defaultRoleCharters(), charter)) {
		t.Fatalf("mismatched charter or lineup: charter=%+v lineup=%+v", charter, lineup)
	}
}

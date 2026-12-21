package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWebEditorArguments(t *testing.T) {
	worktree := t.TempDir()
	const rel = "spaces and & metacharacters.txt"
	path := filepath.Join(worktree, rel)
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TONGTOU_DISABLE_HUNK_REVERT", "1")
	for _, tc := range []struct {
		editor string
		line   json.RawMessage
		args   []string
	}{
		{"code", json.RawMessage("24"), []string{"--goto", path + ":24"}},
		{"cursor", nil, []string{"--goto", path + ":1"}},
		{"zed", json.RawMessage("1000000"), []string{path + ":1000000"}},
	} {
		t.Run(tc.editor, func(t *testing.T) {
			calls := 0
			bin := filepath.Join(t.TempDir(), tc.editor)
			launcher := editorLauncher{
				lookPath: func(name string) (string, error) {
					if name != tc.editor {
						t.Fatalf("look up %q, want %q", name, tc.editor)
					}
					return bin, nil
				},
				startCmd: func(_ context.Context, gotBin string, args ...string) error {
					calls++
					if gotBin != bin || !slices.Equal(args, tc.args) {
						t.Fatalf("start %q %q, want %q %q", gotBin, args, bin, tc.args)
					}
					return nil
				},
			}
			status, err := launcher.open(context.Background(), worktree, "", editorOpenRequest{rel, tc.editor, tc.line})
			if calls != 1 || status != http.StatusOK || err != nil {
				t.Fatalf("launch calls %d, status %d, error %v", calls, status, err)
			}
		})
	}
}

func TestWebEditorRejectsInvalidRequests(t *testing.T) {
	worktree := t.TempDir()
	outside := t.TempDir()
	for _, dir := range []string{worktree, outside} {
		if err := os.WriteFile(filepath.Join(dir, "target.txt"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const colonPath = "target.txt:5"
	if name, err := filepath.Localize(colonPath); err == nil {
		if err := os.WriteFile(filepath.Join(worktree, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"internal-link": filepath.Join(worktree, "target.txt"),
		"external-link": filepath.Join(outside, "target.txt"),
		"outside-dir":   outside,
	} {
		if err := os.Symlink(target, filepath.Join(worktree, link)); err != nil {
			t.Fatal(err)
		}
	}
	launcher := editorLauncher{
		lookPath: func(string) (string, error) {
			t.Fatal("invalid request reached launcher lookup")
			return "", nil
		},
	}
	for _, tc := range []struct {
		name, rel, editor, line string
	}{
		{"unsupported editor", "target.txt", "vim", ""},
		{"absolute", filepath.Join(outside, "target.txt"), "code", ""},
		{"upward escape", "../target.txt", "code", ""},
		{"inner traversal", "sub/../target.txt", "code", ""},
		{"ambiguous editor position", colonPath, "code", ""},
		{"internal symlink", "internal-link", "code", ""},
		{"external symlink", "external-link", "code", ""},
		{"ancestor symlink", "outside-dir/target.txt", "code", ""},
		{"missing file", "missing.txt", "code", ""},
		{"directory", ".", "code", ""},
		{"zero", "target.txt", "code", "0"},
		{"negative", "target.txt", "cursor", "-1"},
		{"over limit", "target.txt", "zed", "1000001"},
		{"fraction", "target.txt", "zed", "1.5"},
		{"string", "target.txt", "code", `"12"`},
		{"null", "target.txt", "cursor", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := editorOpenRequest{tc.rel, tc.editor, json.RawMessage(tc.line)}
			status, err := launcher.open(context.Background(), worktree, "", in)
			if status != http.StatusBadRequest || err == nil {
				t.Fatalf("status %d, error %v", status, err)
			}
		})
	}
}

func TestWebEditorLaunchErrors(t *testing.T) {
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "file.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	app := &webApp{studio: &studioState{workspace: worktree}}
	for _, tc := range []struct {
		name    string
		lookErr error
		runErr  error
		code    int
		message string
	}{
		{"missing", exec.ErrNotFound, nil, http.StatusServiceUnavailable, "missing from PATH"},
		{"failed", nil, errors.New("synthetic start failure"), http.StatusBadGateway, "failed to launch"},
		{"timed out", nil, context.DeadlineExceeded, http.StatusGatewayTimeout, "launcher timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launcher := editorLauncher{
				lookPath: func(string) (string, error) { return "/synthetic/code", tc.lookErr },
				startCmd: func(context.Context, string, ...string) error {
					if tc.lookErr != nil {
						t.Fatal("started a missing editor")
					}
					return tc.runErr
				},
			}
			r := httptest.NewRequest(http.MethodPost, "/api/v1/studio/editor/open", strings.NewReader(`{"rel_path":"file.txt","editor":"code"}`))
			w := httptest.NewRecorder()
			app.serveEditorWithLauncher(w, r, launcher)
			var result map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != tc.code || !strings.Contains(result["error"], tc.message) {
				t.Fatalf("status %d, response %q, decode error %v", w.Code, w.Body.String(), err)
			}
		})
	}
}

func TestWebEditorRouteBinding(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, err := newConfiguredWebApp("en", testStateDir(t), root, false)
	if err != nil {
		t.Fatal(err)
	}
	threadRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app.studio.threads = []*studioThread{{ID: "thread", Worktree: threadRoot}}
	for _, tc := range []struct {
		name    string
		client  *testWebClient
		query   string
		status  int
		message string
	}{
		{"missing session", nil, "", 401, ""},
		{"valid capability", pairedFor(app), "?worktree=" + url.QueryEscape(root), 400, "unsupported editor"},
		{"different workspace", pairedFor(app), "?worktree=" + url.QueryEscape(t.TempDir()), 409, ""},
		{"missing thread", pairedFor(app), "?thread_id=missing&worktree=" + url.QueryEscape(root), 409, "thread is no longer available"},
		{"bound thread", pairedFor(app), "?thread_id=thread&worktree=" + url.QueryEscape(threadRoot), 400, "unsupported editor"},
		{"stale thread worktree", pairedFor(app), "?thread_id=thread&worktree=" + url.QueryEscape(root), 409, "does not match"},
		{"ambiguous binding", pairedFor(app), "?thread_id=thread&thread_id=missing", 400, "invalid workspace binding query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/studio/editor/open"+tc.query, strings.NewReader(`{"rel_path":"file.txt","editor":"vim"}`))
			r.Host = "localhost"
			r.Header.Set("Origin", "http://localhost")
			testBrowserRequest(app, r, tc.client)
			w := httptest.NewRecorder()
			app.handler().ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.message) {
				t.Fatalf("status %d, response %q", w.Code, w.Body.String())
			}
		})
	}
}

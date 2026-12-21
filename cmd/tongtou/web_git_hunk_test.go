package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func hunkTestGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

func hunkTestWrite(t *testing.T, dir, path, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, path), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func hunkTestRepo(t *testing.T, base string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hunkTestGit(t, dir, "init", "-q")
	hunkTestGit(t, dir, "config", "core.autocrlf", "false")
	hunkTestWrite(t, dir, "notes.txt", base)
	hunkTestGit(t, dir, "add", "--", "notes.txt")
	hunkTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.test",
		"-c", "commit.gpgsign=false", "commit", "-qm", "base")
	return dir
}

func hunkTestSnapshot(t *testing.T, dir, rel string) (gitHunkSnapshot, error) {
	t.Helper()
	root, err := openGitHunkTarget(dir, "", rel)
	if err != nil {
		return gitHunkSnapshot{}, err
	}
	defer root.Close()
	return gitHunkSnapshotAt(context.Background(), root, rel, nil)
}

func hunkTestRequest(t *testing.T, dir string, count int) gitHunkRevertRequest {
	t.Helper()
	s, err := hunkTestSnapshot(t, dir, "notes.txt")
	if err != nil || len(s.Hunks) != count {
		t.Fatalf("snapshot has %d hunks, want %d: %v", len(s.Hunks), count, err)
	}
	s2, err := hunkTestSnapshot(t, dir, "notes.txt")
	if err != nil || len(s2.Hunks) != count || s.Hunks[0].ID != s2.Hunks[0].ID {
		t.Fatalf("hunk ID changed between previews: %v", err)
	}
	return gitHunkRevertRequest{RelPath: s.RelPath, PreimageSHA: s.PreimageSHA,
		IndexSHA: s.IndexSHA, HunkID: s.Hunks[0].ID}
}

func hunkTestAssertFile(t *testing.T, dir, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if err != nil || string(got) != want {
		t.Fatalf("file = %q, want %q: %v", got, want, err)
	}
}

func TestWebGitHunkPreservesOtherHunksAndIndex(t *testing.T) {
	base := "first\n" + strings.Repeat("context\n", 12) + "last\n"
	dir := hunkTestRepo(t, base)
	index := strings.Replace(base, "first", "staged", 1)
	hunkTestWrite(t, dir, "notes.txt", index)
	hunkTestGit(t, dir, "add", "--", "notes.txt")
	work := strings.Replace(index, "staged", "unstaged", 1)
	work = strings.Replace(work, "last", "keep this hunk", 1)
	hunkTestWrite(t, dir, "notes.txt", work)
	if err := os.Chmod(filepath.Join(dir, "notes.txt"), 0751); err != nil {
		t.Fatal(err)
	}
	staged := hunkTestGit(t, dir, "diff", "--cached")
	indexBefore, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	req := hunkTestRequest(t, dir, 2)
	if err := revertGitHunk(context.Background(), dir, "", req); err != nil {
		t.Fatal(err)
	}
	hunkTestAssertFile(t, dir, strings.Replace(index, "last", "keep this hunk", 1))
	diff := hunkTestGit(t, dir, "diff", "--cached")
	indexAfter, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil || !bytes.Equal(staged, diff) || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf("staged index changed: %v", err)
	}
	st, err := os.Stat(filepath.Join(dir, "notes.txt"))
	if err != nil || st.Mode().Perm() != 0751 {
		t.Fatalf("file permissions changed: %v (%v)", st, err)
	}
}

func TestWebGitHunkTextBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, index, work string }{
		{"empty preimage", "one\n", ""},
		{"empty index", "", "one\n"},
		{"no final newline", "one\né", "two\n字\n"},
		{"removed final newline", "one\n", "one"},
		{"raw CRLF", "one\r\ntwo\r\n", "one\r\nthree\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := hunkTestRepo(t, tc.index)
			hunkTestWrite(t, dir, "notes.txt", tc.work)
			req := hunkTestRequest(t, dir, 1)
			if err := revertGitHunk(context.Background(), dir, "", req); err != nil {
				t.Fatal(err)
			}
			hunkTestAssertFile(t, dir, tc.index)
		})
	}
}

func TestWebGitHunkRejectsStaleOrDisabledRevert(t *testing.T) {
	for _, name := range []string{"external edit", "changed index", "unknown hunk", "kill switch", "other worktree"} {
		t.Run(name, func(t *testing.T) {
			dir := hunkTestRepo(t, "base\n")
			work := "changed\n"
			hunkTestWrite(t, dir, "notes.txt", work)
			req := hunkTestRequest(t, dir, 1)
			want := errHunkStale
			switch name {
			case "external edit":
				work = "edited externally\x00"
				hunkTestWrite(t, dir, "notes.txt", work)
			case "changed index":
				hunkTestGit(t, dir, "add", "--", "notes.txt")
			case "unknown hunk":
				req.HunkID = "missing"
			case "kill switch":
				t.Setenv("TONGTOU_DISABLE_HUNK_REVERT", "1")
				want = errHunkDisabled
			case "other worktree":
				dir = hunkTestRepo(t, "base\n")
				hunkTestWrite(t, dir, "notes.txt", work)
			}
			if err := revertGitHunk(context.Background(), dir, "", req); !errors.Is(err, want) {
				t.Fatalf("revert returned %v, want %v", err, want)
			}
			hunkTestAssertFile(t, dir, work)
		})
	}
}

func TestWebGitHunkRejectsUnsupportedTargets(t *testing.T) {
	dir := hunkTestRepo(t, "base\n")
	hunkTestWrite(t, dir, "notes.txt", "binary\x00\n")
	hunkTestWrite(t, dir, "untracked.txt", "untracked\n")
	if err := os.Symlink("notes.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "outside")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"notes.txt", "untracked.txt", "link.txt", "outside/file.txt", "../outside.txt",
		"aside/../notes.txt", "/notes.txt", ".git/index", ".env"} {
		t.Run(rel, func(t *testing.T) {
			if _, err := hunkTestSnapshot(t, dir, rel); err == nil {
				t.Fatalf("accepted unsupported path %q", rel)
			}
		})
	}
}

func TestWebGitHunkUsesBoundRepositoryAndRejectsFilters(t *testing.T) {
	dir := hunkTestRepo(t, "base\n")
	other := hunkTestRepo(t, "distinct\n")
	hunkTestWrite(t, dir, "notes.txt", "changed\n")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	hunkTestRequest(t, dir, 1)
	for _, filter := range []string{"custom", "unspecified", "unset"} {
		hunkTestWrite(t, dir, ".gitattributes", "notes.txt filter="+filter+"\n")
		if _, err := hunkTestSnapshot(t, dir, "notes.txt"); err == nil || !strings.Contains(err.Error(), "filtered") {
			t.Fatalf("unexpected %s filter result: %v", filter, err)
		}
	}
}

func TestWebGitHunkRejectsConcurrentWriterAndRawPatch(t *testing.T) {
	dir := hunkTestRepo(t, "base\n")
	hunkTestWrite(t, dir, "notes.txt", "changed\n")
	req := hunkTestRequest(t, dir, 1)
	app := &webApp{studio: newStudioState(dir, "")}
	if !app.studio.tryAcquireWorktreeWrite(dir, "another-writer") {
		t.Fatal("could not lock test workspace")
	}
	defer app.studio.releaseWorktreeWrite(dir, "another-writer")
	body := fmt.Sprintf(`{"rel_path":"notes.txt","preimage_sha256":%q,"index_sha":%q,"hunk_id":%q`,
		req.PreimageSHA, req.IndexSHA, req.HunkID)
	for _, tc := range []struct {
		name, suffix string
		status       int
	}{
		{"concurrent writer", "}", http.StatusConflict},
		{"raw patch", `,"patch":"raw"}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body+tc.suffix))
			app.serveWorkspaceHunkRevert(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
			hunkTestAssertFile(t, dir, "changed\n")
		})
	}
}

func TestWebGitHunkPreviewAndRevertRoutes(t *testing.T) {
	const base = "base\n"
	const marker = "fixture-key-payload"
	dir := hunkTestRepo(t, base)
	const pemKind = "PRIVATE KEY"
	fixture := fmt.Sprintf("-----BEGIN %s-----\n%s\n-----END %[1]s-----\n", pemKind, marker)
	hunkTestWrite(t, dir, "notes.txt", fixture)
	app, err := newConfiguredWebApp("en", testStateDir(t), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	handler := app.handler()
	const preview = "/api/v1/studio/git/hunks?rel_path=notes.txt"
	request := func(method, path string, c *testWebClient, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(body))
		testBrowserRequest(app, r, c)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := request(http.MethodGet, preview, nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preview status = %d", w.Code)
	}
	w := request(http.MethodGet, preview, pairedFor(app), nil)
	var snap gitHunkSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); w.Code != http.StatusOK || err != nil || len(snap.Hunks) != 1 {
		t.Fatalf("preview status = %d, hunks = %d, parse error = %v", w.Code, len(snap.Hunks), err)
	}
	if body := w.Body.String(); strings.Contains(body, marker) || !strings.Contains(body, "[REDACTED]") {
		t.Fatal("preview failed to redact a multiline secret")
	}
	payload, err := json.Marshal(gitHunkRevertRequest{RelPath: snap.RelPath, PreimageSHA: snap.PreimageSHA,
		IndexSHA: snap.IndexSHA, HunkID: snap.Hunks[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodPost, "/api/v1/studio/git/hunk/revert", pairedFor(app), payload); w.Code != http.StatusOK {
		t.Fatalf("revert status = %d: %s", w.Code, w.Body.String())
	}
	hunkTestAssertFile(t, dir, base)
}

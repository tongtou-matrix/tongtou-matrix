package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const wtAPI = "/api/v1/worktrees"

type wtFixture struct {
	app        *webApp
	repo, root string
}

type wtView struct {
	Path, Branch, Head string
	Main               bool `json:"is_main"`
	Protected          bool `json:"is_protected"`
	Managed            bool `json:"is_managed"`
	Dirty              bool `json:"is_dirty"`
	Busy               bool `json:"busy_writer"`
	Current            bool `json:"is_current"`
}

type wtReply struct {
	Git       bool `json:"is_git"`
	Disabled  bool `json:"privileged_disabled"`
	Worktree  wtView
	Worktrees []wtView
	Error     string
}

func (reply wtReply) at(t *testing.T, path string) wtView {
	t.Helper()
	for _, wt := range reply.Worktrees {
		if wt.Path == path {
			return wt
		}
	}
	t.Fatalf("missing %s in %+v", path, reply.Worktrees)
	return wtView{}
}

func newWTFixture(t *testing.T) wtFixture {
	t.Helper()
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	parent := briefTestDir(t)
	repo := filepath.Join(parent, "demo repo")
	hunkTestGit(t, parent, "init", "-q", "-b", "trunk", repo)
	hunkTestWrite(t, repo, "notes.txt", "base\n")
	hunkTestGit(t, repo, "add", "--", "notes.txt")
	wtCommit(t, repo)
	app := makeBriefTestApp(t)
	app.studio = newStudioState(repo, app.state.dir)
	app.worktree = repo
	return wtFixture{app, repo, filepath.Join(parent, ".tongtou-worktrees", filepath.Base(repo))}
}

func wtCommit(t *testing.T, dir string) {
	t.Helper()
	hunkTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.test",
		"commit", "--allow-empty", "-qm", "test")
}

func (f wtFixture) request(t *testing.T, method, path string, payload any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Host = f.app.listenAddr
	r.Header.Set("X-Tongtou-Token", f.app.token)
	r.Header.Set("Origin", f.app.listenOrigin)
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	return r
}

func (f wtFixture) call(t *testing.T, method, path string, payload any, code int) wtReply {
	t.Helper()
	w := recordBrief(f.app, f.request(t, method, path, payload))
	briefStatus(t, w, code)
	var reply wtReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("%s %s: %v: %s", method, path, err, w.Body.String())
	}
	return reply
}

func (f wtFixture) create(t *testing.T, slug string) string {
	t.Helper()
	reply := f.call(t, "POST", wtAPI, map[string]string{"name": slug}, 201)
	path := filepath.Join(f.root, slug)
	item := reply.at(t, path)
	if reply.Worktree != item || item.Branch != "tongtou/"+slug || !item.Managed || item.Main || item.Protected || item.Current || item.Dirty || item.Busy {
		t.Fatalf("unexpected new worktree %+v", reply)
	}
	return path
}

func (f wtFixture) rejectDelete(t *testing.T, route, path string, force bool, code int, want string) {
	t.Helper()
	reply := f.call(t, "DELETE", route, map[string]any{"path": path, "force": force}, code)
	if reply.Error != want {
		t.Fatalf("delete %s: got %q, want %q", path, reply.Error, want)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("rejected deletion lost %s: %v", path, err)
	}
}

func TestWebWorktreeListAndStatic(t *testing.T) {
	f := newWTFixture(t)
	w := recordBrief(f.app, httptest.NewRequest("GET", "/worktrees.js", nil))
	briefStatus(t, w, 200)
	if !strings.Contains(w.Header().Get("Content-Type"), "javascript") || !strings.Contains(w.Body.String(), "/worktrees") {
		t.Fatal("missing worktree JS module")
	}
	w = recordBrief(f.app, httptest.NewRequest("GET", "/drawers.js", nil))
	briefStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), "./worktrees.js") {
		t.Fatal("drawer missing worktree import")
	}
	plain := f.call(t, "GET", wtAPI+"?worktree="+url.QueryEscape(briefTestDir(t)), nil, 200)
	if plain.Git || plain.Worktrees == nil || len(plain.Worktrees) != 0 {
		t.Fatalf("non-repo response %+v", plain)
	}
	view := f.call(t, "GET", "/api/worktrees", nil, 200)
	main := view.at(t, f.repo)
	sha := strings.TrimSpace(string(hunkTestGit(t, f.repo, "rev-parse", "HEAD")))
	if !view.Git || view.Disabled || len(view.Worktrees) != 1 || !main.Main || !main.Current ||
		!main.Protected || main.Managed || main.Dirty || main.Busy || main.Branch != "trunk" ||
		len(main.Head) < 7 || !strings.HasPrefix(sha, main.Head) {
		t.Fatalf("initial view %+v", view)
	}
}

func TestWebWorktreeCreateAndTabSwitch(t *testing.T) {
	f := newWTFixture(t)
	config := filepath.Join(f.repo, ".git", "config")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.TrimSpace(string(hunkTestGit(t, f.repo, "rev-parse", "HEAD")))
	wtCommit(t, f.repo)
	head := hunkTestGit(t, f.repo, "rev-parse", "HEAD")
	path := f.create(t, "A_b-3.4")
	if !bytes.Equal(head, hunkTestGit(t, path, "rev-parse", "HEAD")) {
		t.Fatal("default base did not match HEAD")
	}
	s := f.app.studio
	s.threads = []*studioThread{{ID: "tab", Worktree: f.repo}}
	f.call(t, "POST", "/api/v1/workspace", map[string]any{"path": path, "tab_only": true, "thread_id": "tab"}, 200)
	if th := s.getThread("tab"); s.getWorkspace() != f.repo || th == nil || th.Worktree != path {
		t.Fatal("tab switch changed the default workspace or missed thread")
	}
	other := f.call(t, "POST", "/api/worktrees", map[string]string{"name": "two", "worktree": path, "base_ref": old}, 201)
	second := filepath.Join(f.root, "two")
	if other.Worktree.Path != second || len(other.Worktrees) != 3 ||
		strings.TrimSpace(string(hunkTestGit(t, second, "rev-parse", "HEAD"))) != old {
		t.Fatalf("explicit base or sibling resolution failed: %+v", other)
	}
	view := f.call(t, "GET", wtAPI+"?worktree="+url.QueryEscape(path), nil, 200)
	if !view.at(t, path).Current || !view.at(t, second).Managed || view.at(t, f.repo).Current {
		t.Fatalf("tab selection %+v", view)
	}
	after, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(before, after) || string(hunkTestGit(t, f.repo, "branch", "--show-current")) != "trunk\n" ||
		!bytes.Equal(head, hunkTestGit(t, f.repo, "rev-parse", "HEAD")) || len(hunkTestGit(t, f.repo, "status", "--porcelain")) != 0 {
		t.Fatal("creation modified main worktree or shared config")
	}
}

func TestWebWorktreeInvalidInputs(t *testing.T) {
	f := newWTFixture(t)
	for _, name := range []string{"", "../evil", "--upload-pack=x", "-x", "_x", ".x", "foo/bar", `foo\bar`, "a..b", " a", "x ", "a b", "main", "master", "HEAD", strings.Repeat("x", 50)} {
		w := recordBrief(f.app, f.request(t, "POST", wtAPI, map[string]string{"name": name}))
		if w.Code != 400 {
			t.Errorf("name %q: status %d", name, w.Code)
		}
	}
	for _, ref := range []string{"-f", "--", "HEAD..HEAD", "HEAD ", "x\ty", "x\ny", "x\x00y", "x\x7fy"} {
		w := recordBrief(f.app, f.request(t, "POST", wtAPI, map[string]string{"name": "bad", "base_ref": ref}))
		if w.Code != 400 {
			t.Errorf("base %q: status %d", ref, w.Code)
		}
	}
	if len(hunkTestGit(t, f.repo, "branch", "--list", "tongtou/*")) != 0 {
		t.Fatal("rejected input created a branch")
	}
}

func TestWebWorktreeWriteGuards(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "guard")
	writes := map[string]any{"POST": map[string]string{"name": "blocked"}, "DELETE": map[string]any{"path": target, "force": true}}
	for method, body := range writes {
		for _, change := range []func(*http.Request){
			func(r *http.Request) { r.Host = "localhost:17788" },
			func(r *http.Request) { r.Header.Del("Origin") },
			func(r *http.Request) { r.Header.Add("Origin", f.app.listenOrigin) },
			func(r *http.Request) { r.Header.Set("Origin", "https://example.invalid") },
			func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:17789") },
			func(r *http.Request) { r.Header.Del("Content-Type") },
			func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
			func(r *http.Request) { r.Header.Add("Content-Type", "application/json") },
		} {
			r := f.request(t, method, wtAPI, body)
			change(r)
			briefStatus(t, recordBrief(f.app, r), 403)
		}
		r := f.request(t, method, wtAPI, body)
		r.Header.Del("X-Tongtou-Token")
		briefStatus(t, recordBrief(f.app, r), 401)
	}
	assertDisabled := func() {
		t.Helper()
		for method, body := range writes {
			briefStatus(t, recordBrief(f.app, f.request(t, method, "/api/worktrees", body)), 403)
		}
		view := f.call(t, "GET", wtAPI, nil, 200)
		if !view.Disabled || len(view.Worktrees) != 2 || !view.at(t, target).Managed {
			t.Fatalf("disabled view %+v", view)
		}
	}
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "1")
	assertDisabled()
	t.Setenv("TONGTOU_DISABLE_PRIVILEGED", "")
	briefStatus(t, recordBrief(f.app, f.request(t, "POST", "/api/v1/autonomous/kill-all", map[string]any{})), 200)
	assertDisabled()
	hunkTestAssertFile(t, target, "base\n")
}

func TestWebWorktreeDeleteProtection(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "current")
	f.rejectDelete(t, wtAPI, f.repo, true, 403, "protected_worktree")
	for _, branch := range []string{"main", "master"} {
		path := filepath.Join(f.root, "linked-"+branch)
		hunkTestGit(t, f.repo, "worktree", "add", "-b", branch, "--", path, "HEAD")
		view := f.call(t, "GET", wtAPI, nil, 200).at(t, path)
		if !view.Protected || view.Main || !view.Managed {
			t.Fatalf("branch protection %+v", view)
		}
		f.rejectDelete(t, wtAPI, path, true, 403, "protected_worktree")
	}
	external := filepath.Join(filepath.Dir(f.repo), "external")
	hunkTestGit(t, f.repo, "worktree", "add", "-b", "tongtou/external", "--", external, "HEAD")
	if f.call(t, "GET", wtAPI, nil, 200).at(t, external).Managed {
		t.Fatal("external worktree marked managed")
	}
	f.rejectDelete(t, wtAPI, external, true, 403, "unmanaged_worktree")
	plain := filepath.Join(f.root, "unregistered")
	if err := os.Mkdir(plain, 0700); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, plain, true, 403, "unmanaged_worktree")
	f.rejectDelete(t, wtAPI+"?worktree="+url.QueryEscape(target), target, true, 403, "protected_worktree")
	if _, err := f.app.studio.setWorkspace(target); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, target, true, 403, "protected_worktree")
	f.rejectDelete(t, wtAPI+"?worktree="+url.QueryEscape(f.repo), target, true, 403, "protected_worktree")
}

func TestWebWorktreeSymlinks(t *testing.T) {
	f := newWTFixture(t)
	outside := briefTestDir(t)
	if err := os.Symlink(outside, filepath.Dir(f.root)); err != nil {
		t.Fatal(err)
	}
	briefStatus(t, recordBrief(f.app, f.request(t, "POST", wtAPI, map[string]string{"name": "escape"})), 403)
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("write outside managed root: %v, %v", entries, err)
	}

	g := newWTFixture(t)
	target := g.create(t, "real")
	alias := filepath.Join(g.root, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	g.rejectDelete(t, wtAPI, alias, true, 403, "unmanaged_worktree")
	// The Git registry still lists the original path after a directory swap.
	moved := filepath.Join(filepath.Dir(g.repo), "moved")
	if err := os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, target); err != nil {
		t.Fatal(err)
	}
	g.rejectDelete(t, wtAPI, target, true, 403, "unmanaged_worktree")
	hunkTestAssertFile(t, moved, "base\n")
}

func TestWebWorktreeWriteIsolationAndRevert(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "parallel")
	s := f.app.studio
	if !s.tryAcquireWorktreeWrite(f.repo, "first") {
		t.Fatal("main lock")
	}
	defer s.releaseWorktreeWrite(f.repo, "first")
	if !s.tryAcquireWorktreeWrite(target, "second") {
		t.Fatal("sibling lock collided")
	}
	view := f.call(t, "GET", wtAPI, nil, 200)
	if !view.at(t, target).Busy || !view.at(t, f.repo).Busy {
		t.Fatalf("missing writer %+v", view)
	}
	f.rejectDelete(t, wtAPI, target, true, 409, "worktree_busy")
	hunkTestWrite(t, target, "notes.txt", "change\n")
	revert := map[string]string{"worktree": target, "path": "notes.txt"}
	r := f.request(t, "POST", "/api/v1/workspace/revert", revert)
	briefStatus(t, recordBrief(f.app, r), 409)
	hunkTestAssertFile(t, target, "change\n")
	s.releaseWorktreeWrite(target, "second")
	s.markThreadRun("first", 1)
	defer s.markThreadRun("first", -1)
	f.call(t, "POST", "/api/v1/workspace/revert", revert, 200)
	hunkTestAssertFile(t, target, "base\n")
	nested := filepath.Join(target, "child")
	if !s.tryAcquireWorktreeWrite(nested, "nested") {
		t.Fatal("revert leaked lock")
	}
	defer s.releaseWorktreeWrite(nested, "nested")
	if !f.call(t, "GET", wtAPI, nil, 200).at(t, target).Busy {
		t.Fatal("nested writer missed")
	}
	f.rejectDelete(t, wtAPI, target, true, 409, "worktree_busy")
}

func TestWebWorktreeDirtyAndBranchCleanup(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "dirty")
	hunkTestWrite(t, target, "local.txt", "keep")
	view := f.call(t, "GET", wtAPI, nil, 200)
	if !view.at(t, target).Dirty || view.at(t, f.repo).Dirty {
		t.Fatalf("unexpected dirty flags %+v", view)
	}
	f.rejectDelete(t, wtAPI, target, false, 409, "worktree_dirty")
	if data, err := os.ReadFile(filepath.Join(target, "local.txt")); err != nil || string(data) != "keep" {
		t.Fatal("unconfirmed deletion lost data")
	}
	updated := f.call(t, "DELETE", "/api/worktrees", map[string]any{"path": target, "force": true}, 200)
	if len(updated.Worktrees) != 1 || !updated.at(t, f.repo).Main || len(hunkTestGit(t, f.repo, "branch", "--list", "tongtou/dirty")) != 0 {
		t.Fatalf("stale worktree or merged branch %+v", updated)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("worktree still on disk")
	}
	target = f.create(t, "unique")
	wtCommit(t, target)
	tip := hunkTestGit(t, target, "rev-parse", "HEAD")
	updated = f.call(t, "DELETE", wtAPI, map[string]string{"path": target}, 200)
	if len(updated.Worktrees) != 1 || !bytes.Equal(tip, hunkTestGit(t, f.repo, "rev-parse", "refs/heads/tongtou/unique")) {
		t.Fatal("clean removal lost unmerged tip")
	}
}

func TestWebWorktreeStaleRegistration(t *testing.T) {
	f := newWTFixture(t)
	path := f.create(t, "old")
	if err := os.Rename(path, filepath.Join(filepath.Dir(f.repo), "moved")); err != nil {
		t.Fatal(err)
	}
	// A new, unrelated repository occupying the registered path must survive force.
	hunkTestGit(t, filepath.Dir(f.repo), "init", "-q", path)
	hunkTestWrite(t, path, "notes.txt", "foreign")
	f.rejectDelete(t, wtAPI, path, true, 403, "unmanaged_worktree")
	hunkTestAssertFile(t, path, "foreign")
}

func TestWebWorktreeIgnoredData(t *testing.T) {
	f := newWTFixture(t)
	path := f.create(t, "ignored")
	hunkTestWrite(t, f.repo, ".git/info/exclude", "local.txt\n")
	hunkTestWrite(t, path, "local.txt", "keep")
	if len(hunkTestGit(t, path, "status", "--porcelain")) != 0 {
		t.Fatal("expected only ignored changes")
	}
	if !f.call(t, "GET", wtAPI, nil, 200).at(t, path).Dirty {
		t.Fatal("ignored data loss not reported to UI")
	}
	f.rejectDelete(t, wtAPI, path, false, 409, "worktree_dirty")
}

func TestWebWorktreeConcurrentCreate(t *testing.T) {
	f := newWTFixture(t)
	start := make(chan struct{})
	results := make(chan int, 2)
	for range 2 {
		r := f.request(t, "POST", wtAPI, map[string]string{"name": "same"})
		go func() {
			<-start
			results <- recordBrief(f.app, r).Code
		}()
	}
	close(start)
	first, second := <-results, <-results
	if second == 201 {
		first, second = second, first
	}
	if first != 201 || (second != 403 && second != 409) {
		t.Fatalf("expected exactly one successful creation, got %d and %d", first, second)
	}
	view := f.call(t, "GET", wtAPI, nil, 200)
	if len(view.Worktrees) != 2 || view.at(t, filepath.Join(f.root, "same")).Busy {
		t.Fatalf("duplicate checkout or leaked lock %+v", view)
	}
}

func TestWebWorktreeActiveReaderAndChangedBranch(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "reader")
	s := f.app.studio
	s.threads = []*studioThread{{ID: "reading", Worktree: target}}
	s.markThreadRun("reading", 1)
	f.rejectDelete(t, wtAPI, target, true, 403, "protected_worktree")
	s.markThreadRun("reading", -1)
	trees, err := s.worktreeSnapshot(t.Context(), f.repo)
	if err != nil || len(trees) != 2 {
		t.Fatalf("snapshot: %v %v", trees, err)
	}
	hunkTestGit(t, target, "switch", "-c", "main")
	w := httptest.NewRecorder()
	if f.app.removeWorktree(t.Context(), w, f.repo, trees[1], true) || w.Code != 403 {
		t.Fatalf("removed changed checkout: %d", w.Code)
	}
	hunkTestAssertFile(t, target, "base\n")
}

func TestWebWorktreeRevertIgnoresInheritedGitPaths(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "local")
	hunkTestWrite(t, target, "notes.txt", "change\n")
	hunkTestWrite(t, f.repo, "notes.txt", "preserve\n")
	t.Setenv("GIT_DIR", filepath.Join(f.repo, ".git"))
	t.Setenv("GIT_WORK_TREE", f.repo)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(f.repo, ".git", "index"))
	f.call(t, "POST", "/api/v1/workspace/revert", map[string]string{"worktree": target, "path": "notes.txt"}, 200)
	hunkTestAssertFile(t, target, "base\n")
	hunkTestAssertFile(t, f.repo, "preserve\n")
}

package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeGuardForceDisabled(t *testing.T) {
	f := newWTFixture(t)
	target := f.create(t, "keep")
	file, receipt := receiptFixture(t, f, target)
	writePRFixture(t, file, receipt)
	for _, route := range []string{wtAPI, "/api/worktrees"} {
		f.rejectDelete(t, route, target, true, 409, "force_disabled")
		hunkTestWrite(t, target, "notes.txt", "local changes")
		reply := f.call(t, "DELETE", route, map[string]any{"path_id": wtDisplayID(target), "force": true, "ack_conflicts": true}, 409)
		if reply.Error != "force_disabled" {
			t.Fatal(reply.Error)
		}
		f.rejectDelete(t, route, target, false, 409, "worktree_dirty")
		hunkTestAssertFile(t, target, "local changes")
	}
}

func TestWorktreeGuardUnmerged(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "unmerged")
	wtCommit(t, dir)
	file, rec := receiptFixture(t, f, dir)
	for _, state := range []string{"none", "closed", "merged"} {
		rec.PRState = state
		writePRFixture(t, file, rec)
		f.rejectDelete(t, wtAPI, dir, false, 409, "worktree_unmerged")
	}
	hunkTestAssertFile(t, dir, "base\n")
}

func TestWorktreeGuardSwap(t *testing.T) {
	for _, which := range []string{"target", "root", "gitfile", "admin", "gitdir", "commondir", "same_bytes_new_inode", "branch", "head", "base"} {
		t.Run(which, func(t *testing.T) {
			f := newWTFixture(t)
			dir := f.create(t, "swap")
			p, err := f.app.studio.pinWorkspace(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			admin := strings.TrimSpace(string(hunkTestGit(t, dir, "rev-parse", "--absolute-git-dir")))
			meta := filepath.Join(dir, ".git")
			switch which {
			case "branch":
				hunkTestGit(t, dir, "switch", "-c", "other")
			case "head":
				wtCommit(t, dir)
			case "base":
				wtCommit(t, f.repo)
			case "same_bytes_new_inode":
				data, err := os.ReadFile(meta)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(meta, meta+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(meta, data, 0600); err != nil {
					t.Fatal(err)
				}
			default:
				name := map[string]string{"target": dir, "root": f.root, "gitfile": meta, "admin": admin,
					"gitdir": filepath.Join(admin, "gitdir"), "commondir": filepath.Join(admin, "commondir")}[which]
				if err := os.Rename(name, name+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(name+".old", name); err != nil {
					t.Fatal(err)
				}
			}
			if p.verify(t.Context()) {
				t.Fatal("accepted replacement")
			}
			if which == "target" || which == "root" || which == "gitfile" {
				f.call(t, "POST", "/api/v1/workspace", map[string]string{"path": dir}, 409)
				if f.app.studio.getWorkspace() != f.repo {
					t.Fatal("changed default")
				}
			}
			hunkTestAssertFile(t, dir, "base\n")
		})
	}
}

func TestEnvConflictReportOnly(t *testing.T) {
	f := newWTFixture(t)
	hunkTestWrite(t, f.repo, ".git/info/exclude", "ignored/\n")
	if err := os.Mkdir(filepath.Join(f.repo, "ignored"), 0700); err != nil {
		t.Fatal(err)
	}
	names := []string{".env", ".env.local", "ignored/value", "new\nfile"}
	for _, name := range names {
		hunkTestWrite(t, f.repo, name, "source secret")
	}
	original := hunkTestGit(t, f.repo, "stash", "list")
	dir := f.create(t, "separate")
	for _, name := range names {
		if !absentWorktree(filepath.Join(dir, name)) {
			t.Fatal("copied local file")
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "ignored"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		hunkTestWrite(t, dir, name, "target secret")
	}
	reply := recordBrief(f.app, f.request(t, "POST", "/api/v1/workspace", map[string]any{"path": dir, "tab_only": true}))
	briefStatus(t, reply, 200)
	var report struct{ Conflicts []wtRisk }
	if json.Unmarshal(reply.Body.Bytes(), &report) != nil || len(report.Conflicts) != 8 {
		t.Fatal("missing conflict records", len(report.Conflicts))
	}
	expected := map[string]bool{}
	for _, root := range []string{f.repo, dir} {
		for _, name := range names {
			expected[wtDisplayID(filepath.Join(root, name))] = true
		}
	}
	counts := map[string]int{}
	for _, risk := range report.Conflicts {
		if !risk.Collision || risk.Action != "report_only" || len(risk.PathID) != 16 {
			t.Fatal(risk)
		}
		if !expected[risk.PathID] {
			t.Fatalf("missing or duplicate absolute file ID %s", risk.PathID)
		}
		delete(expected, risk.PathID)
		counts[risk.Class]++
	}
	if counts["env"] != 4 || counts["ignored"] != 2 || counts["untracked"] != 2 {
		t.Fatal(counts)
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "worktree_dirty")
	for _, name := range names {
		for root, want := range map[string]string{f.repo: "source secret", dir: "target secret"} {
			data, err := os.ReadFile(filepath.Join(root, name))
			if err != nil || string(data) != want {
				t.Fatal("changed local file")
			}
		}
	}
	if !bytes.Equal(original, hunkTestGit(t, f.repo, "stash", "list")) {
		t.Fatal("unexpected stash")
	}
}

func TestWorktreeGuardConcurrentRemoval(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "race")
	file, rec := receiptFixture(t, f, dir)
	writePRFixture(t, file, rec)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		req := f.request(t, "DELETE", wtAPI, map[string]string{"path_id": wtDisplayID(dir)})
		go func() { <-start; results <- recordBrief(f.app, req) }()
	}
	close(start)
	a, b := (<-results).Code, (<-results).Code
	if b == 200 {
		a, b = b, a
	}
	if a != 200 || b != 409 && b != 403 || !absentWorktree(dir) || f.app.studio.isWorktreeBusy(dir) {
		t.Fatal(a, b)
	}
}

func TestWorktreeGuardNoSilentLoss(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "empty")
	file, rec := receiptFixture(t, f, dir)
	writePRFixture(t, file, rec)
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "worktree_dirty")
	if err := os.Remove(filepath.Join(dir, "empty")); err != nil {
		t.Fatal(err)
	}
	hunkTestGit(t, dir, "update-index", "--assume-unchanged", "notes.txt")
	hunkTestWrite(t, dir, "notes.txt", "hidden change")
	f.rejectDelete(t, wtAPI, dir, false, 409, "worktree_dirty")
	hunkTestAssertFile(t, dir, "hidden change")
}

func TestWorktreeGuardConcurrentCommonLock(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "owned")
	p, err := f.app.studio.pinWorkspace(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if !p.lock() {
		t.Fatal("lock unavailable")
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "worktree_busy")
	hunkTestAssertFile(t, dir, "base\n")
}

func TestWorktreeBindingKeepsOldSelection(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "bind")
	s := f.app.studio
	s.threads = []*studioThread{{ID: "thread", Worktree: f.repo}}
	input := map[string]string{"thread_id": "thread", "path": dir}
	s.markThreadRun("thread", 1)
	f.call(t, "POST", "/api/v1/workspace", input, 409)
	s.markThreadRun("thread", -1)
	if !s.tryAcquireWorktreeWrite(dir, "tester") {
		t.Fatal("missing lock")
	}
	f.call(t, "POST", "/api/v1/workspace", input, 409)
	s.releaseWorktreeWrite(dir, "tester")
	if s.publishBinding("thread", dir, "stale", f.repo, false) ||
		s.publishBinding("thread", dir, f.repo, "stale", false) {
		t.Fatal("published stale binding")
	}
	if s.getThread("thread").Worktree != f.repo || s.getWorkspace() != f.repo {
		t.Fatal("binding changed")
	}
	plain := briefTestDir(t)
	f.call(t, "POST", "/api/v1/workspace", map[string]string{"path": plain}, 200)
	if s.getWorkspace() != plain || !s.validSelection(t.Context(), plain) {
		t.Fatal("plain workspace unavailable")
	}
	f.call(t, "POST", "/api/v1/workspace", map[string]string{"path": dir}, 200)
	if s.getWorkspace() != dir {
		t.Fatal("failed to bind managed checkout")
	}
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if s.validSelection(t.Context(), dir) {
		t.Fatal("accepted unrelated directory")
	}
}

func TestWorktreeGuardReceiptReplaced(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "recheck")
	file, rec := receiptFixture(t, f, dir)
	writePRFixture(t, file, rec)
	p, err := f.app.studio.pinWorkspace(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if !p.lock() {
		t.Fatal("common lock")
	}
	proof, code := p.proof(t.Context(), f.app.studio.stateDir, false)
	if code != "" {
		t.Fatal(code)
	}
	rec.PRState = "open"
	writePRFixture(t, file, rec)
	w := httptest.NewRecorder()
	if f.app.removePinned(t.Context(), w, p, proof, 0) || w.Code != 409 || !strings.Contains(w.Body.String(), "pr_unknown") {
		t.Fatal(w.Code)
	}
	hunkTestAssertFile(t, dir, "base\n")
}

func TestWorktreeGuardMalformedList(t *testing.T) {
	head := strings.Repeat("1", 40)
	record := "worktree /sample\x00HEAD " + head + "\x00branch refs/heads/trunk\x00\x00"
	for _, bad := range []string{record[:len(record)-1], record + record, strings.Replace(record, head, "invalid", 1), strings.Replace(record, "branch ", "", 1)} {
		if _, err := parseWorktreeList(bad, "/sample"); err == nil {
			t.Fatal("malformed list accepted")
		}
	}
}

func TestEnvConflictTrackedBase(t *testing.T) {
	f := newWTFixture(t)
	hunkTestWrite(t, f.repo, ".env.local", "fixture")
	hunkTestGit(t, f.repo, "add", "-f", ".env.local")
	wtCommit(t, f.repo)
	w := recordBrief(f.app, f.request(t, "POST", wtAPI, map[string]string{"name": "no-copy"}))
	briefStatus(t, w, 409)
	if !absentWorktree(filepath.Join(f.root, "no-copy")) || strings.Contains(w.Body.String(), ".env") ||
		strings.Contains(w.Body.String(), f.repo) || !strings.Contains(w.Body.String(), "report_only") {
		t.Fatal("unsafe report or checkout")
	}
}

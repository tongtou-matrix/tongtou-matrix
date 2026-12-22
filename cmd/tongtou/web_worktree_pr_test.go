package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func receiptFixture(t *testing.T, f wtFixture, dir string) (string, cleanupReceipt) {
	t.Helper()
	tree := f.call(t, "GET", wtAPI, nil, 200).at(t, dir)
	now := time.Now().UTC()
	rec := cleanupReceipt{Repository: digestHex([]byte(filepath.Join(f.repo, ".git") + "\x00")), Branch: tree.Branch,
		Head: tree.Head, Base: "trunk", BaseHead: strings.TrimSpace(string(hunkTestGit(t, f.repo, "rev-parse", "HEAD"))), PRState: "merged",
		CheckedAt: now, Expires: now.Add(4 * time.Minute)}
	root := filepath.Join(f.app.studio.stateDir, "worktree-cleanup")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, digestHex([]byte(rec.Repository+"\x00"+tree.Branch))+".json"), rec
}

func writePRFixture(t *testing.T, path string, rec cleanupReceipt) {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPRReceiptDenials(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "review")
	file, good := receiptFixture(t, f, dir)
	f.rejectDelete(t, wtAPI, dir, false, 409, "pr_unknown")
	for _, tc := range []struct {
		name, want string
		alter      func(*cleanupReceipt)
	}{
		{"open", "pr_open", func(r *cleanupReceipt) { r.PRState = "open" }},
		{"unknown", "pr_unknown", func(r *cleanupReceipt) { r.PRState = "unknown" }},
		{"expired", "pr_expired", func(r *cleanupReceipt) { r.Expires = r.CheckedAt }},
		{"stale", "pr_expired", func(r *cleanupReceipt) { r.CheckedAt = r.CheckedAt.Add(-6 * time.Minute) }},
		{"future", "pr_expired", func(r *cleanupReceipt) { r.CheckedAt = r.CheckedAt.Add(time.Hour) }},
		{"wrong_head", "pr_mismatch", func(r *cleanupReceipt) { r.Head = "stale" }},
		{"wrong_branch", "pr_mismatch", func(r *cleanupReceipt) { r.Branch = "trunk" }},
		{"wrong_repository", "pr_mismatch", func(r *cleanupReceipt) { r.Repository = "other" }},
		{"wrong_base", "pr_mismatch", func(r *cleanupReceipt) { r.BaseHead = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := good
			tc.alter(&rec)
			writePRFixture(t, file, rec)
			f.rejectDelete(t, wtAPI, dir, false, 409, tc.want)
			hunkTestAssertFile(t, dir, "base\n")
			if string(hunkTestGit(t, f.repo, "rev-parse", "refs/heads/"+good.Branch)) != good.Head+"\n" {
				t.Fatal("ref changed")
			}
		})
	}
}

func TestPRReceiptFileProtection(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "private")
	file, rec := receiptFixture(t, f, dir)
	writePRFixture(t, file, rec)
	raw, _ := os.ReadFile(file)
	if err := os.WriteFile(file, append([]byte(`{"pr_state":"open",`), raw[1:]...), 0600); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "pr_unknown")
	writePRFixture(t, file, rec)
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "pr_unknown")
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file, file+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".saved", file); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "pr_unknown")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file+".saved", file); err != nil {
		t.Fatal(err)
	}
	f.rejectDelete(t, wtAPI, dir, false, 409, "pr_unknown")
}

func TestPRReceiptRepositoryIsolation(t *testing.T) {
	f := newWTFixture(t)
	path, first := receiptFixture(t, f, f.create(t, "shared"))
	second := first
	second.Repository = digestHex([]byte("another repository"))
	second.PRState = "closed"
	state := f.app.studio.stateDir
	writePRFixture(t, path, first)
	if _, err := readCleanupReceipt(state, second); !os.IsNotExist(err) {
		t.Fatal("another repository supplied the receipt", err)
	}
	key := second.Repository + "\x00" + second.Branch
	writePRFixture(t, filepath.Join(filepath.Dir(path), digestHex([]byte(key))+".json"), second)
	for _, want := range []cleanupReceipt{first, second} {
		got, err := readCleanupReceipt(state, want)
		if err != nil || !got.sameAs(want) {
			t.Fatal("wrong repository receipt", err)
		}
	}
}

func TestPRReceiptMergedRemoval(t *testing.T) {
	f := newWTFixture(t)
	cfg := filepath.Join(f.repo, ".git", "config")
	before, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := f.create(t, "merged")
	wtCommit(t, dir)
	hunkTestGit(t, f.repo, "merge", "--ff-only", "tongtou/merged")
	file, rec := receiptFixture(t, f, dir)
	offset := time.FixedZone("test", 5*3600+45*60)
	utc := rec
	rec.CheckedAt, rec.Expires = rec.CheckedAt.In(offset), rec.Expires.In(offset)
	if !rec.sameAs(utc) {
		t.Fatal("equivalent instants differ")
	}
	utc.Expires = utc.Expires.Add(time.Second)
	if rec.sameAs(utc) {
		t.Fatal("expiry change ignored")
	}
	writePRFixture(t, file, rec)
	reply := f.call(t, "DELETE", "/api/worktrees", map[string]string{"path_id": wtDisplayID(dir)}, 200)
	if len(reply.Worktrees) != 1 || !absentWorktree(dir) || len(hunkTestGit(t, f.repo, "branch", "--list", rec.Branch)) != 0 {
		t.Fatal("checkout or merged ref retained")
	}
	after, err := os.ReadFile(cfg)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("shared Git config changed")
	}
	hunkTestAssertFile(t, f.repo, "base\n")
}

func TestPRReceiptExplicitOnlineOnly(t *testing.T) {
	f := newWTFixture(t)
	dir := f.create(t, "online")
	hunkTestGit(t, f.repo, "remote", "add", "origin", "https://github.com/example/fixture.git")
	bin := briefTestDir(t)
	log := filepath.Join(bin, "called")
	fake := "#!/bin/sh\ntouch '" + log + "'\nprintf '%s' '[{\"state\":\"OPEN\"}]'\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.rejectDelete(t, wtAPI, dir, false, 409, "pr_unknown")
	if !absentWorktree(log) {
		t.Fatal("automatic online check")
	}
	reply := f.call(t, "DELETE", wtAPI, map[string]any{"path_id": wtDisplayID(dir), "online_pr": true}, 409)
	if reply.Error != "pr_open" || absentWorktree(log) || absentWorktree(dir) {
		t.Fatal(reply.Error)
	}
}

func TestPRReceiptOnlineAmbiguity(t *testing.T) {
	bin := briefTestDir(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	scope := cleanupReceipt{Branch: "tongtou/sample", Head: strings.Repeat("a", 40), Base: "trunk"}
	row := `{"state":"MERGED","baseRefName":"trunk","headRefName":"tongtou/sample","headRefOid":"` + scope.Head + `","isCrossRepository":false}`
	for _, tc := range []struct{ response, want string }{
		{"[]", "pr_unknown"}, {"invalid", "pr_unknown"}, {"[" + row + "," + row + "]", "pr_unknown"},
		{"[" + strings.Replace(row, "false", "true", 1) + "]", "pr_unknown"},
		{"[" + strings.Replace(row, scope.Head, "other", 1) + "]", "pr_unknown"},
		{"[" + strings.Replace(row, "trunk", "other", 1) + "]", "pr_unknown"},
		{"[" + strings.Replace(row, `"baseRefName":"trunk",`, "", 1) + "]", "pr_unknown"},
		{"[" + row + "]", ""},
	} {
		script := "#!/bin/sh\ncase \"$*\" in *--json*baseRefName*) ;; *) exit 1 ;; esac\nprintf '%s' '" + tc.response + "'\n"
		if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		rec, code := lookupWorktreePR(t.Context(), "git@github.com:example/demo.git", scope)
		if code != tc.want || code == "" && rec.check(scope, time.Now()) != "" {
			t.Fatal("wrong online decision", code)
		}
	}
}

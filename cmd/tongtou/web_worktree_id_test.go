package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const wtWorkspaceAPI = "/api/v1/workspace"

func TestWebWorktreePathIDs(t *testing.T) {
	f := newWTFixture(t)
	root := filepath.Dir(f.repo)
	check := func(method, url string, payload any, status int) []byte {
		t.Helper()
		w := recordBrief(f.app, f.request(t, method, url, payload))
		briefStatus(t, w, status)
		data := w.Body.Bytes()
		if bytes.Contains(data, []byte(root)) || bytes.Contains(data, []byte(f.app.studio.stateDir)) {
			t.Fatalf("host path in %s %s", method, url)
		}
		return data
	}
	mainID := wtDisplayID(f.repo)
	check("GET", wtWorkspaceAPI, nil, 200)
	check("GET", wtAPI+"?path_id="+mainID, nil, 200)
	data := check("POST", wtAPI, map[string]string{"name": "redacted", "path_id": mainID}, 201)
	var result wtReply
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.root, "redacted")
	id := result.Worktree.PathID
	if id != wtDisplayID(dir) || result.at(t, dir).PathID != id {
		t.Fatal("unexpected path_id")
	}
	if bytes.Contains(data, []byte(`"path":`)) {
		t.Fatal("unexpected path field")
	}
	check("GET", wtWorkspaceAPI+"?path_id="+id, nil, 200)
	// Bind a separate checkout so the runner's tab lease does not mask deletion.
	check("POST", wtWorkspaceAPI, map[string]any{"path_id": mainID, "tab_only": true}, 200)
	file, rec := receiptFixture(t, f, dir)
	writePRFixture(t, file, rec)
	check("DELETE", wtAPI, map[string]string{"path": dir}, 400)
	check("DELETE", wtAPI+"?path_id="+mainID, map[string]string{"path_id": id}, 200)
	if !absentWorktree(dir) {
		t.Fatal("not removed")
	}
	check("POST", wtWorkspaceAPI, map[string]string{"path_id": id}, 400)
}

func TestWorktreeUnknownSelector(t *testing.T) {
	f := newWTFixture(t)
	id := wtDisplayID(f.repo)
	// Even a correctly calculated ID is unavailable before publication.
	f.call(t, "POST", wtWorkspaceAPI, map[string]string{"path_id": id}, 409)
	f.call(t, "GET", wtAPI+"?path_id="+id, nil, 409)
	f.call(t, "POST", wtAPI, map[string]string{"name": "wrong", "path_id": id}, 409)
	f.call(t, "GET", wtAPI, nil, 200)
	f.call(t, "POST", wtWorkspaceAPI, map[string]string{"path": f.repo, "path_id": id}, 409)
	f.call(t, "GET", wtWorkspaceAPI+"?path_id="+id+"&worktree=x", nil, 400)
	s := f.app.studio
	if dir, _, err := s.resolveRequestWorktree(id, "", true); err != nil || dir != f.repo {
		t.Fatal("ID lookup", err)
	}
	if dir, _, err := s.resolveRequestWorktree(wtDisplayID(f.root), "", false); err == nil || dir != "" {
		t.Fatal("unknown ID fell back")
	}
}

func TestWorktreeStoredBinding(t *testing.T) {
	dir := t.TempDir()
	canonical, err := packAbsolute(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := newStudioState(dir, briefTestDir(t))
	th := s.upsertTurnWithWorktree("isolation", "trio", dir, threadTurn{ID: "one", Worktree: dir})
	if th.Worktree != canonical || th.Turns[0].Worktree != canonical || s.getWorkspace() != canonical {
		t.Fatal("inconsistent binding")
	}
	th, _, err = s.tryInitThreadSteps(th.ID, dir, "test", nil)
	if err != nil || th.Worktree != canonical {
		t.Fatal("step binding", err)
	}
	link := filepath.Join(briefTestDir(t), "alias")
	if err := os.Symlink(canonical, link); err != nil {
		t.Fatal(err)
	}
	s.upsertTurnWithWorktree("link", "trio", link, threadTurn{ID: "two"})
	if _, status, err := s.resolveRequestWorktree("", "link", true); err == nil || status != 409 {
		t.Fatal("followed symlink")
	}
}

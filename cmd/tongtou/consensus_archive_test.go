package main

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

func TestArchiveBriefLedgerRequiredBeforePublishing(t *testing.T) {
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	older := &studioThread{ID: "older", Worktree: app.studio.workspace}
	newer := &studioThread{ID: "newer", UpdatedAt: time.Now(), Turns: []threadTurn{{}}}
	app.studio.threads = []*studioThread{newer, older}
	for _, query := range []string{"?thread_id=older", ""} {
		id := briefObject(t, recordBrief(app, briefRequest(app, http.MethodPost, "/preview"+query,
			map[string]string{"direction": "inbound", "text": "ready"})))["preview_id"].(string)
		older.Ledger = transcript.NewConsensusLedger(false)
		for range 2 {
			r := briefRequest(app, http.MethodPost, "/commit"+query, map[string]string{
				"preview_id": id, "request_id": "blocked", "action": "archive",
			})
			briefStatus(t, recordBrief(app, r), http.StatusConflict)
		}
	}
	root := filepath.Join(app.state.dir, "briefs")
	got, err := listBriefReceipts(root, briefDigest(app.studio.workspace))
	if err != nil || len(got) != 0 {
		t.Fatalf("blocked commit produced receipts: %v (%v)", got, err)
	}
}

func TestArchiveBriefRechecksLedgerOnReplay(t *testing.T) {
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	thread := &studioThread{ID: "origin"}
	app.studio.threads = []*studioThread{thread, {ID: "other"}}
	p := briefRequest(app, http.MethodPost, "/preview?thread_id=origin",
		map[string]string{"direction": "inbound", "text": "first archive"})
	id := briefObject(t, recordBrief(app, p))["preview_id"].(string)
	commit := func(query, action string, want int) {
		t.Helper()
		r := briefRequest(app, http.MethodPost, "/commit"+query, map[string]string{
			"preview_id": id, "request_id": "same-id", "action": action,
		})
		briefStatus(t, recordBrief(app, r), want)
	}
	const origin = "?thread_id=origin"
	commit(origin, "archive", http.StatusOK)
	commit(origin, "archive", http.StatusOK)
	commit("", "archive", http.StatusConflict)
	thread.Ledger = transcript.NewConsensusLedger(true)
	items := []transcript.ItemSpec{{ItemID: "late", TargetVersion: "v2", ResolutionPath: "review again"}}
	if err := thread.Ledger.Report("lead", items); err != nil {
		t.Fatal(err)
	}
	commit(origin, "archive", http.StatusConflict)
	commit("?thread_id=other", "archive", http.StatusConflict)
	commit(origin, "review", http.StatusConflict)
}

func TestArchiveBriefLegacyRetryUsesWorkspaceScope(t *testing.T) {
	app := makeBriefTestApp(t)
	briefTestRequireStore(t, app.state.dir)
	ws := briefDigest(app.studio.workspace)
	old := briefReceipt{
		briefMetadata: briefMetadata{
			ID: briefDigest(ws + ":legacy"), SHA16: briefDigest("old")[:16], State: "stored", Action: "archive",
		},
		Text: "old", WorkspaceID: ws,
	}
	if _, status := publishBriefReceipt(filepath.Join(app.state.dir, "briefs"), old, nil); status != http.StatusOK {
		t.Fatalf("legacy archive fixture status %d", status)
	}
	other := &studioThread{ID: "other", Worktree: briefTestDir(t), Ledger: transcript.NewConsensusLedger(false)}
	app.studio.threads = []*studioThread{{ID: "active"}, other}
	retry := func(want int) {
		t.Helper()
		r := briefRequest(app, http.MethodPost, "/commit?thread_id=active", map[string]string{
			"preview_id": "expired", "request_id": "legacy", "action": "archive",
		})
		briefStatus(t, recordBrief(app, r), want)
	}
	retry(http.StatusOK)
	other.Worktree = app.studio.workspace
	retry(http.StatusConflict)
}

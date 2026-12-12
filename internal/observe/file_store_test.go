//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly || solaris

package observe

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func testFileStore(t *testing.T) (*FileStore, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return store, filepath.Join(dir, "audit.jsonl")
}

func TestFileStoreRestart(t *testing.T) {
	store, path := testFileStore(t)
	ctx := context.Background()
	report, err := NewCollector(store).QueryAuditChain(ctx, 10)
	if err != nil || !report.Valid || report.Count != 0 || report.LatestAuditHash != "" {
		t.Fatalf("empty audit: %+v, %v", report, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode: %v, %v", info, err)
	}
	task := TaskRecord{TaskID: "a", State: "pending", StageID: "preview"}
	for i := 1; i <= 2; i++ {
		if i == 2 {
			task.State, task.StageID = "complete", "committed"
		}
		event, err := store.Append(task, "run", "local", `{"route":"sim:offline"}`)
		if err != nil || event.Seq != int64(i) {
			t.Fatalf("append: %+v, %v", event, err)
		}
	}
	before, err := NewCollector(store).Collect(ctx, "a", nil)
	if err != nil || !before.AuditChainValid || before.LatestAuditHash == "" {
		t.Fatalf("collect: %+v, %v", before, err)
	}
	reopened, err := NewFileStore(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	after, err := NewCollector(reopened).Collect(ctx, "a", nil)
	if err != nil || before.SnapshotID != after.SnapshotID || after.AuditChainCount != 2 ||
		after.State != task.State || before.LatestAuditHash != after.LatestAuditHash {
		t.Fatalf("restart: %+v, %v", after, err)
	}
	tasks, err := reopened.ListTasks()
	if err != nil || len(tasks) != 1 || tasks[0] != task {
		t.Fatalf("tasks: %+v, %v", tasks, err)
	}
	events, err := reopened.ListEvents("a", 0)
	if err != nil || len(events) != 2 || events[1].PayloadSummaryJSON != `{"route":"sim:offline"}` {
		t.Fatalf("events: %+v, %v", events, err)
	}
	actions, err := reopened.ListExternalActions("a")
	if err != nil || actions == nil || len(actions) != 0 || after.Leases == nil ||
		after.Approvals == nil || after.FileLocks == nil || after.CouncilVerdicts == nil {
		t.Fatal("unavailable metadata should be empty lists")
	}
}

func TestFileStoreTamper(t *testing.T) {
	store, path := testFileStore(t)
	task := TaskRecord{TaskID: "a", State: "done"}
	for range 2 {
		if _, err := store.Append(task, "pack", "local", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] ^= 1
		if _, err := replayAudit(bytes.NewReader(raw)); err == nil {
			t.Fatalf("accepted mutation at byte %d", i)
		}
		raw[i] ^= 1
	}
	// Edit a task field without breaking JSON syntax, then truncate the
	// final newline. Both failures must stop all reads and further writes.
	edited := bytes.Clone(raw)
	edited[bytes.LastIndex(raw, []byte("done"))] ^= 1
	for _, damaged := range [][]byte{edited, raw[:len(raw)-1]} {
		if err := os.WriteFile(path, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		if n, err := store.VerifyAuditChain(); err == nil || n != 1 {
			t.Fatalf("verified prefix: %d, %v", n, err)
		}
		report, err := NewCollector(store).QueryAuditChain(context.Background(), 100)
		if err == nil || report.Valid || report.FirstError == nil || report.Count != 1 {
			t.Fatalf("corrupted audit: %+v, %v", report, err)
		}
		if _, err := store.GetTask("a"); err == nil {
			t.Fatal("returned task from broken chain")
		}
		if _, err := store.Append(task, "pack", "local", "{}"); err == nil {
			t.Fatal("appended to broken chain")
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, damaged) {
			t.Fatal("changed corrupted journal")
		}
	}
}

func TestFileStoreConcurrent(t *testing.T) {
	store, path := testFileStore(t)
	var wg sync.WaitGroup
	const count = 100
	for i := range count {
		wg.Go(func() {
			writer, err := NewFileStore(filepath.Dir(path))
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := writer.Append(TaskRecord{TaskID: fmt.Sprint(i)}, "run", "local", "{}"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rows, n, err := store.VerifiedAuditSnapshot()
	if err != nil || len(rows) != count || n != count {
		t.Fatalf("chain after concurrent writes: %d, %v", n, err)
	}
	tasks, err := store.ListTasks()
	if err != nil || len(tasks) != count {
		t.Fatalf("missing tasks: %d, %v", len(tasks), err)
	}
}

func TestFileStoreUnsafeJournal(t *testing.T) {
	store, path := testFileStore(t)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Snapshot(); err == nil {
		t.Fatal("accepted public audit file")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	target := path + ".old"
	if err := os.Link(path, target); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Snapshot(); err == nil {
		t.Fatal("accepted hard link")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyAuditChain(); err == nil {
		t.Fatal("silently reset missing journal")
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(filepath.Dir(path)); err == nil {
		t.Fatal("accepted symbolic link")
	}
}

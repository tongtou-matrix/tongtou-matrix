package observe

import (
	"context"
	"math"
	"regexp"
	"sync"
	"testing"
)

var snapshotIDPattern = regexp.MustCompile(`^snap-[0-9a-f]{16}$`)

func TestAuditSnapshotAdvancesAndDetectsTamper(t *testing.T) {
	st, _ := observeStore(t)
	if _, err := st.AppendEventAndAudit("task", "test.one", "agy", `{"step":1}`, "", ""); err != nil {
		t.Fatal(err)
	}
	first, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || !first.AuditChainValid || first.AuditChainCount != 1 || !snapshotIDPattern.MatchString(first.SnapshotID) {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || again.SnapshotID != first.SnapshotID {
		t.Fatalf("unstable snapshot: %+v %v", again, err)
	}
	if _, err := st.AppendEventAndAudit("task", "test.two", "codex", `{"step":2}`, "", ""); err != nil {
		t.Fatal(err)
	}
	second, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || second.AuditChainCount != 2 || second.SnapshotID == first.SnapshotID {
		t.Fatalf("unchanged snapshot: %+v %v", second, err)
	}
	st.mu.Lock()
	st.events[0].PayloadSummaryJSON = `{"step":999}`
	st.mu.Unlock()
	bad, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err == nil || bad.AuditChainValid {
		t.Fatalf("tamper missed: %+v %v", bad, err)
	}
	doctor, err := NewCollector(st).Diagnose(context.Background(), "0.2.1", "en", "SINGLE_UID_MAC_SANDBOX_KEY_ISOLATION_PARTIAL")
	if err != nil || doctor.Healthy {
		t.Fatalf("doctor missed tamper: %+v %v", doctor, err)
	}
}

func TestConcurrentCollectAndAppend(t *testing.T) {
	st, _ := observeStore(t)
	if _, err := st.AppendEventAndAudit("task", "init", "agy", `{}`, "", ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				report, err := NewCollector(st).QueryAuditChain(context.Background(), math.MaxInt)
				if err != nil || !report.Valid || report.Count != len(report.Entries) || report.LatestAuditHash != report.Entries[len(report.Entries)-1].EntryHash {
					errCh <- context.Canceled
					return
				}
				snap, err := NewCollector(st).Collect(context.Background(), "task", nil)
				if err != nil {
					errCh <- err
					return
				}
				if !snap.AuditChainValid || !snapshotIDPattern.MatchString(snap.SnapshotID) {
					errCh <- context.Canceled
					return
				}
			}
		}()
	}
	for i := 0; i < 12; i++ {
		if _, err := st.AppendEventAndAudit("task", "tick", "codex", `{}`, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	final, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || final.AuditChainCount != 13 {
		t.Fatalf("final: %+v %v", final, err)
	}
}

func TestAuditChainBindsBodyReferenceAndDigest(t *testing.T) {
	st, _ := observeStore(t)
	event, err := st.AppendEventAndAudit("task", "artifact", "observer", `{}`, "objects/body-1", "sha256:abc")
	if err != nil || event.BodyRef != "objects/body-1" || event.BodySHA != "sha256:abc" {
		t.Fatalf("body metadata lost: %+v %v", event, err)
	}
	for _, change := range []func(*EventRecord){
		func(e *EventRecord) { e.BodyRef = "objects/forged" },
		func(e *EventRecord) { e.BodySHA = "sha256:forged" },
	} {
		st.mu.Lock()
		original := st.events[0]
		change(&st.events[0])
		st.mu.Unlock()
		if _, err := st.VerifyAuditChain(); err == nil {
			t.Fatal("body metadata tamper accepted")
		}
		st.mu.Lock()
		st.events[0] = original
		st.mu.Unlock()
	}
	if count, err := st.VerifyAuditChain(); err != nil || count != 1 {
		t.Fatalf("original chain invalid: %d %v", count, err)
	}
}

func TestUnknownCostAndBreakerReason(t *testing.T) {
	st, _ := observeStore(t)
	if _, err := st.AppendEventAndAudit("task", "lead.unavailable", "observer", `{"reason":"lead_down"}`, "", ""); err != nil {
		t.Fatal(err)
	}
	snap, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || snap.LastBreakerReason != "lead_unavailable" {
		t.Fatalf("breaker: %+v %v", snap, err)
	}
	st.PutTask(TaskRecord{TaskID: "task", State: "RUNNING", UnknownCostLocked: true})
	locked, err := NewCollector(st).Collect(context.Background(), "task", nil)
	if err != nil || locked.LastBreakerReason != "unknown_cost_locked" {
		t.Fatalf("cost lock: %+v %v", locked, err)
	}
}

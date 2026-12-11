package observe

import (
	"context"
	"testing"
)

func TestV019_AUDD04_CollectScopesLeasesToTask(t *testing.T) {
	st, _ := observeStore(t)
	st.PutTask(TaskRecord{TaskID: "task-b", State: "NEW", StageID: "Prep", LeadSeat: "agy"})
	base := LeaseRecord{PaneID: "%1", SessionName: "session", PanePID: 100, PIDStartUS: 1, LeaseEpoch: 1, Holder: "codex", UIState: "IDLE"}
	for _, tc := range []struct{ pane, task string }{{"%1", ""}, {"%2", "task"}, {"%3", "task-b"}} {
		rec := base
		rec.PaneID, rec.TaskID = tc.pane, tc.task
		st.PutLease(rec)
	}
	for _, tc := range []struct{ task, pane string }{{"task", "%2"}, {"task-b", "%3"}} {
		view, err := NewCollector(st).Collect(context.Background(), tc.task, nil)
		if err != nil || len(view.Leases) != 1 || view.Leases[0].PaneID != tc.pane {
			t.Fatalf("task %s leaked leases: %+v %v", tc.task, view.Leases, err)
		}
	}
}

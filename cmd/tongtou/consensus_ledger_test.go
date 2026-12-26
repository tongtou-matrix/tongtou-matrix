package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

func ledgerPost(t *testing.T, a *webApp, path, fields string, want int) string {
	t.Helper()
	route := "/api/v1/" + path
	handler := desktopBusinessRoutes(a)[route][http.MethodPost]
	if handler == nil {
		t.Fatal(route)
	}
	got := postJSON(handler, route, "{"+fields+"}")
	if got.Code != want {
		t.Fatalf("%s got %d want %d %s", path, got.Code, want, got.Body.String())
	}
	return got.Body.String()
}

const ledgerThread = `"thread_id":"` + parityID + `"`
const ledgerPending = ledgerThread + `,"source_seat":"lead","item_id":"A","target_version":"v1","resolution_path":"verify build"`
const ledgerClose = ledgerThread + `,"expected_slices_closed":0`

func reportClear(t *testing.T, a *webApp, seats ...string) {
	t.Helper()
	for _, role := range seats {
		ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"`+role+`","items":[]`, 200)
	}
}

func assertLedgerBlocks(t *testing.T, a *webApp, closed int) {
	t.Helper()
	before := a.studio.getThread(parityID)
	for range 2 {
		msg := ledgerPost(t, a, "lifecycle/close-step", fmt.Sprintf(`%s,"expected_slices_closed":%d`, ledgerThread, closed), 409)
		if !strings.Contains(msg, "consensus") {
			t.Fatal(msg)
		}
		ledgerPost(t, a, "threads/delete", `"id":"`+parityID+`"`, 409)
	}
	if _, err := a.studio.tryCloseSliceGovernance(parityID, "", "", true); !errors.Is(err, errLedgerBlocked) {
		t.Fatal(err)
	}
	if _, _, err := applyCloseSliceOnThread(before, "", "", false, nil, ""); !errors.Is(err, errLedgerBlocked) {
		t.Fatal(err)
	}
	after := a.studio.getThread(parityID)
	if after.Ledger.Revision != before.Ledger.Revision || (after.Lifecycle != nil && after.Lifecycle.SlicesClosed != closed) {
		t.Fatal("blocked close changed thread")
	}
}

func TestLedgerRegisterAndRestart(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.upsertTurn(parityID, "solo", threadTurn{RunID: "r1", Seats: []threadSeatTurn{{Role: "lead", Status: "done", Output: "preliminary fix"}}})
	if l := a.studio.getThread(parityID).Ledger; l == nil || l.PendingCount() != 1 || l.Items[0].SourceSeat != "lead" {
		t.Fatal(l)
	}
	ledgerPost(t, a, "run/seal", `"run_id":"r1"`, 409)
	ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
	ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
	ledgerPost(t, a, "ledger/pending", ledgerPending+`,"expected_revision":0`, 409)
	ledgerPost(t, a, "ledger/pending", ledgerPending+`,"status":"closed"`, 400)
	for _, fields := range []string{"", `,"items":null`, `,"items":[],"reported_zero":true`} {
		ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"lead"`+fields, 400)
	}
	reportClear(t, a, "lead", "deputy_a")
	a.studio = newStudioState("", dir)
	assertLedgerBlocks(t, a, 0)
	rec := httptest.NewRecorder()
	a.serveUnclosed(rec, httptest.NewRequest("GET", "/api/v1/ledger/unclosed?thread_id="+parityID, nil))
	var view struct {
		Seats   []transcript.SeatReport `json:"seats"`
		Pending int                     `json:"pending_count"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &view) != nil || view.Pending != 2 || len(view.Seats) != 3 ||
		view.Seats[2].Status != transcript.Unreported || view.Seats[0].Status != transcript.ReportedZero {
		t.Fatal(rec.Body)
	}
	reportClear(t, a, "deputy_b")
	assertLedgerBlocks(t, a, 0)
}

func TestUnclosedMissingSeatAndManualClose(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "r1"})
	reportClear(t, a, "lead", "deputy_b")
	assertLedgerBlocks(t, a, 0)
	reportClear(t, a, "deputy_a")
	ledgerPost(t, a, "lifecycle/close-step", ledgerClose, 200)
	ledgerPost(t, a, "lifecycle/close-step", ledgerClose, 409)
	if l := a.studio.getThread(parityID).Ledger; l.Status != transcript.Closed {
		t.Fatal(l)
	}
	ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"lead","items":[{"item_id":"late","target_version":"v2","resolution_path":"verify deploy"}]`, 200)
	ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"lead","items":[]`, 409)
	a.studio = newStudioState("", dir)
	if l := a.studio.getThread(parityID).Ledger; l.Status != transcript.LateItem || l.Seats()[0].OpenCount != 1 {
		t.Fatal(l)
	}
	assertLedgerBlocks(t, a, 1)
}

func TestLedgerQuickConsultAndDetachedCandidate(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	seats := []threadSeatTurn{
		{Role: "lead", Status: "done", Output: "proposed release"},
		{Role: "deputy_b", Phase: "quick_consult", Status: "done", Output: "suggestion"},
	}
	a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "q1", Pipeline: "blind", Seats: seats})
	l := a.studio.getThread(parityID).Ledger
	if l == nil || l.PendingCount() != 1 || l.Items[0].SourceSeat != "lead" ||
		!strings.Contains(l.Items[0].ResolutionPath, wholeFileDigest(seats[0].Output)) {
		t.Fatal(l)
	}
	a.recordStreamAuditAndSeal("lost", "task", "solo", false, seats[:1])
	if _, err := a.sealWithLedger("lost"); !errors.Is(err, errLedgerBlocked) {
		t.Fatalf("detached candidate: %v", err)
	}
}

func TestLedgerLegacyVerdictAndCorruptRestart(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "legacy"})
	if _, err := a.studio.tryCloseSliceGovernance(parityID, "verified", "", false); err != nil {
		t.Fatal(err)
	}
	reportClear(t, a, "lead")
	if l := a.studio.getThread(parityID).Ledger; l.Status != transcript.PendingConsensus {
		t.Fatal(l)
	}
	ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
	th := a.studio.getThread(parityID)
	if th.Ledger.Status != transcript.LateItem || th.Lifecycle.LatestHandoffBrief != "" {
		t.Fatal(th)
	}
	th.Ledger = nil
	raw, err := json.Marshal([]*studioThread{th})
	if err != nil {
		t.Fatal(err)
	}
	path := a.studio.threadsPath()
	for _, bad := range [][]byte{raw, []byte("[{")} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		a.studio = newStudioState("", dir)
		ledgerPost(t, a, "lifecycle/close-step", ledgerThread+`,"expected_slices_closed":1`, 409)
		ledgerPost(t, a, "threads/delete", `"id":"`+parityID+`"`, 409)
		if got, err := os.ReadFile(path); err != nil || string(got) != string(bad) {
			t.Fatal("corrupt evidence overwritten")
		}
	}
}

func runLedgerVote(t *testing.T, a *webApp, turn threadTurn, omit bool) bool {
	t.Helper()
	a.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
		switch {
		case strings.Contains(s.Prompt, "Phase 4"):
			emit(withDeclaredVoteDigest(s.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: confirmed by "+s.Role), false)
		case strings.Contains(s.Prompt, "Phase 3"):
			_, manifest, ok := strings.Cut(s.Prompt, "these exact lines:\n")
			if !ok {
				t.Error("missing ledger manifest")
			}
			if omit {
				manifest, _, _ = strings.Cut(manifest, "\n")
			}
			emit("Decision resolved and verified\n"+manifest+"\n", false)
		default:
			emit("review complete", false)
		}
		return nil
	}
	ok, err, events := runFrozenTurn(t, a, turn)
	if err != nil {
		t.Fatalf("%v %s", err, events)
	}
	return ok
}

func TestConsensusLedgerEndToEnd(t *testing.T) {
	for _, variant := range []string{"pass", "omit", "open"} {
		t.Run(variant, func(t *testing.T) {
			dir := testStateDir(t)
			a := parityApp(t, dir)
			turn := frozenMeshTurn("deputy_b", "lead", "deputy_a", "deputy_b")
			a.studio.upsertTurn(parityID, "trio", turn)
			ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
			if variant == "open" {
				ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"lead","items":[{"item_id":"B","target_version":"v1","resolution_path":"verify docs"}]`, 200)
			} else {
				ledgerPost(t, a, "ledger/pending", strings.Replace(ledgerPending, `"A"`, `"B"`, 1), 200)
				reportClear(t, a, "lead")
			}
			reportClear(t, a, "deputy_a", "deputy_b")
			ok := runLedgerVote(t, a, turn, variant == "omit")
			a.studio = newStudioState("", dir)
			th := a.studio.getThread(parityID)
			l := th.Ledger
			if ok != (variant == "pass") || th.Turns[0].Converged != ok {
				t.Fatalf("vote=%v ledger=%+v turn=%+v", ok, l, th.Turns[0])
			}
			if !ok {
				assertLedgerBlocks(t, a, 0)
			}
			if variant == "omit" {
				if l.PendingCount() != 2 {
					t.Fatal("partial closure")
				}
				return
			}
			if l.PendingCount() != 0 || *l.Items[0].ClosedBy != th.Turns[0].synthesisTicket() {
				t.Fatal(l)
			}
			if variant == "open" {
				reportClear(t, a, "lead")
				ledgerPost(t, a, "lifecycle/close-step", ledgerClose, 200)
				return
			}
			checkLateLedger(t, a, dir, th)
		})
	}
}

func checkLateLedger(t *testing.T, a *webApp, dir string, before *studioThread) {
	t.Helper()
	old := before.Turns[0]
	if before.Ledger.Status != transcript.Closed || before.Lifecycle.SlicesClosed != 1 {
		t.Fatal(before.Ledger)
	}
	ledgerPost(t, a, "ledger/pending", strings.Replace(ledgerPending, `"A"`, `"C"`, 1), 200)
	a.studio = newStudioState("", dir)
	th := a.studio.getThread(parityID)
	if th.Ledger.Status != transcript.LateItem || th.Turns[0].Converged || th.Ledger.Revision <= before.Ledger.Revision {
		t.Fatal(th.Ledger)
	}
	for range 2 {
		ok, _, err := a.studio.commitConvergenceOutcome(parityID, old.RunID, old.Synthesis, old.SynthesisSHA16, old.Quorum.drafts(old.Seats), old.Votes, true)
		if ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	assertLedgerBlocks(t, a, 1)
}

func TestLedgerWriteFailureAndTampering(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "r1"})
	ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
	path := a.studio.threadsPath()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a.studio.stateDir = path
	ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"lead","items":[]`, 500)
	if a.studio.getThread(parityID).Ledger.Reports["lead"] != transcript.Unreported {
		t.Fatal("published failed write")
	}
	altered := strings.ReplaceAll(string(raw), "unreported", "reported_zero")
	if err := os.WriteFile(path, []byte(altered), 0600); err != nil {
		t.Fatal(err)
	}
	a.studio = newStudioState("", dir)
	if !a.studio.getThread(parityID).ledgerInvalid {
		t.Fatal("modified snapshot accepted")
	}
	assertLedgerBlocks(t, a, 0)
}

func TestLedgerConcurrentRegistrationAndRetention(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "r1"})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			body := strings.Replace(ledgerPending, `"A"`, fmt.Sprintf(`"A%d"`, i), 1)
			r := postJSON(a.servePending, "/api/v1/ledger/pending", "{"+body+"}")
			if r.Code != 200 {
				t.Error(r.Code, r.Body)
			}
		})
	}
	wg.Wait()
	for i := range 55 {
		a.studio.upsertTurn(fmt.Sprint("other-", i), "trio", threadTurn{RunID: "r2"})
	}
	th := newStudioState("", dir).getThread(parityID)
	if th == nil || th.Ledger.PendingCount() != 8 || th.Ledger.Revision != 8 {
		t.Fatal("lost pending thread or items")
	}
}

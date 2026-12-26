package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func checkB02RunJournal(t *testing.T, dir, id string, nth int) {
	t.Helper()
	root, err := b02Directory(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	key, err := b02Key(root)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	history := transcript.ReplayRecoveryWALForSession(b02Path(root, id), key, id, 0)
	want := []protocol.RecoveryState{protocol.RecoveryClean, protocol.RecoveryClean, protocol.RecoveryPending, protocol.RecoveryUnknown}
	if history.State != want[nth] || (nth == 1) != (len(history.Records) == 0) {
		t.Fatalf("after sync fault %d: %s, records %d", nth, history.State, len(history.Records))
	}
	if nth == 0 && (history.LastSeq != 3 || history.Records[2].Phase != protocol.PhaseReceiptSealed) {
		t.Fatal("missing verified receipt")
	}
}

func TestB02RunCommitDurability(t *testing.T) {
	for _, nth := range []int{0, 1, 2, 3} {
		t.Run(fmt.Sprintf("sync_%d", nth), func(t *testing.T) {
			a := runApp(t, false)
			sent := make(chan protocol.Envelope, 4)
			a.runs.factory = func(p runPlan) (adapter.SeatAdapter, error) {
				seat, err := makeRunAdapter(p)
				return testRunSeat{seat, sent, true}, err
			}
			in := runInput{Prompt: "durability fixture", Route: "sim:offline"}
			card := runCard(t, a, in)
			if nth > 0 {
				defer b02Fault(t, nth)()
			}
			raw := runPost(t, a, "commit", commitRequest{in, card.ID, true}, 200)
			var result runResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Complete != (nth == 0) {
				t.Fatalf("durability: %s, %v", raw, err)
			}
			checkB02RunJournal(t, a.state.dir, result.ID, nth)
			if nth == 1 || nth == 2 {
				if len(sent) != 0 {
					t.Fatal("provider invoked before both checkpoints")
				}
				return
			}
			if len(sent) != 1 || result.ID != "run-"+digestHex([]byte(card.ID))[:32] {
				t.Fatalf("wrong dispatch count or identity: %d %s", len(sent), result.ID)
			}
			if nth == 3 && result.Seats[0].Phase != "indeterminate" {
				t.Fatal("transient adapter receipt promoted despite failed durable seal")
			}
			// Rebuild the in-memory dispatcher, including a new assembly timestamp.
			fresh := newRunSession(a.state, false)
			fresh.factory = a.runs.factory
			repeated, err := fresh.execute(t.Context(), card)
			if !errors.Is(err, errRunConflict) || repeated.Complete || len(sent) != 1 {
				t.Fatalf("duplicate commit redispatched: %+v %v", repeated, err)
			}
			if n, err := a.state.audit.VerifyAuditChain(); err != nil || n != 1 {
				t.Fatalf("duplicate changed audit history: %d %v", n, err)
			}
		})
	}
}

type b02RunInvalidSeat struct {
	adapter.SeatAdapter
	receipt adapter.Receipt
}

func (s b02RunInvalidSeat) Dispatch(context.Context, protocol.Envelope) (adapter.DispatchResult, error) {
	return adapter.DispatchResult{Receipt: s.receipt}, nil
}

func TestB02RunInvalidOutcome(t *testing.T) {
	for _, r := range []adapter.Receipt{
		{Phase: "receipt", CostKnown: true, Summary: " "},
		{Phase: "receipt", CostKnown: true, Summary: "result", ExternalID: "another-action"},
		{Phase: "ack", CostKnown: true, Summary: "queued"},
	} {
		s := runApp(t, false).runs
		s.factory = func(runPlan) (adapter.SeatAdapter, error) {
			return b02RunInvalidSeat{adapter.NewSimulatedAdapter(), r}, nil
		}
		in := runInput{Prompt: "unconfirmed result", Route: "sim:offline"}
		card, err := s.preview(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.commit(t.Context(), card.ID, true, in)
		if err != nil || got.Complete || got.Seats[0].Phase != "indeterminate" {
			t.Fatalf("invalid receipt treated as final: %+v %v", got, err)
		}
	}
}

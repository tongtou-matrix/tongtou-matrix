package main

import (
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

func TestLedgerQuadEndToEnd(t *testing.T) {
	for _, variant := range []string{"pass", "omit", "missing", "open", "trio"} {
		t.Run(variant, func(t *testing.T) {
			dir := testStateDir(t)
			a := parityApp(t, dir)
			turn := frozenMeshTurn("deputy_a", "blade", "deputy_a", "deputy_b", "lead")
			if variant == "trio" {
				turn = frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b")
			}
			a.studio.upsertTurn(parityID, "quad", turn)
			ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
			ledgerPost(t, a, "ledger/pending", strings.Replace(ledgerPending, `"A"`, `"B"`, 1), 200)
			reportClear(t, a, "lead", "deputy_a", "deputy_b")
			switch variant {
			case "missing":
			case "open":
				ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"blade","items":[{"item_id":"open","target_version":"v1","resolution_path":"check docs"}]`, 200)
			default:
				reportClear(t, a, "blade")
			}
			ok := runLedgerVote(t, a, turn, variant == "omit")
			a.studio = newStudioState("", dir)
			th := a.studio.getThread(parityID)
			if th == nil || th.ledgerInvalid || ok != (variant == "pass") || th.Turns[0].Converged != ok {
				t.Fatalf("variant=%s ok=%t", variant, ok)
			}
			if ok {
				if th.Ledger.PendingCount() != 0 || len(th.Ledger.Seats()) != 4 {
					t.Fatal(th.Ledger)
				}
				checkLateLedger(t, a, dir, th)
				return
			}
			assertLedgerBlocks(t, a, 0)
			if variant == "open" {
				if th.Ledger.PendingCount() != 0 || th.Ledger.Reports["blade"] != transcript.ReportedOpen {
					t.Fatal("missing blade obligations")
				}
				reportClear(t, a, "blade")
				ledgerPost(t, a, "lifecycle/close-step", ledgerClose, 200)
			} else if th.Ledger.PendingCount() != 2 {
				t.Fatal("partial or downgraded closure")
			}
		})
	}
}

func TestLedgerQuadNoPendingStillRequiresBlade(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	turn := frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b", "blade")
	a.studio.upsertTurn(parityID, "quad", turn)
	reportClear(t, a, "lead", "deputy_a", "deputy_b")
	a.studio = newStudioState("", dir)
	th := a.studio.getThread(parityID)
	if th.Ledger.PendingCount() != 0 || th.Ledger.Reports["blade"] != transcript.Unreported {
		t.Fatal("missing seat was not made explicit")
	}
	assertLedgerBlocks(t, a, 0)
	a.studio.stateDir = a.studio.threadsPath()
	ledgerPost(t, a, "ledger/seat-report", ledgerThread+`,"seat":"blade","items":[]`, 500)
	a.studio = newStudioState("", dir)
	assertLedgerBlocks(t, a, 0)
	reportClear(t, a, "blade")
	ledgerPost(t, a, "lifecycle/close-step", ledgerClose, 200)
}

func TestLedgerQuadLegacyBladeNoDowngrade(t *testing.T) {
	a := parityApp(t, testStateDir(t))
	turn := frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b")
	a.studio.upsertTurn(parityID, "trio", turn)
	ledgerPost(t, a, "ledger/pending", ledgerPending, 200)
	reportClear(t, a, "lead", "deputy_a", "deputy_b", "blade")
	if runLedgerVote(t, a, turn, false) {
		t.Fatal("trio closed explicit blade ledger")
	}
	assertLedgerBlocks(t, a, 0)
}

func TestLedgerQuadSameNoteBindsDistinctRoles(t *testing.T) {
	turn := frozenMeshTurn("lead", "lead", "deputy_a", "deputy_b", "blade")
	turn.Synthesis = "decision"
	turn.SynthesisRevision = 1
	ticket := turn.synthesisTicket()
	seen := map[string]bool{}
	for i, seat := range turn.Seats {
		prompt := votePrompt("en", turn.Synthesis, ticket, seat.Role, i == 0)
		raw := withDeclaredVoteDigest(prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified")
		if parseSignOff(seat, i == 0, ticket, raw).Verdict != "ACCEPT" {
			t.Fatal(seat.Role)
		}
		env, ok := mintBusEnvelope(turn.RunID, "vote", seat.Role, "*", "vote", raw)
		if !ok || seen[env.ArtifactSHA256] {
			t.Fatal("lost role binding")
		}
		seen[env.ArtifactSHA256] = true
	}
}

func TestLedgerQuadTransitionSurvivesRestart(t *testing.T) {
	dir := testStateDir(t)
	a := parityApp(t, dir)
	a.studio.upsertTurn(parityID, "trio", threadTurn{RunID: "initial"})
	reportClear(t, a, "lead", "deputy_a", "deputy_b")
	for _, mode := range []string{"quad", "trio"} {
		a.studio.upsertTurn(parityID, mode, threadTurn{RunID: mode})
		a.studio = newStudioState("", dir)
		th := a.studio.getThread(parityID)
		if th == nil || th.Mode != mode || th.ledgerInvalid || th.Ledger == nil ||
			len(th.Ledger.Seats()) != 4 || th.Ledger.Reports["blade"] != transcript.Unreported ||
			th.Ledger.Status == "ready" {
			t.Fatalf("fourth seat lost or marked ready after switch to %s", mode)
		}
		assertLedgerBlocks(t, a, 0)
	}
	reportClear(t, a, "blade")
	ledgerPost(t, a, "lifecycle/close-step", ledgerClose, 200)
}

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestSlice3R5AutoCloseResign(t *testing.T) {
	for _, mode := range []string{"caliber", "prefix-only", "legacy", "old-ballot", "manual-clear"} {
		t.Run(mode, func(t *testing.T) {
			dir := testStateDir(t)
			app := parityApp(t, dir)
			turn := frozenMeshTurn("lead", "lead", "deputy_a")
			app.studio.upsertTurn(parityID, "trio", turn)
			app.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
				switch {
				case strings.Contains(s.System, "Cast an explicit"):
					emit(withDeclaredVoteDigest(s.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: verified"), false)
				case strings.Contains(s.System, "Consensus Verdict"):
					emit("complete verdict", false)
				default:
					emit("reviewed materials", false)
				}
				return nil
			}
			ok, err, events := runFrozenTurn(t, app, turn)
			if err != nil || !ok {
				t.Fatalf("initial close %v %s", err, events)
			}
			th := app.studio.getThread(parityID)
			if th.ClearSeq["deputy_a"] != 1 || th.ClearedTurnIdx["deputy_a"] != 1 || th.Lifecycle.SlicesClosed != 1 {
				t.Fatalf("not closed: %+v", th.Lifecycle)
			}
			if _, drafts := collectReviewDrafts(th, turn.RunID, dir); len(drafts) != 0 {
				t.Fatal("ordinary current ballot reopened")
			}
			if mode == "prefix-only" {
				old := th.Turns[0]
				old.SynthesisRevision = 0
				old.Votes = append([]seatVoteRecord(nil), old.Votes...)
				for i := range old.Votes {
					old.Votes[i].Ticket = seal.ConsensusTicket{}
				}
				if err := saveFrozenMatrix(dir, turn.RunID, old.WholeFileSHA256, voteBallotSHA16(old.Votes), reviewBaseFor(old)); err != nil {
					t.Fatal(err)
				}
				app.studio.mu.Lock()
				err = app.studio.updateTurnAndSaveLocked(parityID, turn.RunID, func(v *threadTurn) bool {
					*v = old
					return true
				})
				app.studio.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				app.studio = newStudioState("", dir)
			} else if mode == "caliber" {
				app.studio.mu.Lock()
				err = app.studio.updateTurnAndSaveLocked(parityID, turn.RunID, func(v *threadTurn) bool {
					v.Votes = append([]seatVoteRecord(nil), v.Votes...)
					for i := range v.Votes {
						v.Votes[i].SHA25616 = v.CaliberASHA16
					}
					return true
				})
				app.studio.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			} else {
				path := filepath.Join(dir, "matrix", turn.RunID+".json")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var disk issueMatrixDisk
				if err = json.Unmarshal(raw, &disk); err != nil {
					t.Fatal(err)
				}
				if mode == "legacy" {
					disk.SynthesisSHA = ""
				} else {
					disk.BallotSHA16 = th.Turns[0].SynthesisSHA16
				}
				raw, err = json.Marshal(disk)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			th = app.studio.getThread(parityID)
			if !turnNeedsResign(&th.Turns[0], dir) || isTurnConverged(th.Turns[0], dir) {
				t.Fatal("stale evidence not retired")
			}
			if mode == "manual-clear" {
				if _, _, err := app.studio.tryClearSeatContext(parityID, "deputy_a"); err != nil {
					t.Fatal(err)
				}
				if ok, _, _ := runFrozenTurn(t, app, turn); ok {
					t.Fatal("manual clear lost")
				}
				return
			}
			ok, err, events = runFrozenTurn(t, app, turn)
			if err != nil || !ok {
				t.Fatalf("re-sign failed %v %s", err, events)
			}
			saved := newStudioState("", dir).getThread(parityID)
			v := saved.Turns[0]
			if v.Resign == nil || v.Resign.PriorMatrix == "" || !isTurnConverged(v, dir) || saved.Lifecycle.SlicesClosed != 1 || saved.ClearSeq["deputy_a"] != 1 || turnNeedsResign(&v, dir) {
				t.Fatalf("invalid re-sign receipt %+v", v.Resign)
			}
		})
	}
}

func TestSlice3R5MaterialBeforeVerdict(t *testing.T) {
	for _, mode := range []string{"attachment", "critique", "draft", "synthesis"} {
		t.Run(mode, func(t *testing.T) {
			app := parityApp(t, testStateDir(t))
			turn := frozenMeshTurn("lead", "lead", "deputy_a")
			if mode == "attachment" {
				turn.Gaps.Attachments = true
			}
			if mode == "draft" {
				turn.Seats[0].Output = strings.Repeat("x", maxLosslessReviewItemBytes+1)
			}
			app.studio.upsertTurn(parityID, "trio", turn)
			app.execSeatHook = func(_ context.Context, s seatExecSpec, emit deltaFunc) error {
				if mode == "draft" || mode == "attachment" {
					t.Error("incomplete material sent for review")
				}
				if mode == "synthesis" && !strings.Contains(s.System, "cross-examination") {
					if !strings.HasPrefix(s.System, "You are the chair producing") {
						t.Error("started vote despite synthesis gap")
					}
					emit(strings.Repeat("a", maxLosslessReviewItemBytes+1), false)
					return nil
				}
				if !strings.Contains(s.System, "cross-examination") {
					t.Error("started a later phase with incomplete evidence")
				}
				if mode == "critique" {
					emit(strings.Repeat("a", maxLosslessReviewItemBytes+1), false)
				} else {
					emit("valid", false)
				}
				return nil
			}
			if ok, _, _ := runFrozenTurn(t, app, turn); ok {
				t.Fatal("incomplete review closed")
			}
			if !app.studio.getThread(parityID).Turns[0].Gaps.blocksAccept() {
				t.Fatal("gap lost")
			}
		})
	}
}

func TestSlice3R5MissingFileFromStream(t *testing.T) {
	// Explicitly use a non-Git workspace. The process cwd may be a clean
	// repository, where an empty diff is complete and must not be flagged.
	dir, work := testStateDir(t), t.TempDir()
	files := []string{"a.go", "b.go", "c.go", "d.go", "e.go"}
	for _, name := range files {
		packWrite(t, filepath.Join(work, name), []byte("package demo\n"))
	}
	open := func() *webApp {
		t.Helper()
		app, err := newConfiguredWebApp("en", dir, work, false)
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	app := open()
	app.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
		emit("draft", false)
		return nil
	}
	req := streamRequest{ThreadID: parityID, Mode: "solo", Prompt: "inspect", Permission: "read_only",
		Files: append([]string{"missing.txt"}, files...), AttachDiff: true, Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}}}
	events := parityPost(t, app, "stream", req, 200)
	got := open().studio.getThread(parityID).Turns[0]
	if !got.Truncated || !got.Gaps.Attachments || !got.Gaps.Diff || len(got.Files) != 4 ||
		!strings.Contains(events, `"skipped_files":["missing.txt","e.go"]`) {
		t.Fatalf("missing attachment or diff not preserved: %+v %s", got.Gaps, events)
	}
}

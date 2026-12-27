package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestDeclaredVoteLinesStayIndependent(t *testing.T) {
	const want = "0123456789abcdef"
	omitted := bindDeclaredVote(seatVoteRecord{Verdict: "ACCEPT"}, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: no digest line", want)
	if omitted.Verdict != "CONTEST" || omitted.SHA25616 != "" || !strings.Contains(omitted.Note, "EVIDENCE_GAP") {
		t.Fatalf("omitted: %+v", omitted)
	}
	dup := bindDeclaredVote(seatVoteRecord{Verdict: "ACCEPT"}, "sha256_16: "+want+"\nsha256_16: "+want, want)
	if dup.Verdict != "CONTEST" || dup.SHA25616 != "" {
		t.Fatalf("duplicate: %+v", dup)
	}
	wrong := bindDeclaredVote(seatVoteRecord{Verdict: "ACCEPT"}, "sha256_16: 0000000000000000", want)
	if wrong.Verdict != "CONTEST" || wrong.SHA25616 != "0000000000000000" {
		t.Fatalf("wrong line: %+v", wrong)
	}
	ok := bindDeclaredVote(seatVoteRecord{Verdict: "ACCEPT", SHA25616: "stale"}, "sha256_16: "+want, want)
	if ok.Verdict == "CONTEST" || ok.SHA25616 != want {
		t.Fatalf("matching line: %+v", ok)
	}
}

func TestOldCaliberBallotCanResign(t *testing.T) {
	text := "r4b synthesis\n"
	caliber, _, err := sealCaliberASynthesis("run-r4b", text)
	if err != nil {
		t.Fatal(err)
	}
	whole := wholeFileSHA16(text)
	if caliber == "" || caliber == whole {
		t.Fatalf("caliber=%s whole=%s", caliber, whole)
	}
	turn := threadTurn{
		RunID: "run-r4b", Synthesis: text, FormalStarted: true, Converged: true,
		WholeFileSHA256: wholeFileDigest(text), WholeFileSHA16: whole, SynthesisSHA16: whole, CaliberASHA16: caliber,
		Votes: []seatVoteRecord{{Role: "deputy_a", Provider: "codex", Verdict: "ACCEPT", SHA25616: caliber}},
	}
	if !staleWholeFileBallot(&turn) {
		t.Fatal("old caliber ballot stayed current")
	}
	dir := testStateDir(t)
	app := &webApp{studio: newStudioState(t.TempDir(), dir)}
	app.studio.upsertTurn("th", "trio", turn)
	ok, err := app.studio.claimFormalBatch("th", "run-r4b")
	if err != nil || !ok {
		t.Fatalf("resign: ok=%v err=%v", ok, err)
	}
	saved := app.studio.getThread("th").Turns[0]
	if saved.Converged || !saved.FormalStarted {
		t.Fatalf("saved converged=%v formal=%v", saved.Converged, saved.FormalStarted)
	}
	fresh := turn
	fresh.Votes[0].SHA25616 = whole
	fresh.FormalStarted = true
	if staleWholeFileBallot(&fresh) {
		t.Fatal("current whole-file ballot was marked stale")
	}
	app.studio.upsertTurn("th", "trio", fresh)
	if ok, err = app.studio.claimFormalBatch("th", "run-r4b"); err != nil || ok {
		t.Fatalf("second start: ok=%v err=%v", ok, err)
	}
}

func TestReplayRejectsForgedProvider(t *testing.T) {
	text := "replay body\n"
	caliber, _, err := sealCaliberASynthesis("run-replay", text)
	if err != nil {
		t.Fatal(err)
	}
	turn := threadTurn{
		RunID: "run-replay", Synthesis: text,
		WholeFileSHA256: wholeFileDigest(text), WholeFileSHA16: wholeFileSHA16(text),
		SynthesisSHA16: wholeFileSHA16(text), CaliberASHA16: caliber,
		Seats: []threadSeatTurn{
			{Role: "lead", Provider: "google", Route: "cli:google", Status: "done", Output: "a"},
			{Role: "deputy_a", Provider: "openai", Route: "cli:openai", Status: "done", Output: "b"},
		},
	}
	turn.Votes = []seatVoteRecord{
		{Role: "lead", Provider: "google", Verdict: "ACCEPT", Blockers: 0, SHA25616: turn.SynthesisSHA16, AuthorAdopt: true},
		{Role: "deputy_a", Provider: "openai", Verdict: "ACCEPT", Blockers: 0, SHA25616: turn.SynthesisSHA16},
	}
	if !votesMatchFrozenSeats(turn.Votes, turn.Seats) {
		t.Fatal("matching seats rejected")
	}
	forged := append([]seatVoteRecord(nil), turn.Votes...)
	forged[1].Provider = "grok"
	if votesMatchFrozenSeats(forged, turn.Seats) {
		t.Fatal("forged provider matched the frozen seat")
	}
	if ok, _ := synthesisReplayOK(turn); !ok {
		t.Fatal("replay rejected matching digests")
	}
	turn.CaliberASHA16 = turn.WholeFileSHA16
	if ok, _ := synthesisReplayOK(turn); ok {
		t.Fatal("stored caliber was trusted against the bytes")
	}
}

func TestD09RejectsEmptyDirBadCommitAndEmptyReceipt(t *testing.T) {
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	iso, err := os.MkdirTemp(realHome, ".tongtou-r4f-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(iso) })
	t.Setenv("HOME", iso)
	if err := gateBusD09("", false); err != nil {
		t.Fatal(err)
	}
	if err := gateBusD09(".", true); err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") {
		t.Fatalf("required empty dir: %v", err)
	}
	dir := testStateDir(t)
	if err := os.WriteFile(filepath.Join(dir, "d09.required"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := gateBusD09(dir, false); err == nil || !errorsIsGap(err) {
		t.Fatalf("configured missing snapshot: %v", err)
	}
	repo, head := initD09Repo(t)
	receipt := filepath.Join(repo, "empty-receipt.md")
	if err := os.WriteFile(receipt, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	declared := seal.D09Seal{RepoDir: repo, BaseCommit: head, Head: head, ReceiptPath: receipt, ReceiptSHA256: strings.Repeat("a", 64), DiffSHA256: strings.Repeat("b", 64)}
	raw, err := jsonMarshalD09(declared)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d09.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPostCommitSnapshot(dir); err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") || strings.Contains(err.Error(), "STALE") {
		t.Fatalf("empty receipt: %v", err)
	}
	declared.BaseCommit = "ABC"
	declared.ReceiptPath = filepath.Join(repo, "receipt.md")
	raw, err = jsonMarshalD09(declared)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d09.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPostCommitSnapshot(dir); err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") || strings.Contains(err.Error(), "STALE") {
		t.Fatalf("bad commit: %v", err)
	}
}

func errorsIsGap(err error) bool {
	return err != nil && strings.Contains(err.Error(), "EVIDENCE_GAP")
}

func jsonMarshalD09(s seal.D09Seal) ([]byte, error) {
	return json.Marshal(s)
}

func TestCustomRelaySkipsRouteIdentity(t *testing.T) {
	seats := []threadSeatTurn{{Role: "deputy_a", Provider: "openai", Route: "custom:relay", Status: "done", Output: "a"}}
	match := []seatVoteRecord{{Role: "deputy_a", Provider: "openai", Verdict: "ACCEPT"}}
	if !votesMatchFrozenSeats(match, seats) {
		t.Fatal("custom relay matching provider rejected")
	}
	seats[0].Route = "Custom:Relay"
	if !votesMatchFrozenSeats(match, seats) {
		t.Fatal("custom prefix case rejected")
	}
	forged := []seatVoteRecord{{Role: "deputy_a", Provider: "xai", Verdict: "ACCEPT"}}
	if votesMatchFrozenSeats(forged, seats) {
		t.Fatal("custom relay forged provider accepted")
	}
	empty := []seatVoteRecord{{Role: "deputy_a", Provider: "", Verdict: "ACCEPT"}}
	if votesMatchFrozenSeats(empty, seats) {
		t.Fatal("empty provider accepted")
	}
	strictSeat := []threadSeatTurn{{Role: "deputy_a", Provider: "google", Route: "cli:openai", Status: "done", Output: "a"}}
	strictVote := []seatVoteRecord{{Role: "deputy_a", Provider: "google", Verdict: "ACCEPT"}}
	if votesMatchFrozenSeats(strictVote, strictSeat) {
		t.Fatal("non-custom route mismatch accepted")
	}
}

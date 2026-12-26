package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

type strictBusFixture struct {
	dir, file string
	ticket    seal.ConsensusTicket
}

func newStrictBusFixture(t *testing.T) strictBusFixture {
	t.Helper()
	body := []byte("完整议题\r\nFinal bytes.\n")
	f := strictBusFixture{testStateDir(t), filepath.Join(t.TempDir(), "draft.md"), seal.NewConsensusTicket("t8", "v2", body)}
	if err := os.WriteFile(f.file, body, 0600); err != nil {
		t.Fatal(err)
	}
	plan := trioPlan{Session: "strict8", Panes: []trioPanePlan{
		{Role: "lead", CLI: "agy", Provider: "google"},
		{Role: "deputy_a", CLI: "grok", Provider: "xai"},
		{Role: "deputy_b", CLI: "codex", Provider: "openai"},
	}}
	if err := saveTrioManifestWithState(f.dir, plan, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f strictBusFixture) send(t *testing.T, seat string, extra ...string) {
	t.Helper()
	args := []string{"bus", "send", "--state-dir", f.dir, "--session", "strict8", "--task-id", f.ticket.TaskID,
		"--from", seat, "--verdict", "ACCEPT", "--blockers", "0", "--sha16", f.ticket.SHA25616,
		"--version", f.ticket.Version, "--bytes", strconv.FormatInt(f.ticket.ByteLength, 10), "--eof-sha256", f.ticket.EOFSHA256}
	if code, _, diag := captureRun(t, append(args, extra...)...); code != 0 {
		t.Fatal(diag)
	}
}

func (f strictBusFixture) check(t *testing.T, want int, voters string, extra ...string) busQuorumEval {
	t.Helper()
	args := []string{"bus", "seal", "--state-dir", f.dir, "--session", "strict8", "--task-id", f.ticket.TaskID,
		"--file", f.file, "--require-votes", voters, "--json"}
	code, out, diag := captureRun(t, append(args, extra...)...)
	var ev busQuorumEval
	if err := json.Unmarshal([]byte(out), &ev); err != nil || (code == 0) != (want != 0) ||
		ev.ConsensusVerified != (want != 0) || ev.IndependentAcceptCount != want {
		t.Fatalf("expected %d independent approvals, code=%d out=%q err=%v diag=%q", want, code, out, err, diag)
	}
	return ev
}

func TestBusStrictTopicRequiresExplicitAuthorAdoption(t *testing.T) {
	f := newStrictBusFixture(t)
	const voters = "lead,deputy_a,deputy_b"
	f.send(t, "deputy_a")
	f.send(t, "deputy_b")
	f.check(t, 0, voters, "--version", "v2")
	f.send(t, "lead")
	f.check(t, 0, voters, "--version", "v2")
	f.send(t, "lead", "--author-adopt")
	f.check(t, 0, voters, "--version", "v2", "--required-independent-accepts", "3")
	ev := f.check(t, 2, voters, "--version", "v2", "--broadcast")
	if !ev.CrossVendorVerified || ev.AuthorConfirmation != "lead" || len(ev.VoteSeqs) != 3 {
		t.Fatalf("bad topic breakdown: %+v", ev)
	}
	recs, _, err := readBusLedger(filepath.Join(f.dir, "bus", "strict8.jsonl"), "", 0)
	if err != nil || len(recs) != 5 {
		t.Fatalf("ledger entries=%d err=%v", len(recs), err)
	}
	last := recs[4]
	if last.AuthorConfirmation != "lead" || last.IndependentAcceptCount != 2 || last.Ticket == nil || *last.Ticket != f.ticket {
		t.Fatalf("missing broadcast evidence: %+v", last)
	}
	f.send(t, "deputy_a", "--author-adopt")
	f.check(t, 0, voters, "--version", "v2")
}

func TestBusStrictCodeGatesAndAdditionalSafety(t *testing.T) {
	f := newStrictBusFixture(t)
	const reviewers = "deputy_a,deputy_b"
	f.send(t, "deputy_a")
	f.send(t, "deputy_b")
	f.check(t, 2, reviewers, "--strict", "--version", "v2")
	f.check(t, 0, reviewers, "--version", "v2", "--required-independent-accepts", "3")
	f.check(t, 0, reviewers, "--version", "v2", "--safety-reviewer", "blade")
	f.check(t, 0, reviewers, "--version", "v2", "--from", "grok")
	f.send(t, "blade", "--provider", "anthropic")
	f.check(t, 0, reviewers, "--version", "v2", "--safety-reviewer", "blade")
	if err := saveBladeSeatReceipt(f.dir, bladeSeatReceipt{Session: "strict8", CLI: "claude",
		Via: "standalone_claude_cli", Provider: "anthropic", TaskID: f.ticket.TaskID}); err != nil {
		t.Fatal(err)
	}
	ev := f.check(t, 2, reviewers, "--version", "v2", "--safety-reviewer", "blade")
	if ev.SafetyReviewer != "blade" || ev.AuthorConfirmation != "" {
		t.Fatalf("bad code gate breakdown: %+v", ev)
	}
	f.check(t, 0, reviewers, "--version", "v2", "--safety-reviewer", "blade", "--required-independent-accepts", "3")
	f.check(t, 3, reviewers+",blade", "--version", "v2", "--required-independent-accepts", "3")
}

func TestBusStrictRejectsDowngradeAndStaleEOF(t *testing.T) {
	f := newStrictBusFixture(t)
	const reviewers = "deputy_a,deputy_b"
	f.send(t, "deputy_a")
	f.send(t, "deputy_b")
	f.check(t, 0, reviewers)
	f.check(t, 0, reviewers, "--strict")
	f.check(t, 0, reviewers, "--version", "v1")
	f.check(t, 0, reviewers, "--version", "v2", "--bytes", "0")
	f.check(t, 0, reviewers, "--version", "v2", "--eof-sha256", "")
	f.send(t, "deputy_b", "--bytes", "1")
	f.check(t, 0, reviewers, "--version", "v2")
	f.send(t, "deputy_b", "--eof-sha256", f.ticket.SHA25616+strings.Repeat("0", 48))
	f.check(t, 0, reviewers, "--version", "v2")
	f.send(t, "deputy_b", "--verdict", "CONTEST", "--blockers", "1")
	f.check(t, 0, reviewers, "--version", "v2")
	args := []string{"bus", "send", "--state-dir", f.dir, "--session", "strict8", "--task-id", "t8",
		"--from", "deputy_b", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", f.ticket.SHA25616}
	if code, _, diag := captureRun(t, args...); code != 0 {
		t.Fatal(diag)
	}
	f.check(t, 0, reviewers, "--version", "v2")
	f.check(t, 0, reviewers)
	for _, extra := range [][]string{{"--version", "v2"}, {"--strict"}, {"--bytes", "0"}, {"--author-adopt"}} {
		if code, _, _ := captureRun(t, append(args, extra...)...); code == 0 {
			t.Fatalf("partial ticket accepted: %v", extra)
		}
	}
}

package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestVoteRegisteredProviderFamilies(t *testing.T) {
	check := func(route, provider string) {
		t.Helper()
		seat := threadSeatTurn{Role: "lead", Route: route, Provider: provider}
		votes := []seatVoteRecord{acceptVote("lead", provider)}
		if !votesMatchFrozenSeats(votes, []threadSeatTurn{seat}) {
			t.Fatalf("registered route %s / %s rejected", route, provider)
		}
		ids, err := compactWriterIDsChecked("lead", provider, route)
		if err != nil || len(ids) != 2 || seal.RejectWriterVote(route, provider) == nil {
			t.Fatalf("writer %s / %s not canonical: %v %v", route, provider, ids, err)
		}
	}
	for _, s := range officialSeatSpecs {
		check("cli:"+s.name, s.provider)
	}
	for _, s := range domesticCLISpecs {
		check("cli:"+s.name, s.provider)
	}
	check("cli:agy-claude", "anthropic")
	for _, s := range subscriptionSpecs {
		check("sub:"+s.preset.Name, s.preset.Provider)
	}
	for _, p := range adapter.OpenAICompatPresets() {
		prefix := "api:"
		if p.LocalLoopback {
			prefix = "local:"
		}
		check(prefix+p.Name, p.Provider)
	}
}

func TestVoteRefusesPlaceholderAndWriterAlias(t *testing.T) {
	writers := compactWriterIDs("lead", "anthropic", "cli:agy-claude")
	votes := []seatVoteRecord{acceptVote("lead", "anthropic"), acceptVote("deputy_a", "openai")}
	votes[0].AuthorAdopt = true
	if !voteIdentitiesAllow(votes, writers) {
		t.Fatal("independent vote rejected")
	}
	votes[1].Provider = "cli:claude"
	if voteIdentitiesAllow(votes, writers) {
		t.Fatal("author alias counted")
	}
	for _, p := range []string{"simulated", "offline", "sim:offline", "", "deputy_a"} {
		votes[0].Provider, votes[1].Provider = p, p
		if voteIdentitiesAllow(votes, writers) {
			t.Fatalf("placeholder %q counted", p)
		}
		votes[1].Provider = "openai"
		if voteIdentitiesAllow(votes, writers) {
			t.Fatalf("placeholder author %q accepted", p)
		}
	}
}

func TestBusRequireVotesChecksAuthorWithoutCrossVendorFlag(t *testing.T) {
	dir := testStateDir(t)
	sid := "r5-vote"
	path := filepath.Join(t.TempDir(), "draft.md")
	body := "A complete proposal."
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	code, _, diag := captureRun(t, "bus", "send", "--state-dir", dir, "--session", sid, "--task-id", "r5", "--from", "deputy_a", "--to", "all", "--verdict", "ACCEPT", "--blockers", "0", "--sha16", wholeFileSHA16(body), "--provider", "anthropic")
	if code != 0 {
		t.Fatal(diag)
	}
	for _, tc := range []struct{ author, voter, expected string }{
		{"", "", "EVIDENCE_GAP"},
		{"", "anthropic", "EVIDENCE_GAP"},
		{"google", "", "EVIDENCE_GAP"},
		{"claude", "anthropic", "ERR_QUORUM_UNMET"},
		{"google", "anthropic", ""},
		{"google", "agy-claude", ""},
	} {
		if tc.author != "" || tc.voter != "" {
			plan := trioPlan{Session: sid, Panes: []trioPanePlan{{Role: "lead", Provider: tc.author}, {Role: "deputy_a", Provider: tc.voter}}}
			if err := saveTrioManifestWithState(dir, plan, map[string]string{"lead": "%0", "deputy_a": "%1"}); err != nil {
				t.Fatal(err)
			}
		}
		code, out, diag := captureRun(t, "bus", "seal", "--state-dir", dir, "--session", sid, "--file", path, "--task-id", "r5", "--require-votes", "deputy_a", "--json")
		if (code == 0) != (tc.expected == "") || !strings.Contains(diag, tc.expected) || strings.Contains(out, `"consensus_verified":true`) != (tc.expected == "") {
			t.Fatalf("%+v code=%d out=%q diag=%q", tc, code, out, diag)
		}
	}
}

func TestBusLegacyRoleOnlyRequiresDistinctRoles(t *testing.T) {
	dir := testStateDir(t)
	if err := checkRequiredVoteIdentities(dir, "r5-vote", "lead", []string{"deputy_a", "deputy_b"}, nil, "t", false); err != nil {
		t.Fatal(err)
	}
	if err := checkRequiredVoteIdentities(dir, "r5-vote", "lead", []string{"deputy_a", "deputy_b"}, nil, "t", true); !errors.Is(err, errEvidenceGap) {
		t.Fatal("cross-vendor approval without manifest", err)
	}
	for _, voters := range [][]string{{"chair"}, {"deputy-a", "deputy_a"}, {"grok"}} {
		if err := checkRequiredVoteIdentities(dir, "r5-vote", "lead", voters, nil, "t", false); err == nil {
			t.Fatalf("invalid roles %v", voters)
		}
	}
}

func TestD09RequiredMarkerMustBeRegular(t *testing.T) {
	dir := testStateDir(t)
	if required, err := d09ConfigRequires(dir); required || err != nil {
		t.Fatal(required, err)
	}
	if _, err := d09ConfigRequires(dir + "\x00bad"); !errors.Is(err, errEvidenceGap) {
		t.Fatal("invalid path did not stop", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "d09.required"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := gateBusD09Resolved(dir, false); !errors.Is(err, errEvidenceGap) {
		t.Fatal("directory accepted", err)
	}
	if runtime.GOOS != "windows" {
		next := testStateDir(t)
		if err := os.Symlink(filepath.Join(dir, "absent"), filepath.Join(next, "d09.required")); err != nil {
			t.Fatal(err)
		}
		if err := gateBusD09Resolved(next, false); !errors.Is(err, errEvidenceGap) {
			t.Fatal("symlink accepted", err)
		}
	}
}

func TestBusD09KeepsSignificantDirectorySpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("trailing spaces are normalized by Windows")
	}
	parent := testStateDir(t)
	dir := filepath.Join(parent, "state ")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(strings.TrimSpace(dir), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "draft.md")
	if err := os.WriteFile(path, []byte("complete draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d09.required"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	err := runBusSeal([]string{"--file", path, "--state-dir", dir, "--session", "r5-test", "--broadcast"})
	if !errors.Is(err, errD09Unconfigured) {
		t.Fatalf("wrong state directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bus", "r5-test.jsonl")); !os.IsNotExist(err) {
		t.Fatal("unexpected broadcast", err)
	}
}

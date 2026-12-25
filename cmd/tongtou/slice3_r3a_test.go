package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func TestDispatchSessionRejectsPrefixSibling(t *testing.T) {
	getenv := func(key string) string {
		if key == "TONGTOU_BUS_SESSION" {
			return "task-window-01"
		}
		return ""
	}
	if _, err := bindDispatchSession(getenv, "task-window-01-other"); err == nil || !strings.Contains(err.Error(), "ERR_CROSS_WINDOW_BLOCKED") {
		t.Fatalf("sibling: %v", err)
	}
	got, err := bindDispatchSession(getenv, "")
	if err != nil || got != "task-window-01" {
		t.Fatalf("empty arg: %q %v", got, err)
	}
	if _, err := bindDispatchSession(getenv, "task-window-01"); err != nil {
		t.Fatal(err)
	}
}

func TestCrossWindowRejectsEmptyAndUnverifiedPane(t *testing.T) {
	if err := crossWindowForPlan(trioPlan{Session: "task-window-01"}, map[string]string{"lead": ""})(); err == nil {
		t.Fatal("empty target accepted")
	}
	prev := paneSessionName
	paneSessionName = func(string, string) (string, error) { return "", errors.New("lookup down") }
	t.Cleanup(func() { paneSessionName = prev })
	err := crossWindowForPlan(trioPlan{Session: "task-window-01", TmuxPath: "/bin/echo"}, map[string]string{"lead": "%7"})()
	if err == nil || !strings.Contains(err.Error(), "lookup") {
		t.Fatalf("pane: %v", err)
	}
}

func TestHasDraftIsNotDispatchReady(t *testing.T) {
	state, err := classifySeatBoot(seatLiveProbe{Status: seatStatusHasDraft, ScreenText: "agy ready"}, "agy", t.TempDir())
	if state != "failed" || err == nil {
		t.Fatalf("state=%s err=%v", state, err)
	}
}

func acceptVote(role, provider string) seatVoteRecord {
	return seatVoteRecord{Role: role, Provider: provider, Verdict: "ACCEPT", Blockers: 0, SHA25616: "0123456789abcdef"}
}

func TestIndependentAcceptsExcludeHotSwapWriter(t *testing.T) {
	votes := []seatVoteRecord{acceptVote("deputy_b", "grok"), acceptVote("deputy_a", "codex"), acceptVote("lead", "claude")}
	n, err := countIndependentAccepts(votes, []string{"deputy_b", "grok"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("independent=%d", n)
	}
}

func TestTwoGrokSeatsYieldZeroIndependentWhenGrokWrites(t *testing.T) {
	votes := []seatVoteRecord{acceptVote("deputy_b", "grok"), acceptVote("lead", "xai")}
	n, err := countIndependentAccepts(votes, []string{"grok"})
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if voteIdentitiesAllow(votes, []string{"grok"}) {
		t.Fatal("two grok seats were treated as independent")
	}
}

func TestUnknownVendorStopsVote(t *testing.T) {
	votes := []seatVoteRecord{acceptVote("deputy_a", "acme"), acceptVote("deputy_b", "codex")}
	if _, err := countIndependentAccepts(votes, []string{"lead"}); err == nil {
		t.Fatal("unknown vendor counted")
	}
}

func TestD09SnapshotPassesAndRejectsGaps(t *testing.T) {
	dir := testStateDir(t)
	err := checkPostCommitSnapshot(dir)
	if err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") || !errors.Is(err, errD09Unconfigured) {
		t.Fatalf("missing file: %v", err)
	}
	repo, head := initD09Repo(t)
	receipt := filepath.Join(repo, "receipt.md")
	body := []byte("independent receipt\n")
	if err := os.WriteFile(receipt, body, 0o600); err != nil {
		t.Fatal(err)
	}
	diff, derr := gitOneShot(context.Background(), repo, nil, "diff", head+".."+head)
	if derr != nil {
		t.Fatal(derr)
	}
	declared := seal.D09Seal{
		RepoDir: repo, BaseCommit: head, Head: head, DiffSHA256: digestHex(diff),
		ReceiptPath: receipt, ReceiptSHA256: digestHex(body),
	}
	writeD09 := func(s seal.D09Seal) {
		t.Helper()
		raw, merr := json.Marshal(s)
		if merr != nil {
			t.Fatal(merr)
		}
		if werr := os.WriteFile(filepath.Join(dir, "d09.json"), raw, 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	writeD09(declared)
	if err := checkPostCommitSnapshot(dir); err != nil {
		t.Fatal(err)
	}
	missing := declared
	missing.ReceiptPath = filepath.Join(repo, "missing-receipt.md")
	writeD09(missing)
	err = checkPostCommitSnapshot(dir)
	if err == nil || !strings.Contains(err.Error(), "EVIDENCE_GAP") || strings.Contains(err.Error(), "STALE") {
		t.Fatalf("missing receipt: %v", err)
	}
	if err := os.WriteFile(receipt, []byte("tampered receipt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeD09(declared)
	err = checkPostCommitSnapshot(dir)
	if err == nil || !strings.Contains(err.Error(), "STALE") {
		t.Fatalf("tamper: %v", err)
	}
}

func initD09Repo(t *testing.T) (string, string) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = resolved
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		out, rerr := cmd.CombinedOutput()
		if rerr != nil {
			t.Fatalf("%v: %v %s", args, rerr, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(resolved, "file.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "file.txt")
	run("commit", "-m", "init")
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = resolved
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return resolved, strings.TrimSpace(string(out))
}

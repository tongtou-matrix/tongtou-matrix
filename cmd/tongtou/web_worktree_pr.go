package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

// A trusted local verifier writes this record outside the checkout. The HTTP
// caller supplies neither the file path nor a claim that a PR is closed.
type cleanupReceipt struct {
	Repository string    `json:"repository"`
	Branch     string    `json:"branch"`
	Head       string    `json:"head"`
	Base       string    `json:"base"`
	BaseHead   string    `json:"base_head"`
	PRState    string    `json:"pr_state"`
	CheckedAt  time.Time `json:"checked_at"`
	Expires    time.Time `json:"expires"`
}

func (p *wtPin) receiptScope(ctx context.Context) (cleanupReceipt, string, error) {
	origin, err := worktreeGit(ctx, p.main.Path, "config", "--local", "--get-all", "remote.origin.url")
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return cleanupReceipt{}, "", errWTChanged
		}
		origin = ""
	}
	if strings.ContainsAny(origin, "\r\n\x00") {
		return cleanupReceipt{}, "", errWTChanged
	}
	return cleanupReceipt{
		Repository: digestHex([]byte(filepath.Join(p.main.Path, ".git") + "\x00" + origin)),
		Branch:     p.tree.Branch, Head: p.tree.Head, Base: p.main.Branch, BaseHead: p.main.Head,
	}, origin, nil
}

func (r cleanupReceipt) check(scope cleanupReceipt, now time.Time) string {
	if r.Repository != scope.Repository || r.Branch != scope.Branch || r.Head != scope.Head ||
		r.Base != scope.Base || r.BaseHead != scope.BaseHead {
		return "pr_mismatch"
	}
	if r.PRState == "open" {
		return "pr_open"
	}
	if r.PRState != "none" && r.PRState != "closed" && r.PRState != "merged" {
		return "pr_unknown"
	}
	if r.CheckedAt.IsZero() || r.CheckedAt.After(now) || !now.Before(r.Expires) ||
		!now.Before(r.CheckedAt.Add(5*time.Minute)) {
		return "pr_expired"
	}
	return ""
}

func (r cleanupReceipt) sameAs(other cleanupReceipt) bool {
	return r.Repository == other.Repository && r.Branch == other.Branch && r.Head == other.Head &&
		r.Base == other.Base && r.BaseHead == other.BaseHead && r.PRState == other.PRState &&
		r.CheckedAt.Equal(other.CheckedAt) && r.Expires.Equal(other.Expires)
}

func readCleanupReceipt(state string, scope cleanupReceipt) (cleanupReceipt, error) {
	var rec cleanupReceipt
	dir := filepath.Join(state, "worktree-cleanup")
	for _, path := range []string{state, dir} {
		f, err := wtOpen(path, true)
		if err != nil {
			return rec, err
		}
		defer f.Close()
		if !wtOwned(f, 0700) {
			return rec, errWTChanged
		}
	}
	path := filepath.Join(dir, digestHex([]byte(scope.Repository+"\x00"+scope.Branch))+".json")
	if _, err := os.Lstat(path); err != nil {
		return rec, err
	}
	f, err := wtOpen(path, false)
	if err != nil {
		return rec, errWTChanged
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !wtOwned(f, 0600) || before.Size() > 4096 {
		return rec, errWTChanged
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || int64(len(raw)) != before.Size() || !utf8.Valid(raw) || !decodePayload(bytes.TrimSpace(raw), &rec) {
		return rec, errWTChanged
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || before.ModTime() != after.ModTime() || !wtOwned(f, 0600) {
		return rec, errWTChanged
	}
	return rec, nil
}

type removalProof struct {
	record cleanupReceipt
	online bool
}

func (p *wtPin) proof(ctx context.Context, state string, online bool) (removalProof, string) {
	scope, origin, err := p.receiptScope(ctx)
	if err != nil {
		return removalProof{}, "pr_unknown"
	}
	rec, err := readCleanupReceipt(state, scope)
	if err == nil {
		return removalProof{record: rec}, rec.check(scope, time.Now())
	}
	// Explicit opt-in can fill a missing record, never override contrary evidence.
	if !online || !errors.Is(err, os.ErrNotExist) {
		return removalProof{}, "pr_unknown"
	}
	rec, code := lookupWorktreePR(ctx, origin, scope)
	return removalProof{record: rec, online: true}, code
}

func (proof removalProof) validate(ctx context.Context, state string, p *wtPin) string {
	scope, _, err := p.receiptScope(ctx)
	if err != nil {
		return "pr_unknown"
	}
	rec, err := readCleanupReceipt(state, scope)
	if proof.online {
		if !errors.Is(err, os.ErrNotExist) {
			return "pr_unknown"
		}
	} else if err != nil || !rec.sameAs(proof.record) {
		return "pr_unknown"
	}
	return proof.record.check(scope, time.Now())
}

var wtGitHub = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:)([a-zA-Z0-9_-]+/[a-zA-Z0-9_][a-zA-Z0-9_.-]*)$`)

// A single matching closed/merged PR is the only affirmative online result.
// Request two so ambiguous results cannot be mistaken for a unique match.
func lookupWorktreePR(parent context.Context, origin string, scope cleanupReceipt) (cleanupReceipt, string) {
	m := wtGitHub.FindStringSubmatch(strings.TrimSuffix(origin, ".git"))
	if m == nil {
		return scope, "pr_unknown"
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "pr", "list", "--repo", "github.com/"+m[1], "--head", scope.Branch,
		"--state", "all", "--limit", "2", "--json", "state,headRefName,headRefOid,baseRefName,isCrossRepository")
	cmd.Env = append(testCommandEnv(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	var out hunkGitOutput
	cmd.Stdout = &out
	configureSubprocessGroup(cmd)
	if cmd.Run() != nil {
		return scope, "pr_unknown"
	}
	var rows []struct {
		State, HeadRefName, HeadRefOid, BaseRefName string
		IsCrossRepository                           *bool
	}
	raw := out.buffer.Bytes()
	if redact.ValidateJSONStructure(raw) != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
		return scope, "pr_unknown"
	}
	row := rows[0]
	if row.State == "OPEN" {
		return scope, "pr_open"
	}
	if row.IsCrossRepository == nil || *row.IsCrossRepository || row.HeadRefName != scope.Branch ||
		row.HeadRefOid != scope.Head || row.BaseRefName == "" || row.BaseRefName != scope.Base {
		return scope, "pr_unknown"
	}
	if row.State != "CLOSED" && row.State != "MERGED" {
		return scope, "pr_unknown"
	}
	scope.PRState = strings.ToLower(row.State)
	scope.CheckedAt = time.Now().UTC()
	scope.Expires = scope.CheckedAt.Add(5 * time.Minute)
	return scope, ""
}

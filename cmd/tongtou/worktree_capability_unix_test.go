//go:build darwin || linux

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreeUnverifiedCapabilityDeniesNativeAndWeb(t *testing.T) {
	f := newWTFixture(t)
	kept := f.create(t, "kept")
	target := filepath.Join(f.root, "blocked")
	trees := hunkTestGit(t, f.repo, "worktree", "list", "--porcelain", "-z")
	refs := hunkTestGit(t, f.repo, "show-ref")
	bin, log := writeFakeGit(t, "git version 2.54.0.windows.1")

	original := worktreePlatform
	t.Cleanup(func() { worktreePlatform = original })
	worktreePlatform = "windows"
	gate, err := CheckNativeWorktreeGate(bin)
	if err != nil || !gate.VersionEligible || gate.Enabled || gate.FeatureEnabled ||
		gate.EvidenceGap != "EG-29" || gate.Diagnostic != NativeGitUnverifiedDiagnostic {
		t.Fatalf("gate = %+v, err = %v", gate, err)
	}
	if err := NativeWorktreeAdd(bin, f.repo, target); err == nil || err.Error() != gate.Diagnostic {
		t.Fatalf("native add: %v", err)
	}
	if err := NativeWorktreeCleanup(bin, f.repo, kept); err == nil || err.Error() != gate.Diagnostic {
		t.Fatalf("native cleanup: %v", err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("unexpected native mutation log: %v", err)
	}
	assertDeniedWorktreeRequests(t, f, kept, gate)
	if !absentWorktree(target) || !bytes.Equal(trees, hunkTestGit(t, f.repo, "worktree", "list", "--porcelain", "-z")) ||
		!bytes.Equal(refs, hunkTestGit(t, f.repo, "show-ref")) {
		t.Fatal("denial changed a checkout, registration or ref")
	}
	hunkTestAssertFile(t, kept, "base\n")
}

func assertDeniedWorktreeRequests(t *testing.T, f wtFixture, kept string, gate NativeGate) {
	t.Helper()
	for method, body := range map[string]any{
		"POST":   map[string]string{"name": "blocked"},
		"DELETE": map[string]string{"path_id": wtDisplayID(kept)},
	} {
		w := recordBrief(f.app, f.request(t, method, wtAPI, body))
		briefStatus(t, w, http.StatusForbidden)
		var reply struct{ Error, Diagnostic, EvidenceGap string }
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Error != "worktree_write_unverified" ||
			reply.Diagnostic != gate.Diagnostic || reply.EvidenceGap != gate.EvidenceGap {
			t.Fatalf("%s: %s, err = %v", method, w.Body, err)
		}
	}
	if unlock, ok := f.app.worktreePermit(0); ok {
		unlock()
		t.Fatal("final mutation permit ignored the platform gate")
	}
}

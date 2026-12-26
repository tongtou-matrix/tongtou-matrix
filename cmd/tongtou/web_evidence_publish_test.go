package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

const testSealID = "pack-00112233445566778899aabbccddeeff"

func requireEvidenceStep(t *testing.T, err error, step string) {
	t.Helper()
	var failure *evidenceFailure
	if !errors.As(err, &failure) || failure.step != step || errors.Is(err, errEvidenceInput) {
		t.Fatalf("want internal step %s, got %v", step, err)
	}
}

func requireNoStage(t *testing.T, s *localState) {
	t.Helper()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".seal-") || strings.HasPrefix(entry.Name(), ".verify-") {
			t.Errorf("leaked stage %s", entry.Name())
		}
	}
}

func TestEvidenceRecordRollback(t *testing.T) {
	s := evidenceTestApp(t, "").state
	// Lose the journal between staging and record, after the preflight would have passed.
	if err := os.Remove(filepath.Join(s.dir, "audit.jsonl")); err != nil {
		t.Fatal(err)
	}
	_, err := stageAndPublishEvidence(s, testSealID, "note.txt", []byte("fixture"))
	requireEvidenceStep(t, err, "record_event")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lost original error: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(s.dir, "evidence")); err != nil || len(entries) != 0 {
		t.Fatalf("partial publish: %v %v", entries, err)
	}
	requireNoStage(t, s)
}

func TestEvidenceAnchorConflict(t *testing.T) {
	s := evidenceTestApp(t, "").state
	dir := filepath.Join(s.dir, "evidence", testSealID)
	packWrite(t, dir+".anchor.json", []byte("existing anchor"))
	_, err := stageAndPublishEvidence(s, testSealID, "note.txt", []byte("fixture"))
	requireNoStage(t, s)
	requireEvidenceStep(t, err, "publish_anchor")
	if !errors.Is(err, evidence.ErrPackExists) || string(packRead(t, dir+".anchor.json")) != "existing anchor" {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("published over conflict")
	}
}

func TestEvidenceRootFailure(t *testing.T) {
	app := evidenceTestApp(t, "")
	root := filepath.Join(app.state.dir, "evidence")
	if err := os.Rename(root, root+".saved"); err != nil {
		t.Fatal(err)
	}
	_, err := sealArtifact(app.state, "note.txt", []byte("sample"))
	requireEvidenceStep(t, err, "open_evidence_root")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lost missing-root cause: %v", err)
	}
	var logs bytes.Buffer
	prev, writer, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() { slog.SetDefault(prev); log.SetOutput(writer); log.SetFlags(flags) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	w := evidenceForm(t, app, "pack", "", map[string][]byte{"note.txt": []byte("sample")})
	expectEvidenceFailure(t, w, "local seal unavailable")
	if !strings.Contains(logs.String(), "step=open_evidence_root") || strings.Contains(logs.String(), app.state.dir) {
		t.Fatal(logs.String())
	}
	hidden := &os.PathError{Op: "open", Path: "private-file-value", Err: syscall.Errno(5)}
	logs.Reset()
	w = httptest.NewRecorder()
	sealError(w, errors.Join(evidenceStep("publish_dir", hidden), syscall.Errno(32)))
	expectEvidenceFailure(t, w, "local seal unavailable")
	if !strings.Contains(logs.String(), "step=publish_dir errno=5") || strings.Contains(logs.String(), hidden.Path) {
		t.Fatal(logs.String())
	}
	requireNoStage(t, app.state)
	if n, err := app.state.audit.VerifyAuditChain(); err != nil || n != 0 {
		t.Fatalf("unexpected events: %d %v", n, err)
	}
}

func TestEvidenceLimitsAndStat(t *testing.T) {
	err := checkEvidenceTarget("invalid\x00target")
	var pe *os.PathError
	if !errors.As(err, &pe) || errors.Is(err, evidence.ErrPackExists) {
		t.Fatalf("stat misclassified: %v", err)
	}
	for _, cause := range []error{errUploadSize, &http.MaxBytesError{Limit: 16}} {
		w := httptest.NewRecorder()
		sealError(w, fmt.Errorf("wrapped: %w", cause))
		if w.Code != 413 {
			t.Errorf("got %d", w.Code)
		}
	}
}

func TestEvidenceEphemeralAnchor(t *testing.T) {
	app := evidenceTestApp(t, "")
	result := sealTestUpload(t, app)
	var anchor evidence.TrustAnchor
	if err := json.Unmarshal(packRead(t, result.Anchor), &anchor); err != nil || anchor.OSIsolationStatus != "ephemeral_test" ||
		anchor.KeyTier != localPackTier || result.OfficialPass {
		t.Fatal("unexpected local anchor provenance")
	}
	if strings.Contains(result.VerifyCommand, ".seal-") || !strings.Contains(result.VerifyCommand, result.AnchorSHA256) {
		t.Fatal("staging path in command")
	}
	requireNoStage(t, app.state)
}

func TestVerifyHTTPMissingEvidenceRoot(t *testing.T) {
	app := evidenceTestApp(t, "")
	sealed := sealTestUpload(t, app)
	root := filepath.Dir(sealed.Dir)
	if err := os.Rename(root, root+".saved"); err != nil {
		t.Fatal(err)
	}
	w := evidencePost(app, "verify", fmt.Sprintf("{\"pack_id\":%q}", sealed.PackID))
	expectEvidenceFailure(t, w, "local verification unavailable")
}

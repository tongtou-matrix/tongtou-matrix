//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWinEvidencePublish(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Alice's files $HOME")
	s, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	result, err := sealArtifact(s, "note.txt", []byte("Windows local sample"))
	if err != nil {
		var code windows.Errno
		errors.As(err, &code)
		t.Fatalf("sealArtifact failed: %v (Win32=%d)", err, uint32(code))
	}
	if !strings.Contains(result.VerifyCommand, "Alice''s files $HOME") ||
		!strings.Contains(result.VerifyCommand, filepath.Join("evidence", result.PackID)+".anchor.json'") {
		t.Fatalf("PowerShell command: %q", result.VerifyCommand)
	}
	report, err := verifyStoredEvidence(s, result.PackID, "", nil)
	if err != nil || report.Status != "LOCAL_PASS" || report.OfficialPass {
		t.Fatalf("%+v %v", report, err)
	}
	requireNoStage(t, s)
	grantUsersAccess(t, filepath.Join(s.dir, "evidence"), "FR")
	_, err = sealArtifact(s, "note.txt", []byte("second sample"))
	requireEvidenceStep(t, err, "open_evidence_root")
	requireNoStage(t, s)
}

func TestWinEvidenceRetry(t *testing.T) {
	for _, tc := range []struct {
		code windows.Errno
		want int
	}{
		{windows.ERROR_LOCK_VIOLATION, 4}, {windows.ERROR_SHARING_VIOLATION, 4},
		{windows.ERROR_ACCESS_DENIED, 1}, {windows.ERROR_FILE_EXISTS, 1},
	} {
		calls := 0
		err := retrySealMove(func() error { calls++; return fmt.Errorf("move: %w", tc.code) })
		if !errors.Is(err, tc.code) || calls != tc.want {
			t.Errorf("%v: %d calls, %v", tc.code, calls, err)
		}
	}
	calls := 0
	if err := retrySealMove(func() error {
		calls++
		if calls == 1 {
			return windows.ERROR_SHARING_VIOLATION
		}
		return nil
	}); err != nil || calls != 2 {
		t.Fatalf("transient: %d %v", calls, err)
	}
}

// Simulate loss of the process after any durable step by closing every handle
// without rollback or clearing the intent. Restart uses the normal startup path.
func leaveWinSealPrepared(t *testing.T, s *localState, step int) {
	t.Helper()
	sealed := stageEvidenceFixture(t, s)
	prep := sealPrepared{ID: testSealID, Pin: sealed.AnchorSHA256, Stage: filepath.Base(filepath.Dir(sealed.Anchor))}
	err := withSealJournal(s, true, func(state, parent windows.Handle, journal *os.File) error {
		return prep.withStage(state, parent, func(anchor, pack sealMove) error {
			if err := anchor.identify(); err != nil {
				return err
			}
			if err := pack.identify(); err != nil {
				return err
			}
			prep.Anchor, prep.Pack = anchor.key, pack.key
			if err := saveSealPrepared(journal, prep); err != nil || step == 0 {
				return err
			}
			if err := anchor.apply(true); err != nil || step == 1 {
				return err
			}
			if err := pack.apply(true); err != nil || step == 2 {
				return err
			}
			return recordEvidence(s, prep.ID, prep.Pin)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWinEvidenceReconcile(t *testing.T) {
	for step, name := range []string{"prepared", "anchor", "pair", "recorded"} {
		t.Run(name, func(t *testing.T) {
			s, err := openState(filepath.Join(t.TempDir(), "state"))
			if err != nil {
				t.Fatal(err)
			}
			leaveWinSealPrepared(t, s, step)
			restarted, err := openState(s.dir)
			if err != nil {
				t.Fatal(err)
			}
			requireNoStage(t, restarted)
			if len(packRead(t, filepath.Join(s.dir, sealJournal))) != 0 {
				t.Fatal("intent not cleared")
			}
			if step == 3 {
				report, err := verifyStoredEvidence(restarted, testSealID, "", nil)
				if err != nil || report.Status != "LOCAL_PASS" {
					t.Fatalf("committed pair lost: %+v %v", report, err)
				}
			} else if files, err := os.ReadDir(filepath.Join(s.dir, "evidence")); err != nil || len(files) != 0 {
				t.Fatalf("partial pair: %v %v", files, err)
			}
			if err := recoverEvidence(restarted); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWinEvidenceReconcileIdentityMismatch(t *testing.T) {
	s, err := openState(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	leaveWinSealPrepared(t, s, 1)
	anchor := filepath.Join(s.dir, "evidence", testSealID+".anchor.json")
	if err := os.Rename(anchor, anchor+".saved"); err != nil {
		t.Fatal(err)
	}
	packWrite(t, anchor, []byte("unrelated"))
	requireEvidenceStep(t, recoverEvidence(s), "reconcile_publish")
	if string(packRead(t, anchor)) != "unrelated" || len(packRead(t, filepath.Join(s.dir, sealJournal))) == 0 {
		t.Fatal("conflict overwritten or intent dropped")
	}
}

func stageEvidenceFixture(t *testing.T, s *localState) packResult {
	t.Helper()
	stage, err := os.MkdirTemp(s.dir, ".seal-")
	if err != nil {
		t.Fatal(err)
	}
	demoPinMu.Lock()
	defer demoPinMu.Unlock()
	sealed, err := sealLocalPack(stage, testSealID, "note.txt", []byte("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestWinEvidenceHTTPAndRollback(t *testing.T) {
	t.Run("record", TestEvidenceRecordRollback)
	t.Run("anchor", TestEvidenceAnchorConflict)
	t.Run("run", TestRunSealHTTP)
	t.Run("pack", TestPackHTTPConflict)
}

func TestWinEvidenceReconcileStageConflict(t *testing.T) {
	s, err := openState(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	leaveWinSealPrepared(t, s, 3)
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !sealStageName.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := privateDirectory(path); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			requireEvidenceStep(t, recoverEvidence(s), "reconcile_publish")
			if len(packRead(t, filepath.Join(s.dir, sealJournal))) == 0 {
				t.Fatal("lost intent on cleanup conflict")
			}
		}
		return
	}
	t.Fatal("missing prepared stage")
}

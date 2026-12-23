package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

type localState struct {
	dir         string
	audit       *observe.FileStore
	transcripts *transcript.Store
}

var errCipher = errors.New("encrypted history unavailable; check private key permissions and existing data")

// gateDefaultStartupState enforces Plan V3.6 §2.3/§2.4a/§2.5 read-only startup
// gating before any default-root directory creation or business I/O (F1-01 / B1).
// When explicit --state-dir is provided (dir != ""), row a (M3) applies directly.
func gateDefaultStartupState() (string, error) {
	leaf, lErr := brand.DefaultStateLeaf("")
	if lErr == nil && leaf != "" {
		// If new-side <leaf>/state exists or <leaf>/migrate/ has journals, NEVER
		// silently fall back to legacy ~/.tongtou (F1-01 / B1 / Codex R6-R7).
		if info, stErr := os.Lstat(leafStateDirPath(leaf)); stErr == nil && info.IsDir() {
			return "", errors.New("state migrated to protected leaf; unlock Vault or pass explicit --state-dir (Halted)")
		}
		if active, archs, jErr := listMigrateJournals(leaf); jErr != nil || len(active) > 0 || len(archs) > 0 {
			return "", errors.New("incomplete or archived migration detected in protected leaf; run tongtou state status / migrate before startup (Halted)")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errState
	}
	dir, err := brand.ResolveConfigDir(brand.DefaultConfig(), home)
	if err != nil {
		return "", errState
	}
	return dir, nil
}

func resolveStateDir(dir string) (string, error) {
	if dir == "" {
		var err error
		dir, err = gateDefaultStartupState()
		if err != nil {
			return "", err
		}
	}
	root, err := packAbsolute(dir)
	if err != nil || root == filepath.Dir(root) {
		return "", errState
	}
	return root, nil
}

// Observation and stdio MCP do not need access to the encryption key.
func openAuditState(dir string) (*localState, error) {
	root, err := resolveStateDir(dir)
	if err != nil {
		return nil, err
	}
	if err = privateDirectory(root); err != nil {
		return nil, stateDirFailure(err)
	}
	store, err := observe.NewFileStore(root)
	if err != nil {
		return nil, errors.New("cannot open private audit log")
	}
	return &localState{dir: root, audit: store}, nil
}

func openState(dir string) (*localState, error) {
	s, err := openAuditState(dir)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"transcript", "evidence"} {
		if err = privateDirectory(filepath.Join(s.dir, name)); err != nil {
			return nil, stateDirFailure(err)
		}
	}
	key, err := stateKey(s.dir)
	if err != nil {
		return nil, errCipher
	}
	defer clear(key)
	cipher, err := transcript.NewAEADCipher(key)
	if err != nil {
		return nil, errCipher
	}
	s.transcripts, err = transcript.NewStore(transcript.Options{
		StateDir: s.dir, Subdir: "transcript", Cipher: cipher,
	})
	if err != nil {
		return nil, errCipher
	}
	// Never append a fresh session under a different key in an existing library.
	if _, err = s.transcripts.SnapshotSummary(); err != nil {
		return nil, errCipher
	}
	return s, nil
}

func (s *localState) record(id, kind, payload string) error {
	task := observe.TaskRecord{TaskID: id, State: "completed", StageID: kind}
	_, err := s.audit.Append(task, kind, "tongtou", payload)
	return err
}

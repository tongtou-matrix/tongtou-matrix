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

var errState = errors.New("state requires a private 0700 directory outside Git with safe ancestors")
var errCipher = errors.New("encrypted history unavailable; check private key permissions and existing data")

func resolveStateDir(dir string) (string, error) {
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", errState
		}
		dir, err = brand.ResolveConfigDir(brand.DefaultConfig(), home)
		if err != nil {
			return "", errState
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
		return nil, errState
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
			return nil, errState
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

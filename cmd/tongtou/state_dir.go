package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

func stateDirOverlapsLeaf(abs, leaf string) bool {
	if abs == "" || leaf == "" {
		return false
	}
	cleanAbs := filepath.Clean(abs)
	cleanLeaf := filepath.Clean(leaf)
	sep := string(filepath.Separator)
	return cleanAbs == cleanLeaf ||
		strings.HasPrefix(cleanAbs+sep, cleanLeaf+sep) ||
		strings.HasPrefix(cleanLeaf+sep, cleanAbs+sep)
}

func probeExplicitDirSafetyForStartup(abs string) bool {
	if abs == "" {
		return false
	}
	if _, err := os.Lstat(abs); err == nil {
		return checkPrivateDirectory(abs, false) == nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return brand.VerifyDirAncestorsNoFollow(filepath.Dir(abs)) == nil
}

// gateStartupStateRoot routes EVERY production startup (web/run/transcript/
// observe/mcp/bus/trio/watch) through Plan V3.6 §2.3/§2.4a/§2.5 ResolveStateRoot
// BEFORE any directory creation or business I/O (F1-01 / B1).
func gateStartupStateRoot(dir string, strictExplicit bool) (string, error) {
	leaf, _ := brand.DefaultStateLeaf("")
	if dir != "" {
		abs, err := packAbsolute(dir)
		if err != nil || abs == filepath.Dir(abs) {
			return "", errState
		}
		// Never allow --state-dir to bypass Vault/migration protection by targeting <leaf>.
		if stateDirOverlapsLeaf(abs, leaf) {
			if _, stErr := os.Lstat(leafStateDirPath(leaf)); stErr == nil || !errors.Is(stErr, os.ErrNotExist) {
				return "", fmt.Errorf("%w: explicit --state-dir overlaps protected leaf; use tongtou state status / migrate", ErrMigrationHalted)
			}
			if active, archs, jErr := listMigrateJournals(leaf); jErr != nil || len(active) > 0 || len(archs) > 0 {
				return "", fmt.Errorf("%w: explicit --state-dir overlaps active migration leaf", ErrMigrationHalted)
			}
		}
		safe := probeExplicitDirSafetyForStartup(abs)
		if !safe && !strictExplicit {
			if eval, eErr := filepath.EvalSymlinks(abs); eErr == nil {
				safe = brand.VerifyDirAncestorsNoFollow(eval) == nil
			}
		}
		dec := ResolveStateRoot(RootDetectInput{
			ExplicitStateDir: abs,
			ExplicitDirSafe:  safe,
			LeafDir:          leaf,
		})
		if dec.Halted {
			return "", fmt.Errorf("%w: compat=%s row=%s (%s)", ErrMigrationHalted, dec.Compat, dec.TableRow, dec.Diagnostic)
		}
		return abs, nil
	}

	legDir, legSafe := probeLegacyDefaultDir()
	dec := ResolveStateRoot(RootDetectInput{
		LeafDir:            leaf,
		LegacyDefaultDir:   legDir,
		LegacyAncestorSafe: legSafe,
		Interactive:        isTerminalFD(int(os.Stdin.Fd())),
	})
	if dec.Halted {
		return "", fmt.Errorf("%w: compat=%s row=%s (%s)", ErrMigrationHalted, dec.Compat, dec.TableRow, dec.Diagnostic)
	}
	if legDir == "" {
		return "", errState
	}
	return legDir, nil
}

func resolveStateDir(dir string) (string, error) {
	root, err := gateStartupStateRoot(dir, false)
	if err != nil {
		return "", err
	}
	root, err = packAbsolute(root)
	if err != nil || root == filepath.Dir(root) {
		return "", errState
	}
	return root, nil
}

// Observation and stdio MCP do not need access to the encryption key.
func openAuditState(dir string) (*localState, error) {
	root, err := gateStartupStateRoot(dir, true)
	if err != nil {
		return nil, err
	}
	root, err = packAbsolute(root)
	if err != nil || root == filepath.Dir(root) {
		return nil, errState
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

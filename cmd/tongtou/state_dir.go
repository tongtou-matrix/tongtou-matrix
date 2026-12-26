package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
)

var (
	activeVaultMu  sync.RWMutex
	activeVaultVRK []byte
)

func currentActiveVaultVRK() []byte {
	activeVaultMu.RLock()
	defer activeVaultMu.RUnlock()
	if len(activeVaultVRK) != vaultKeyBytes {
		return nil
	}
	cp := make([]byte, len(activeVaultVRK))
	copy(cp, activeVaultVRK)
	return cp
}

// unlockProcessVaultForStartup unlocks the default protected leaf Vault via an
// inherited passphrase FD and binds the verified VRK for production startup
// routing (Codex R4 R3-1). Callers MUST defer the returned cleanup.
func unlockProcessVaultForStartup(passFD int) (func(), error) {
	if passFD < 0 {
		return func() {}, nil
	}
	leaf, err := brand.DefaultStateLeaf("")
	if err != nil || leaf == "" {
		return nil, fmt.Errorf("%w: resolve protected state leaf: %v", ErrMigrationHalted, err)
	}
	pass, err := ReadPassphraseFromFD(passFD)
	if err != nil {
		return nil, err
	}
	vrk, err := UnlockVault(leaf, pass, nil)
	if err != nil {
		return nil, err
	}
	activeVaultMu.Lock()
	if len(activeVaultVRK) > 0 {
		zeroBytes(activeVaultVRK)
	}
	activeVaultVRK = vrk
	activeVaultMu.Unlock()
	return func() {
		activeVaultMu.Lock()
		zeroBytes(activeVaultVRK)
		activeVaultVRK = nil
		activeVaultMu.Unlock()
	}, nil
}

type localState struct {
	dir         string
	audit       *observe.FileStore
	transcripts *transcript.Store
}

var errCipher = errors.New("encrypted history unavailable; check private key permissions and existing data")

// canonicalIdentity resolves existing path prefix symlinks so overlap and safety
// checks operate on the exact same directory identity (Codex R3 #2).
func canonicalIdentity(p string) string {
	clean := filepath.Clean(p)
	if eval, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(eval)
	}
	// Resolve longest existing ancestor prefix for not-yet-created targets.
	cur := clean
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		if eval, err := filepath.EvalSymlinks(parent); err == nil {
			parts := append([]string{filepath.Clean(eval)}, tail...)
			return filepath.Clean(filepath.Join(parts...))
		}
		cur = parent
	}
}

func normPathForCompare(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func pathOverlaps(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	na := normPathForCompare(a)
	nb := normPathForCompare(b)
	sep := string(filepath.Separator)
	return na == nb || strings.HasPrefix(na+sep, nb+sep) || strings.HasPrefix(nb+sep, na+sep)
}

func stateDirOverlapsLeaf(abs, leaf string) bool {
	if abs == "" || leaf == "" {
		return false
	}
	canonAbs := canonicalIdentity(abs)
	canonLeaf := canonicalIdentity(leaf)
	if pathOverlaps(abs, leaf) || pathOverlaps(canonAbs, canonLeaf) || pathOverlaps(canonAbs, leaf) || pathOverlaps(abs, canonLeaf) {
		return true
	}
	if aInfo, aErr := os.Stat(canonAbs); aErr == nil {
		if lInfo, lErr := os.Stat(canonLeaf); lErr == nil && os.SameFile(aInfo, lInfo) {
			return true
		}
	}
	return false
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

// gateStartupStateRoot routes EVERY production startup through Plan V3.6
// §2.3/§2.4a/§2.5 ResolveStateRoot BEFORE any directory creation or business I/O.
// Propagates DefaultStateLeaf errors fail-closed and selects <leaf>/state on
// verified unlocked M4 (Codex R3 #1 & #2).
func gateStartupStateRoot(dir string, vrk []byte, strictExplicit bool) (string, error) {
	leaf, lErr := brand.DefaultStateLeaf("")
	if lErr != nil || leaf == "" {
		return "", fmt.Errorf("%w: resolve protected state leaf: %v", ErrMigrationHalted, lErr)
	}
	if dir != "" {
		abs, err := packAbsolute(dir)
		if err != nil || abs == filepath.Dir(abs) {
			return "", errState
		}
		target := abs
		if !strictExplicit && runtime.GOOS == "darwin" && strings.HasPrefix(target, "/var/") {
			if eval, eErr := filepath.EvalSymlinks(target); eErr == nil && strings.HasPrefix(eval, "/private/var/") {
				target = filepath.Clean(eval)
			}
		}
		safe := probeExplicitDirSafetyForStartup(target)
		// Non-strict helper callers (watch/guardrail/bus) may pass an existing 0755
		// directory such as t.TempDir(); still enforce O_NOFOLLOW ancestor & target
		// verification without allowing symlinks (Codex R3 #2).
		if !safe && !strictExplicit {
			if st, stErr := os.Lstat(target); stErr == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
				safe = brand.VerifyDirAncestorsNoFollow(target) == nil
			}
		}
		if stateDirOverlapsLeaf(abs, leaf) || stateDirOverlapsLeaf(target, leaf) {
			if _, stErr := os.Lstat(leafStateDirPath(leaf)); stErr == nil || !errors.Is(stErr, os.ErrNotExist) {
				return "", fmt.Errorf("%w: explicit --state-dir overlaps protected leaf; use tongtou state status / migrate", ErrMigrationHalted)
			}
			if active, archs, jErr := listMigrateJournals(leaf); jErr != nil || len(active) > 0 || len(archs) > 0 {
				return "", fmt.Errorf("%w: explicit --state-dir overlaps active migration leaf", ErrMigrationHalted)
			}
		}
		dec := ResolveStateRoot(RootDetectInput{
			ExplicitStateDir: target,
			ExplicitDirSafe:  safe,
			LeafDir:          leaf,
		})
		if dec.Halted {
			return "", fmt.Errorf("%w: compat=%s row=%s (%s)", ErrMigrationHalted, dec.Compat, dec.TableRow, dec.Diagnostic)
		}
		return target, nil
	}

	legDir, legSafe := probeLegacyDefaultDir()
	dec := ResolveStateRoot(RootDetectInput{
		LeafDir:            leaf,
		LegacyDefaultDir:   legDir,
		LegacyAncestorSafe: legSafe,
		VRK:                vrk,
		Interactive:        isTerminalFD(int(os.Stdin.Fd())),
	})
	if dec.Halted {
		return "", fmt.Errorf("%w: compat=%s row=%s (%s)", ErrMigrationHalted, dec.Compat, dec.TableRow, dec.Diagnostic)
	}
	switch dec.Compat {
	case CompatM4:
		integrity := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false)
		if integrity.PrimaryState == "Halted" || integrity.ReadOnly {
			return "", fmt.Errorf("%w: integrity=%s (%s)", ErrMigrationHalted, integrity.PrimaryState, integrity.Reason)
		}
		return leafStateDirPath(leaf), nil
	case CompatM0, CompatM1:
		if legDir == "" {
			return "", errState
		}
		return legDir, nil
	default:
		return "", fmt.Errorf("%w: unsupported startup compat=%s", ErrMigrationHalted, dec.Compat)
	}
}

func resolveStateDir(dir string) (string, error) {
	vrk := currentActiveVaultVRK()
	defer zeroBytes(vrk)
	return resolveStateDirWithVRK(dir, vrk)
}

func resolveStateDirWithVRK(dir string, vrk []byte) (string, error) {
	root, err := gateStartupStateRoot(dir, vrk, false)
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
	vrk := currentActiveVaultVRK()
	defer zeroBytes(vrk)
	return openAuditStateWithVRK(dir, vrk)
}

func openAuditStateWithVRK(dir string, vrk []byte) (*localState, error) {
	root, err := gateStartupStateRoot(dir, vrk, true)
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
	vrk := currentActiveVaultVRK()
	defer zeroBytes(vrk)
	return openStateWithVRK(dir, vrk)
}

func openStateWithVRK(dir string, vrk []byte) (*localState, error) {
	s, err := openAuditStateWithVRK(dir, vrk)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"transcript", "evidence"} {
		if err = privateDirectory(filepath.Join(s.dir, name)); err != nil {
			return nil, stateDirFailure(err)
		}
	}
	if err = recoverEvidence(s); err != nil {
		logEvidenceFailure(err)
		return nil, stateDirFailure(err)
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

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const (
	vaultBackoffThreshold = 5
	vaultBackoffBaseSec   = 30
	vaultBackoffMaxSec    = 3600
	vaultMaxPassphraseLen = 4096
)

var (
	ErrVaultBackoffActive = errors.New("vault unlock temporarily locked by exponential backoff")
)

// VaultUnlockState persists consecutive unlock failures and clock-rollback
// watermark in <leaf>/vault/unlock.state (same ACL/mode as leaf).
type VaultUnlockState struct {
	FailedCount      int   `json:"failed_count"`
	NextAllowedUnix  int64 `json:"next_allowed_unix"`
	LastObservedUnix int64 `json:"last_observed_unix"`
}

type rawVaultUnlockState struct {
	FailedCount      *int   `json:"failed_count"`
	NextAllowedUnix  *int64 `json:"next_allowed_unix"`
	LastObservedUnix *int64 `json:"last_observed_unix"`
}

func vaultUnlockStatePath(leafDir string) string {
	return filepath.Join(vaultDirPath(leafDir), vaultUnlockStateFilename)
}

func computeVaultBackoffSeconds(failedCount int) int64 {
	if failedCount < vaultBackoffThreshold {
		return 0
	}
	shift := failedCount - vaultBackoffThreshold
	if shift > 10 {
		return vaultBackoffMaxSec
	}
	delay := int64(vaultBackoffBaseSec) << shift
	if delay > vaultBackoffMaxSec || delay <= 0 {
		return vaultBackoffMaxSec
	}
	return delay
}

// loadUnlockState strictly validates all required fields so incomplete JSON
// such as "{}" can never spoof FailedCount=0 (F1-12).
func loadUnlockState(leafDir string) (VaultUnlockState, bool, error) {
	p := vaultUnlockStatePath(leafDir)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return VaultUnlockState{}, false, nil
		}
		return VaultUnlockState{}, true, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r rawVaultUnlockState
	if err := dec.Decode(&r); err != nil {
		return VaultUnlockState{}, true, ErrVaultCorrupt
	}
	if r.FailedCount == nil || r.NextAllowedUnix == nil || r.LastObservedUnix == nil {
		return VaultUnlockState{}, true, ErrVaultCorrupt
	}
	if *r.FailedCount < 0 || *r.LastObservedUnix <= 0 || *r.NextAllowedUnix < 0 {
		return VaultUnlockState{}, true, ErrVaultCorrupt
	}
	return VaultUnlockState{
		FailedCount:      *r.FailedCount,
		NextAllowedUnix:  *r.NextAllowedUnix,
		LastObservedUnix: *r.LastObservedUnix,
	}, true, nil
}

func saveUnlockStateDurable(leafDir string, st VaultUnlockState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomicDurable(vaultUnlockStatePath(leafDir), raw, 0o600)
}

// UnlockVault verifies the passphrase under the cross-process leaf exclusive
// lock while enforcing persistent exponential backoff and monotonic
// clock-rollback defense (Plan V3.6 §3.3, B4 / F1-04 / F1-12).
func UnlockVault(leafDir, passphrase string, now func() time.Time) ([]byte, error) {
	if err := brand.VerifyProtectedLeafReadOnly(leafDir); err != nil {
		return nil, fmt.Errorf("%w: leaf verification failed: %v", ErrVaultHalted, err)
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultHalted, err)
	}
	defer lockFile.Close()
	return unlockVaultLocked(leafDir, passphrase, now)
}

func unlockVaultLocked(leafDir, passphrase string, now func() time.Time) ([]byte, error) {
	if now == nil {
		now = time.Now
	}
	nowUnix := now().UTC().Unix()

	hdr, err := readVaultHeader(leafDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultHalted, err)
	}

	st, exists, stErr := loadUnlockState(leafDir)
	if !exists || stErr != nil {
		if stErr != nil && !errors.Is(stErr, ErrVaultCorrupt) {
			return nil, fmt.Errorf("%w: unlock state unreadable: %v", ErrVaultHalted, stErr)
		}
		// Fail closed: missing or corrupted unlock.state while header exists
		// starts at threshold backoff rather than resetting to zero (T-V-03).
		delay := computeVaultBackoffSeconds(vaultBackoffThreshold)
		st = VaultUnlockState{
			FailedCount:      vaultBackoffThreshold,
			LastObservedUnix: nowUnix,
			NextAllowedUnix:  nowUnix + delay,
		}
		if wErr := saveUnlockStateDurable(leafDir, st); wErr != nil {
			return nil, fmt.Errorf("%w: persist missing/corrupt unlock state: %v", ErrVaultHalted, wErr)
		}
		return nil, fmt.Errorf("%w: unlock state missing or corrupted; backoff %ds applied", ErrVaultBackoffActive, delay)
	}

	// Clock rollback guard (B4 / F1-12 / T-V-04):
	// If wall clock rolled backward below LastObservedUnix:
	//   - Preserve full remaining wait by shifting NextAllowedUnix AND updating
	//     LastObservedUnix to nowUnix on the same time base, propagating persist errors.
	//   - Subsequent calls at nowUnix or nowUnix+1s see NextAllowedUnix > nowUnix
	//     and NEVER shorten or bypass the backoff window!
	if nowUnix < st.LastObservedUnix {
		if st.NextAllowedUnix > st.LastObservedUnix {
			remaining := st.NextAllowedUnix - st.LastObservedUnix
			st.LastObservedUnix = nowUnix
			st.NextAllowedUnix = nowUnix + remaining
			if wErr := saveUnlockStateDurable(leafDir, st); wErr != nil {
				return nil, fmt.Errorf("%w: persist clock-rollback backoff: %v", ErrVaultHalted, wErr)
			}
			return nil, fmt.Errorf("%w: clock rollback detected; wait %ds", ErrVaultBackoffActive, remaining)
		}
		// Even when not actively in backoff, do not let clock rollback advance past active wait.
		if st.NextAllowedUnix > nowUnix {
			return nil, fmt.Errorf("%w: retry after %ds", ErrVaultBackoffActive, st.NextAllowedUnix-nowUnix)
		}
	}

	if st.NextAllowedUnix > nowUnix {
		return nil, fmt.Errorf("%w: retry after %ds", ErrVaultBackoffActive, st.NextAllowedUnix-nowUnix)
	}

	vrk, unwrapErr := unwrapVaultWithPassphrase(hdr, passphrase)
	if unwrapErr != nil {
		st.FailedCount++
		if nowUnix > st.LastObservedUnix {
			st.LastObservedUnix = nowUnix
		}
		delay := computeVaultBackoffSeconds(st.FailedCount)
		if delay > 0 {
			st.NextAllowedUnix = st.LastObservedUnix + delay
		}
		// Persist BEFORE returning failure (Plan V3.6 §3.3).
		if wErr := saveUnlockStateDurable(leafDir, st); wErr != nil {
			return nil, fmt.Errorf("%w: persist backoff failed: %v", ErrVaultHalted, wErr)
		}
		if errors.Is(unwrapErr, ErrVaultCorrupt) {
			return nil, fmt.Errorf("%w: %v", ErrVaultHalted, unwrapErr)
		}
		return nil, fmt.Errorf("%w: %v (failures=%d, backoff=%ds)", ErrVaultHalted, unwrapErr, st.FailedCount, delay)
	}

	// Successful unlock resets failure counter durably.
	st.FailedCount = 0
	st.NextAllowedUnix = 0
	if nowUnix > st.LastObservedUnix {
		st.LastObservedUnix = nowUnix
	}
	if wErr := saveUnlockStateDurable(leafDir, st); wErr != nil {
		zeroBytes(vrk)
		return nil, fmt.Errorf("%w: persist unlock state reset: %v", ErrVaultHalted, wErr)
	}
	return vrk, nil
}

// UnlockVaultReadOnly verifies the passphrase purely in memory without writing
// unlock.state (used by constrained recovery paths such as --abort so C-03
// write set is never violated, F1-03).
func UnlockVaultReadOnly(leafDir, passphrase string) ([]byte, error) {
	if err := brand.VerifyProtectedLeafReadOnly(leafDir); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultHalted, err)
	}
	hdr, err := readVaultHeader(leafDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultHalted, err)
	}
	return unwrapVaultWithPassphrase(hdr, passphrase)
}

// InitVaultWithState initializes a new Vault under the cross-process leaf
// exclusive lock and writes initial clean unlock.state durably (F1-03 / F1-04).
func InitVaultWithState(leafDir, passphrase string, iterations int, now func() time.Time) ([]byte, error) {
	if err := brand.EnsureProtectedLeaf(leafDir); err != nil {
		return nil, err
	}
	lockFile, err := brand.LockExclusiveFile(leafExclusiveLockPath(leafDir))
	if err != nil {
		return nil, err
	}
	defer lockFile.Close()
	return initVaultWithStateLocked(leafDir, passphrase, iterations, now)
}

func initVaultWithStateLocked(leafDir, passphrase string, iterations int, now func() time.Time) ([]byte, error) {
	if now == nil {
		now = time.Now
	}
	vrk, err := InitVault(leafDir, passphrase, iterations)
	if err != nil {
		return nil, err
	}
	st := VaultUnlockState{
		FailedCount:      0,
		NextAllowedUnix:  0,
		LastObservedUnix: now().UTC().Unix(),
	}
	if err := saveUnlockStateDurable(leafDir, st); err != nil {
		zeroBytes(vrk)
		return nil, err
	}
	return vrk, nil
}

// ReadPassphraseFromFD reads a single-line passphrase once from an inherited
// file descriptor and immediately closes it (Plan V3.6 §3.3, non-argv, non-env).
func ReadPassphraseFromFD(fd int) (string, error) {
	if fd < 0 {
		return "", errors.New("invalid passphrase file descriptor")
	}
	f := os.NewFile(uintptr(fd), "passphrase-fd")
	if f == nil {
		return "", errors.New("unable to open passphrase file descriptor")
	}
	defer f.Close()
	return ReadPassphraseFromReader(f)
}

// ReadPassphraseFromReader reads a bounded single-line passphrase from an
// explicit stream (inherited FD or desktop mTLS/stdin channel).
func ReadPassphraseFromReader(r io.Reader) (string, error) {
	if r == nil {
		return "", errors.New("nil passphrase reader")
	}
	limited := io.LimitReader(r, vaultMaxPassphraseLen+2)
	br := bufio.NewReader(limited)
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	pass := strings.TrimRight(line, "\r\n")
	if len(pass) > vaultMaxPassphraseLen {
		return "", errors.New("passphrase exceeds maximum length")
	}
	if pass == "" {
		return "", errors.New("empty passphrase")
	}
	return pass, nil
}

// AcquirePassphraseCLI enforces §3.3: uses --passphrase-fd N when supplied, or
// real no-echo TTY otherwise; rejects echoed non-TTY stdin (B9 / F1-13).
func AcquirePassphraseCLI(passFD int, prompt string) (string, error) {
	if passFD >= 0 {
		return ReadPassphraseFromFD(passFD)
	}
	if !isTerminalFD(int(os.Stdin.Fd())) {
		return "", errors.New("passphrase requires --passphrase-fd N in non-interactive mode (echoed stdin refused)")
	}
	return ReadPassphraseFromTTY(prompt)
}

// RejectInsecurePassphraseFlags enforces §3.3: passphrases MUST NEVER be passed
// via command-line arguments or environment variables.
func RejectInsecurePassphraseFlags(args []string) error {
	for _, a := range args {
		low := strings.ToLower(a)
		if low == "--passphrase" || strings.HasPrefix(low, "--passphrase=") ||
			low == "--password" || strings.HasPrefix(low, "--password=") {
			return errors.New("passphrase via argv is forbidden; use --passphrase-fd N or interactive TTY")
		}
	}
	for _, env := range []string{"TONGTOU_PASSPHRASE", "TONGTOU_VAULT_PASSPHRASE", "TONGTOU_PASSWORD"} {
		if os.Getenv(env) != "" {
			return fmt.Errorf("passphrase via environment variable %s is forbidden; use --passphrase-fd N or TTY", env)
		}
	}
	return nil
}

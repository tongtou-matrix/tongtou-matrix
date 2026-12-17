package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

type demoResult struct {
	Checks    []demoCheck `json:"checks"`
	SHA256    string      `json:"sha256"`
	PackID    string      `json:"pack_id"`
	ElapsedMS int64       `json:"elapsed_ms"`
}

type demoExperiment struct {
	PackID         string `json:"-"`
	Verified       bool   `json:"verified"`
	SHA256         string `json:"sha256"`
	OriginalSHA256 string `json:"original_sha256"`
	Before         string `json:"before"`
	After          string `json:"after"`
	Diagnostic     string `json:"diagnostic"`
}

func runWebDemo() (any, error) {
	start := time.Now()
	result, err := runDemoChecks()
	if err != nil {
		return nil, err
	}
	result.ElapsedMS = time.Since(start).Milliseconds()
	return result, nil
}

func runWebTamper(tamper bool) (any, error) {
	return runDemoExperiment(tamper)
}

// demoTempDir chooses a temporary directory with safe ancestor permissions so
// offline demo works out of the box on Linux where default /tmp is 1777.
// It honors an already-private TMPDIR (matching macOS and test overrides) and
// falls back to the user's home directory, mirroring transcriptDemo.
func demoTempDir() (string, error) {
	if raw := os.TempDir(); raw != "" {
		if resolved, err := filepath.EvalSymlinks(raw); err == nil && privateDirectory(resolved) == nil {
			return os.MkdirTemp(resolved, "tongtou-demo-*")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return os.MkdirTemp(home, ".tongtou-demo-*")
}

func runDemoExperiment(tamper bool) (result demoExperiment, err error) {
	root, err := demoTempDir()
	if err != nil {
		return result, fmt.Errorf("create temporary demo: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(root); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("clean temporary demo: %w", cleanupErr))
		}
	}()
	secureRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return result, fmt.Errorf("resolve temporary demo directory: %w", err)
	}
	dir, restorePin, err := makeDemoPack(secureRoot)
	if err != nil {
		return result, fmt.Errorf("sign synthetic pack: %w", err)
	}
	defer restorePin()
	return verifyDemoManifest(dir, tamper)
}

func verifyOriginalDemoPack(dir string) (string, error) {
	good, err := evidence.VerifyPack(dir)
	if err != nil {
		return "", fmt.Errorf("verify original demo pack: %w", err)
	}
	if good.ManifestV2 == nil || !good.IntegrityOK || !good.OfficialPass || !good.CanStampIndependent {
		return "", errors.New("signed synthetic pack failed verification")
	}
	if err := checkDemoQuorum(*good.ManifestV2); err != nil {
		return "", fmt.Errorf("provenance quorum: %w", err)
	}
	return good.ManifestV2.PackID, nil
}

func verifyDemoManifest(dir string, tamper bool) (demoExperiment, error) {
	var result demoExperiment
	packID, err := verifyOriginalDemoPack(dir)
	if err != nil {
		return result, err
	}
	path := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return result, err
	}
	// Choose a readable signed value that leaves JSON, schema and pack ID valid.
	const field = `"object_id":"` + demoObjectID + `"`
	start := bytes.Index(raw, []byte(field))
	if start < 0 {
		return result, errors.New("demo object_id missing from manifest.json")
	}
	end := start + len(field)
	sum := digestHex(raw)
	result = demoExperiment{
		PackID: packID, Verified: true, SHA256: sum, OriginalSHA256: sum,
		Before: string(raw[start:end]), After: string(raw[start:end]),
		Diagnostic: "VerifyPack verified manifest.json SHA-256 and Ed25519 signature",
	}
	if !tamper {
		return result, nil
	}
	// The final digit immediately precedes the closing quote.
	changed, err := changeDemoByte(path, raw, end-2)
	if err != nil {
		return demoExperiment{}, err
	}
	if err := verifyDemoMismatch(dir, changed); err != nil {
		return demoExperiment{}, err
	}
	result.Verified = false
	result.SHA256 = digestHex(changed)
	result.After = string(changed[start:end])
	result.Diagnostic = "VerifyPack rejected manifest.json: SHA-256 mismatch (manifest_content_sha256)"
	return result, nil
}

func changeDemoByte(path string, raw []byte, offset int) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	raw[offset] = '2'
	_, writeErr := f.WriteAt(raw[offset:offset+1], int64(offset))
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return nil, err
	}
	changed, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(changed, raw) {
		return nil, errors.New("unexpected manifest.json contents after write")
	}
	return changed, nil
}

// ErrInvalidManifest also covers malformed JSON. Independently check the V2
// content digest, which excludes its own value, unlike the two file hashes.
func verifyDemoMismatch(dir string, raw []byte) error {
	var m evidence.EvidenceManifestV2
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	want := m.ManifestContentSHA256
	m.ManifestContentSHA256 = ""
	canonical, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if digestHex(append(canonical, '\n')) == want {
		return errors.New("demo mutation did not change the manifest content digest")
	}
	_, err = evidence.VerifyPack(dir)
	if err == nil {
		return errors.New("tampered pack was accepted")
	}
	if !errors.Is(err, evidence.ErrInvalidManifest) {
		return fmt.Errorf("unexpected demo verification error: %w", err)
	}
	return nil
}

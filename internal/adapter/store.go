package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	providersFileName      = "providers.json"
	providersSchemaVersion = 1
	maxProvidersFileBytes  = 1 << 20
	maxCustomProviders     = 128
)

type providersFile struct {
	SchemaVersion int            `json:"schema_version"`
	Providers     []ProviderSpec `json:"providers"`
}

// LoadCustomProviders reads and validates stateDir/providers.json safely (no symlinks, size-bounded).
// Returns nil, nil if the file does not exist yet.
func LoadCustomProviders(stateDir string) ([]ProviderSpec, error) {
	if stateDir == "" {
		return nil, nil
	}
	path := filepath.Join(stateDir, providersFileName)
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("stat providers config: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("providers config must be a regular non-symlink file")
	}
	if info.Size() > maxProvidersFileBytes {
		return nil, errors.New("providers config exceeds size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open providers config: %w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("providers config changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxProvidersFileBytes+1))
	if err != nil || len(raw) > maxProvidersFileBytes {
		return nil, errors.New("providers config unreadable or exceeds size limit")
	}
	var doc providersFile
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("invalid providers config JSON: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("providers config contains trailing data")
	}
	if doc.SchemaVersion != providersSchemaVersion {
		return nil, fmt.Errorf("unsupported providers config schema_version %d", doc.SchemaVersion)
	}
	if len(doc.Providers) > maxCustomProviders {
		return nil, errors.New("too many custom providers")
	}
	out := make([]ProviderSpec, 0, len(doc.Providers))
	seen := make(map[string]bool, len(doc.Providers))
	for _, s := range doc.Providers {
		s.Source = SourceCustom
		s = NormalizeProviderSpec(s)
		if err := ValidateProviderSpec(s); err != nil {
			return nil, fmt.Errorf("invalid custom provider %q: %w", s.ID, err)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("duplicate custom provider %q", s.ID)
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	return out, nil
}

// SaveCustomProviders atomically writes non-sensitive provider metadata to stateDir/providers.json (0600).
func SaveCustomProviders(stateDir string, specs []ProviderSpec) error {
	if stateDir == "" {
		return errors.New("state directory required")
	}
	if len(specs) > maxCustomProviders {
		return errors.New("too many custom providers")
	}
	clean := make([]ProviderSpec, 0, len(specs))
	for _, s := range specs {
		s.Source = SourceCustom
		s = NormalizeProviderSpec(s)
		if err := ValidateProviderSpec(s); err != nil {
			return err
		}
		clean = append(clean, s)
	}
	raw, err := json.MarshalIndent(providersFile{
		SchemaVersion: providersSchemaVersion,
		Providers:     clean,
	}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(stateDir, ".providers-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp providers file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	target := filepath.Join(stateDir, providersFileName)
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(tmpPath)
		return errors.New("refusing to overwrite symlinked providers config")
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

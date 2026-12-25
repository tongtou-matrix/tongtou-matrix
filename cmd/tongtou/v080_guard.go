package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	autonomousPrefCurrentVersion = 2
	blockedApprovalAction        = "screen_text_approval_blocked"
	manualApprovalDetail         = "screen-text auto-approval disabled (manual confirmation required)"
	legacyNotice                 = "升级至 v0.8.0 后已关闭旧授权。屏幕提示须手动确认。如需自有空壳进程有限重启，请重新开启。 " +
		"Upgraded to v0.8.0: screen-text approvals are manual only. Opt in again for bounded own-shell restart."
)

var errPrivilegedDisabled = errors.New("privileged_disabled")

func isPrivilegedDisabledEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TONGTOU_DISABLE_PRIVILEGED"))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// Decode into a zero value so a missing version cannot inherit the current version.
func decodeAutonomousStore(p string) (autonomousPrefStore, error) {
	var store autonomousPrefStore
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		store.Version = autonomousPrefCurrentVersion
	} else if err != nil {
		return store, err
	} else if err := json.Unmarshal(raw, &store); err != nil {
		return autonomousPrefStore{}, err
	} else if strings.TrimSpace(string(raw)) == "null" || store.Version > autonomousPrefCurrentVersion {
		return autonomousPrefStore{}, errors.New("invalid or unsupported autonomous preference store")
	}
	if store.Worktrees == nil {
		store.Worktrees = make(map[string]autonomousPrefEntry)
	}
	return store, nil
}

func lockAutonomousStore(p string) (func(), error) {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	unlock, err := acquireFileLock(filepath.Join(dir, "autonomous.lock"), 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("lock autonomous prefs: %w", err)
	}
	return unlock, nil
}

func writeAutonomousStore(p string, store autonomousPrefStore) error {
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(p, raw)
}

// Always re-read under autonomous.lock before migrating. A racing confirmation
// or kill-all may already have replaced the legacy file.
func readAutonomousLocked(p string) (autonomousPrefStore, error) {
	store, err := decodeAutonomousStore(p)
	if err != nil || store.Version == autonomousPrefCurrentVersion {
		return store, err
	}
	for key, ent := range store.Worktrees {
		if ent.Enabled {
			ent.Enabled = false
			ent.LegacyDowngraded = true
			ent.MigrationNotice = legacyNotice
			store.Worktrees[key] = ent
		}
	}
	store.Version = autonomousPrefCurrentVersion
	return store, writeAutonomousStore(p, store)
}

func readAutonomousPrefStore(p string) (autonomousPrefStore, error) {
	store, err := decodeAutonomousStore(p)
	if err != nil || store.Version == autonomousPrefCurrentVersion {
		return store, err
	}
	unlock, err := lockAutonomousStore(p)
	if err != nil {
		return autonomousPrefStore{}, err
	}
	defer unlock()
	return readAutonomousLocked(p)
}

func updateAutonomousPrefs(dir string, update func(*autonomousPrefStore)) (autonomousPrefStore, error) {
	p, err := autonomousPrefPath(dir)
	if err != nil {
		return autonomousPrefStore{}, err
	}
	unlock, err := lockAutonomousStore(p)
	if err != nil {
		return autonomousPrefStore{}, err
	}
	defer unlock()
	store, err := readAutonomousLocked(p)
	if err != nil {
		return autonomousPrefStore{}, err
	}
	update(&store)
	return store, writeAutonomousStore(p, store)
}

func (store autonomousPrefStore) effectiveEntry(key string) (autonomousPrefEntry, bool, bool) {
	ent, found := store.Worktrees[key]
	ent.Worktree = key
	disabled := store.PrivilegedDisabled || isPrivilegedDisabledEnv()
	if disabled || ent.LegacyDowngraded {
		ent.Enabled = false
	}
	return ent, found, disabled
}

func autonomousStoreForState(dir string) (autonomousPrefStore, error) {
	p, err := autonomousPrefPath(dir)
	if err != nil {
		return autonomousPrefStore{}, err
	}
	return readAutonomousPrefStore(p)
}

func autonomousPreference(dir, worktree string) (autonomousPrefEntry, bool, bool, error) {
	key, err := canonicalWorktreeKey(worktree)
	if err != nil {
		return autonomousPrefEntry{}, false, true, err
	}
	store, err := autonomousStoreForState(dir)
	if err != nil {
		return autonomousPrefEntry{}, false, true, err
	}
	ent, found, disabled := store.effectiveEntry(key)
	return ent, found, disabled, nil
}

// A stop invalidates temporary --autonomous grants even if another worktree
// lifts the stop between two polls. Persisted grants are checked per worktree.
func (w *trioWatchdog) restartAllowed(store autonomousPrefStore, worktree string) bool {
	key, err := canonicalWorktreeKey(worktree)
	if err != nil || w.ForceNoAutonomous {
		return false
	}
	ent, found, disabled := store.effectiveEntry(key)
	if disabled || found {
		return ent.Enabled
	}
	return w.Autonomous && w.startGeneration == store.StopGeneration
}

func (w *trioWatchdog) lockRestartPermission(worktree string) (func(), error) {
	p, err := autonomousPrefPath(w.StateDir)
	if err != nil {
		return nil, err
	}
	unlock, err := lockAutonomousStore(p)
	if err != nil {
		return nil, err
	}
	store, err := readAutonomousLocked(p)
	if err != nil || !w.restartAllowed(store, worktree) {
		unlock()
		return nil, errPrivilegedDisabled
	}
	return unlock, nil
}

// Match allowBriefWrite's exact origin and media rules without consuming the
// brief quota. A busy brief bridge must never prevent an emergency stop.
func desktopMTLSWrite(r *http.Request) bool {
	id := webIdentityFrom(r.Context())
	return id.desktop && id.session != ([32]byte{}) && id.life != nil && r.TLS != nil && len(r.TLS.PeerCertificates) > 0
}

func (a *webApp) allowAutonomousWrite(w http.ResponseWriter, r *http.Request) bool {
	if desktopMTLSWrite(r) {
		if webMedia(r) == "application/json" {
			return true
		}
		http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
		return false
	}
	if !a.exactSource(r) {
		http.Error(w, "exact loopback Host and Origin required", http.StatusForbidden)
		return false
	}
	if webMedia(r) == "application/json" {
		return true
	}
	http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
	return false
}

func (a *webApp) serveKillAll(w http.ResponseWriter, r *http.Request) {
	if !a.allowAutonomousWrite(w, r) {
		return
	}
	store, err := updateAutonomousPrefs(a.autonomousStateDir(), func(store *autonomousPrefStore) {
		store.PrivilegedDisabled = true
		store.StopGeneration++
		now := time.Now().UTC()
		for key, ent := range store.Worktrees {
			if ent.Enabled {
				ent.Enabled = false
				ent.UpdatedAt = now
				ent.AckNote = "web_ui_kill_all"
				store.Worktrees[key] = ent
			}
		}
	})
	a.controls.stop(stopTarget{global: true, reason: "kill_all_privileged"})
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]string{"error": "save_failed"})
		return
	}
	// The stop is global, even if no workspace is currently selected.
	key, _ := a.resolveAutonomousWorktree("")
	ent, _, disabled := store.effectiveEntry(key)
	jsonReply(w, buildAutonomousResponse(ent, disabled))
}

//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

// The locked file is also a one-entry write-ahead journal. Only this
// writable regular file is synced here, never a read-only directory.
const sealJournal = ".seal.lock"

var sealStageName = regexp.MustCompile("^\\.seal-[0-9]+$")

type sealPrepared struct {
	ID, Pin, Stage        string
	StageID, Anchor, Pack sealIdentity
}

func (p sealPrepared) valid() bool {
	return localPackName.MatchString(p.ID) && hexDigest.MatchString(p.Pin) && sealStageName.MatchString(p.Stage)
}

func saveSealPrepared(f *os.File, p sealPrepared) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := json.NewEncoder(f).Encode(p); err != nil {
		return err
	}
	return f.Sync()
}

func clearSealPrepared(f *os.File) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	return f.Sync()
}

func recoverEvidence(s *localState) error {
	return withSealJournal(s, false, nil)
}

func withSealJournal(s *localState, create bool, publish func(windows.Handle, windows.Handle, *os.File) error) error {
	state, err := brand.OpenStateDir(s.dir, false)
	if err != nil {
		return evidenceStep("open_state", err)
	}
	defer windows.CloseHandle(state)
	parent, err := brand.StateChild(state, "evidence", false, false)
	if err != nil {
		return evidenceStep("open_evidence_root", err)
	}
	defer windows.CloseHandle(parent)
	f, err := brand.LockStateFile(state, sealJournal, create)
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return evidenceStep("lock_publish", err)
	}
	defer f.Close()
	if err := reconcileSeal(s, state, parent, f); err != nil {
		return evidenceStep("reconcile_publish", err)
	}
	if publish == nil {
		return nil
	}
	return publish(state, parent, f)
}

func (p *sealPrepared) withStage(state, parent windows.Handle, fn func(sealMove, sealMove) error) error {
	stage, err := brand.StateChild(state, p.Stage, false, false)
	if err != nil {
		return evidenceStep("open_stage", err)
	}
	defer windows.CloseHandle(stage)
	key, err := sealFileID(stage)
	if err != nil {
		return evidenceStep("stat_stage", err)
	}
	if p.StageID != (sealIdentity{}) && p.StageID != key {
		return evidenceStep("stat_stage", errState)
	}
	p.StageID = key
	packs, err := brand.StateChild(stage, "evidence", false, false)
	if err != nil {
		return evidenceStep("open_stage_packs", err)
	}
	defer windows.CloseHandle(packs)
	anchor := sealMove{stage, parent, "trust-anchor.json", p.ID + ".anchor.json", false, p.Anchor}
	pack := sealMove{packs, parent, p.ID, p.ID, true, p.Pack}
	return fn(anchor, pack)
}

func (p sealPrepared) checkPair(anchor, pack sealMove) error {
	if err := anchor.reverse().apply(false); err != nil {
		return evidenceStep("check_anchor", err)
	}
	if err := pack.reverse().apply(false); err != nil {
		return evidenceStep("check_pack", err)
	}
	raw, err := brand.ReadStateFile(anchor.to, anchor.target, 64<<10)
	if err != nil {
		return evidenceStep("read_anchor", err)
	}
	if digestHex(raw) != p.Pin {
		return evidenceStep("check_pin", errState)
	}
	return nil
}

// Replay only the original NT objects. A conflicting name, malformed intent
// or unreadable audit chain is never grounds for deleting an existing pack.
func reconcileSeal(s *localState, state, parent windows.Handle, f *os.File) error {
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) == 0 {
		return err
	}
	var p sealPrepared
	if len(raw) > 4096 || !decodePayload(raw, &p) || !p.valid() || p.StageID == (sealIdentity{}) ||
		p.Anchor == (sealIdentity{}) || p.Pack == (sealIdentity{}) {
		return errState
	}
	pin, err := verifiedPin(s, p.ID)
	switch {
	case err == nil:
		if pin != p.Pin {
			return errState
		}
		anchor := sealMove{to: parent, target: p.ID + ".anchor.json", key: p.Anchor}
		pack := sealMove{to: parent, target: p.ID, dir: true, key: p.Pack}
		if err := p.checkPair(anchor, pack); err != nil {
			return err
		}
	case errors.Is(err, errEvidenceInput):
		if err := p.withStage(state, parent, undoPrepared); err != nil {
			// A prior recovery can stop during or just after stage removal.
			// Resume cleanup only if neither destination is present.
			if !errors.Is(err, os.ErrNotExist) || !p.destinationsAbsent(parent) {
				return err
			}
		}
	default:
		return err
	}
	if err := cleanRecoveredStage(s, state, p); err != nil {
		return err
	}
	return clearSealPrepared(f)
}

func (p sealPrepared) destinationsAbsent(parent windows.Handle) bool {
	anchor := sealMove{from: parent, source: p.ID + ".anchor.json", key: p.Anchor}
	pack := sealMove{from: parent, source: p.ID, dir: true, key: p.Pack}
	return errors.Is(anchor.apply(false), os.ErrNotExist) && errors.Is(pack.apply(false), os.ErrNotExist)
}

func undoPrepared(anchor, pack sealMove) error {
	for _, m := range []sealMove{pack, anchor} {
		// A crash may have preceded either move or interrupted rollback.
		if err := m.apply(false); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := m.reverse().apply(true); err != nil {
			return err
		}
	}
	return nil
}

func cleanRecoveredStage(s *localState, state windows.Handle, p sealPrepared) error {
	stage, err := brand.StateChild(state, p.Stage, false, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	key, err := sealFileID(stage)
	windows.CloseHandle(stage)
	if err != nil {
		return err
	}
	if key != p.StageID {
		return errState
	}
	return os.RemoveAll(filepath.Join(s.dir, p.Stage))
}

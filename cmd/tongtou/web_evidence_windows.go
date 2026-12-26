//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func openEvidenceInput(path, forbidden string, directory bool) (*os.File, error) {
	f, err := brand.OpenLocalInput(path, forbidden, directory)
	if err != nil {
		return nil, errEvidenceInput
	}
	return f, nil
}

func readEvidenceInput(path, forbidden string, maxBytes int) ([]byte, error) {
	f, err := openEvidenceInput(path, forbidden, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var before, after windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &before) != nil || before.NumberOfLinks != 1 {
		return nil, errEvidenceInput
	}
	if before.FileSizeHigh != 0 || int64(before.FileSizeLow) > int64(maxBytes) {
		return nil, errUploadSize
	}
	b, err := readUpload(f, maxBytes)
	if err != nil {
		return nil, err
	}
	if windows.GetFileInformationByHandle(h, &after) != nil || after.NumberOfLinks != 1 ||
		after.FileSizeHigh != 0 || after.FileSizeLow != before.FileSizeLow || int64(len(b)) != int64(before.FileSizeLow) ||
		after.LastWriteTime != before.LastWriteTime {
		return nil, errEvidenceInput
	}
	return b, nil
}

// Do not replay an audit append or an entire partially completed publication.
// Only retry one operation known to have failed before changing the namespace.
func retrySealMove(op func() error) error {
	for attempt := 0; ; attempt++ {
		err := op()
		if attempt == 3 || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION)) {
			return err
		}
		time.Sleep((10 * time.Millisecond) << attempt)
	}
}

type sealIdentity struct {
	Volume, High, Low uint32
}

func sealFileID(h windows.Handle) (sealIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return sealIdentity{}, err
	}
	return sealIdentity{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}, nil
}

// A move always resolves a single leaf against a verified parent. The NT
// handle requests DELETE and FILE_WRITE_THROUGH, never replacement. Close
// it before verification so ordinary readers need not share DELETE access.
func sealLeaf(parent windows.Handle, name string, directory bool, fn func(windows.Handle) error) error {
	return retrySealMove(func() error {
		h, err := brand.OpenStateForMove(parent, name, directory)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		return fn(h)
	})
}

type sealMove struct {
	from, to       windows.Handle
	source, target string
	dir            bool
	key            sealIdentity
}

func (m *sealMove) identify() error {
	return sealLeaf(m.from, m.source, m.dir, func(h windows.Handle) error {
		var err error
		m.key, err = sealFileID(h)
		return err
	})
}

func (m sealMove) reverse() sealMove {
	return sealMove{m.to, m.from, m.target, m.source, m.dir, m.key}
}

func (m sealMove) apply(move bool) error {
	return sealLeaf(m.from, m.source, m.dir, func(h windows.Handle) error {
		key, err := sealFileID(h)
		if err != nil {
			return err
		}
		if key != m.key {
			return errState
		}
		if !move {
			return nil
		}
		return brand.RenameState(h, m.to, m.target, false)
	})
}

func commitEvidence(s *localState, sealed packResult, id string) error {
	return withSealJournal(s, true, func(state, parent windows.Handle, journal *os.File) error {
		dir := filepath.Join(s.dir, "evidence", id)
		if err := retrySealMove(func() error { return checkEvidenceTarget(dir) }); err != nil {
			return evidenceStep("stat_target", err)
		}
		prep := sealPrepared{ID: id, Pin: sealed.AnchorSHA256, Stage: filepath.Base(filepath.Dir(sealed.Anchor))}
		if !prep.valid() || sealed.Anchor != filepath.Join(s.dir, prep.Stage, "trust-anchor.json") ||
			sealed.Dir != filepath.Join(s.dir, prep.Stage, "evidence", id) {
			return evidenceStep("open_stage", errState)
		}
		return prep.withStage(state, parent, func(anchor, pack sealMove) error {
			if err := anchor.identify(); err != nil {
				return evidenceStep("open_anchor", err)
			}
			if err := pack.identify(); err != nil {
				return evidenceStep("open_pack", err)
			}
			prep.Anchor, prep.Pack = anchor.key, pack.key
			if err := saveSealPrepared(journal, prep); err != nil {
				return errors.Join(evidenceStep("prepare_publish", err), clearSealPrepared(journal))
			}
			err := publishSealPair(s, prep, anchor, pack)
			if !errors.Is(err, errSealPending) {
				// A synced audit event commits the pair. Failure to clear its intent
				// is recoverable and must not turn a successful commit into a retry.
				if clearErr := clearSealPrepared(journal); clearErr != nil {
					logEvidenceFailure(evidenceStep("clear_prepared", clearErr))
					if err != nil {
						return errors.Join(err, errSealPending, clearErr)
					}
				}
			}
			return err
		})
	})
}

func publishSealPair(s *localState, p sealPrepared, anchor, pack sealMove) error {
	if err := anchor.apply(true); err != nil {
		return publishStep("publish_anchor", err)
	}
	err := publishStep("publish_dir", pack.apply(true))
	moved := err == nil
	if moved {
		if err = p.checkPair(anchor, pack); err == nil {
			err = recordEvidence(s, p.ID, p.Pin)
		}
	}
	if err == nil {
		return nil
	}
	var undo error
	if moved {
		undo = pack.reverse().apply(true)
	}
	undo = errors.Join(undo, anchor.reverse().apply(true))
	if undo != nil {
		return errors.Join(err, errSealPending, undo)
	}
	return err
}

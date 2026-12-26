//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Walk every component relative to a held descriptor. A worktree may be
// mutable, so checking the resolved path and reopening it would not suffice.
func openEvidenceInput(path, forbidden string, directory bool) (*os.File, error) {
	var blocked os.FileInfo
	if forbidden != "" {
		var err error
		blocked, err = os.Stat(forbidden)
		if err != nil {
			return nil, err
		}
	}
	at, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		dir := directory || i < len(parts)-1
		if dir {
			flags |= unix.O_DIRECTORY
		}
		var before unix.Stat_t
		if !dir && (unix.Fstatat(int(at.Fd()), part, &before, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			before.Mode&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1) {
			at.Close()
			return nil, errEvidenceInput
		}
		fd, err := unix.Openat(int(at.Fd()), part, flags, 0)
		at.Close()
		if err != nil {
			return nil, err
		}
		// ReadDir may need the complete name for a directory entry stat.
		at = os.NewFile(uintptr(fd), path)
		var opened unix.Stat_t
		if !dir && (unix.Fstat(fd, &opened) != nil || before.Dev != opened.Dev || before.Ino != opened.Ino) {
			at.Close()
			return nil, errEvidenceInput
		}
		info, err := at.Stat()
		if err != nil || blocked != nil && os.SameFile(info, blocked) {
			at.Close()
			return nil, errEvidenceInput
		}
	}
	return at, nil
}

// The byte limit also applies if a file grows after the first size check.
func readEvidenceInput(path, forbidden string, maxBytes int) ([]byte, error) {
	f, err := openEvidenceInput(path, forbidden, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var before, after unix.Stat_t
	if unix.Fstat(int(f.Fd()), &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFREG ||
		before.Nlink != 1 || before.Size < 0 {
		return nil, errEvidenceInput
	}
	if before.Size > int64(maxBytes) {
		return nil, errUploadSize
	}
	data, err := readUpload(f, maxBytes)
	if err != nil {
		return nil, err
	}
	if unix.Fstat(int(f.Fd()), &after) != nil || after.Size != before.Size ||
		int64(len(data)) != before.Size || after.Nlink != 1 || after.Mtim != before.Mtim {
		return nil, errEvidenceInput
	}
	return data, nil
}

func commitEvidence(s *localState, sealed packResult, id string) error {
	root := filepath.Join(s.dir, "evidence")
	parent, err := openPrivateDirectory(root, false)
	if err != nil {
		return evidenceStep("open_evidence_root", err)
	}
	defer parent.Close()
	if err := checkEvidenceTarget(filepath.Join(root, id)); err != nil {
		return evidenceStep("stat_target", err)
	}

	stage, err := openPrivateDirectory(filepath.Dir(sealed.Anchor), false)
	if err != nil {
		return evidenceStep("open_stage", err)
	}
	defer stage.Close()
	packs, err := openPrivateDirectory(filepath.Dir(sealed.Dir), false)
	if err != nil {
		return evidenceStep("open_stage_packs", err)
	}
	defer packs.Close()

	dst, src := int(parent.Fd()), int(packs.Fd())
	anchor := id + ".anchor.json"
	if err := unix.Linkat(int(stage.Fd()), filepath.Base(sealed.Anchor), dst, anchor, 0); err != nil {
		return publishStep("publish_anchor", err)
	}
	removeAnchor := func() error { return unix.Unlinkat(dst, anchor, 0) }
	if err := unix.Unlinkat(int(stage.Fd()), filepath.Base(sealed.Anchor), 0); err != nil {
		return errors.Join(evidenceStep("unlink_stage_anchor", err), removeAnchor())
	}
	name := filepath.Base(sealed.Dir)
	if err := moveEvidenceDir(src, name, dst, id); err != nil {
		return errors.Join(publishStep("publish_dir", err), removeAnchor(), parent.Sync())
	}
	if err = evidenceStep("sync_root", parent.Sync()); err == nil {
		err = recordEvidence(s, id, sealed.AnchorSHA256)
	}
	if err != nil {
		return errors.Join(err, moveEvidenceDir(dst, id, src, name), removeAnchor(), parent.Sync())
	}
	return nil
}

func recoverEvidence(*localState) error { return nil }

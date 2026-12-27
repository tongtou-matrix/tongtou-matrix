package main

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const cliPromptLeaf = "prompt.txt"

// A handoff lends its pinned lossless root. A prompt itself is never shared,
// even by parallel dispatches of identical bytes.
type cliAttachment struct {
	root, dir    *os.Root
	folder, file *os.File
	owned        bool
	name         string
	size         int64
	sum          [sha256.Size]byte
}

func stageCLIFile(spec seatExecSpec, prompt string) (string, func() error, error) {
	a := &cliAttachment{
		root: spec.losslessRoot, owned: spec.losslessRoot == nil,
		name: "cli-" + rand.Text(), size: int64(len(prompt)), sum: sha256.Sum256([]byte(prompt)),
	}
	if err := a.prepare(spec.stateDir, prompt); err != nil {
		return "", nil, errors.Join(evidenceGapErr("private CLI attachment unavailable"), a.remove())
	}
	finish := sync.OnceValue(func() error {
		return errors.Join(a.verify(), a.remove())
	})
	return filepath.Join(a.dir.Name(), cliPromptLeaf), finish, nil
}

func (a *cliAttachment) prepare(stateDir, prompt string) error {
	if stateDir != "" && (!filepath.IsAbs(stateDir) || filepath.Clean(stateDir) != stateDir ||
		strings.ContainsAny(stateDir, "\x00\r\n")) {
		return errEvidenceGap
	}
	var err error
	if a.owned {
		a.root, err = openLosslessRoot(stateDir)
		if err != nil {
			return err
		}
	}
	if strings.ContainsAny(a.root.Name(), "\x00\r\n") ||
		(stateDir != "" && a.root.Name() != filepath.Join(stateDir, "lossless")) ||
		verifyLosslessRoot(a.root) != nil {
		return errEvidenceGap
	}
	a.folder, err = createCLIEntry(a.root, a.name, true)
	if err != nil || !ownerOnlyCLIEntry(a.folder, true) {
		return errEvidenceGap
	}
	a.dir, err = a.root.OpenRoot(a.name)
	if err != nil || matchLosslessRoot(a.dir, a.folder) != nil {
		return errEvidenceGap
	}
	a.file, err = createCLIEntry(a.dir, cliPromptLeaf, false)
	if err != nil || !ownerOnlyCLIEntry(a.file, false) {
		return errEvidenceGap
	}
	if n, err := a.file.WriteString(prompt); err != nil || n != len(prompt) || a.file.Sync() != nil {
		return errEvidenceGap
	}
	return a.verify()
}

// Reopen the exact path visible to the child without following links. Check
// identity against the retained handles and hash every byte, including CRLF.
func (a *cliAttachment) verify() error {
	bad := evidenceGapErr("private CLI attachment changed")
	if verifyLosslessRoot(a.root) != nil || matchLosslessRoot(a.dir, a.folder) != nil ||
		!ownerOnlyCLIEntry(a.folder, true) || !ownerOnlyCLIEntry(a.file, false) {
		return bad
	}
	f, err := openEvidenceInput(filepath.Join(a.dir.Name(), cliPromptLeaf), "", false)
	if err != nil {
		return bad
	}
	defer f.Close()
	original, err := a.file.Stat()
	read, rerr := f.Stat()
	if err != nil || rerr != nil || !os.SameFile(original, read) || !read.Mode().IsRegular() || read.Size() != a.size {
		return bad
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, a.size+1))
	if err != nil || n != a.size || [sha256.Size]byte(hash.Sum(nil)) != a.sum {
		return bad
	}
	return nil
}

func (a *cliAttachment) remove() error {
	var err error
	if a.file != nil {
		// Even if the name was replaced, erase the original via its open handle.
		err = errors.Join(a.file.Truncate(0), removeCLIEntry(a.dir, cliPromptLeaf, a.file))
	}
	if a.dir != nil {
		err = errors.Join(err, a.dir.Close())
	}
	if a.folder != nil {
		err = errors.Join(err, removeCLIEntry(a.root, a.name, a.folder))
	}
	if a.owned && a.root != nil {
		err = errors.Join(err, a.root.Close())
	}
	if err != nil {
		return evidenceGapErr("private CLI attachment cleanup failed")
	}
	return nil
}

func removeCLIEntry(parent *os.Root, name string, f *os.File) error {
	held, err := f.Stat()
	named, nerr := parent.Lstat(name)
	cerr := f.Close()
	if err != nil || nerr != nil || !os.SameFile(named, held) {
		return errEvidenceGap
	}
	return errors.Join(cerr, parent.Remove(name))
}

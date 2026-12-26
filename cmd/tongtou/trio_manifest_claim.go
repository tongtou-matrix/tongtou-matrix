package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Serialize compare-and-restore with every publisher of the same manifest.
// The lock is released before interacting with a seat or attaching a client.
type manifestClaim struct {
	dir, session, path string
	old, written       []byte
	existed            bool
}

func (c manifestClaim) undo() error {
	if c.path == "" {
		return nil
	}
	unlock, err := acquireTrioSendLock(c.dir, c.session, "manifest")
	if err != nil {
		return err
	}
	defer unlock()
	return c.undoLocked()
}

func (c manifestClaim) undoLocked() error {
	if err := c.verifyOwner(); err != nil {
		return err
	}
	if !c.existed {
		return os.Remove(c.path)
	}
	return writeAtomicFile(c.path, c.old)
}

func (c manifestClaim) verifyOwner() error {
	info, err := os.Lstat(c.path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("manifest %s is not a regular file", c.path)
	}
	cur, err := os.ReadFile(c.path)
	if err != nil {
		return err
	}
	if !bytes.Equal(cur, c.written) {
		return fmt.Errorf("refuse rollback of %s: ownership changed", c.path)
	}
	return nil
}

func publishTrioManifestClaim(dir string, plan trioPlan, targets map[string]string) (manifestClaim, error) {
	if !validTrioSessionRe.MatchString(plan.Session) {
		return manifestClaim{}, errors.New("invalid trio session ID")
	}
	root, err := resolveStateDir(dir)
	if err != nil {
		return manifestClaim{}, err
	}
	unlock, err := acquireTrioSendLock(root, plan.Session, "manifest")
	if err != nil {
		return manifestClaim{}, err
	}
	defer unlock()
	c := manifestClaim{dir: root, session: plan.Session, path: filepath.Join(root, "trio", plan.Session+".json")}
	if info, statErr := os.Lstat(c.path); statErr == nil {
		if !info.Mode().IsRegular() {
			return manifestClaim{}, fmt.Errorf("manifest %s is not a regular file", c.path)
		}
		c.existed = true
		if c.old, err = os.ReadFile(c.path); err != nil {
			return manifestClaim{}, err
		}
	} else if !os.IsNotExist(statErr) {
		return manifestClaim{}, statErr
	}
	// Compute ownership from what we intended to publish, never a later read.
	c.written, err = encodeTrioManifest(plan, targets)
	if err != nil {
		return manifestClaim{}, err
	}
	// writeAtomicFile commits only on a successful final rename.
	if err := writeAtomicFile(c.path, c.written); err != nil {
		return manifestClaim{}, err
	}
	if err := c.verifyOwner(); err != nil {
		return manifestClaim{}, errors.Join(err, c.undoLocked())
	}
	return c, nil
}

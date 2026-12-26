package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const maxLosslessSpillBytes = maxLosslessTransportBytes

var spillNameRe = regexp.MustCompile(`^spill-[0-9a-f]{64}\.bin$`)

type spilledBytes struct {
	RelPath        string
	OriginalBytes  int
	OriginalSHA256 string
}

func stageOversizeText(stateDir, text string, limit int) (string, spilledBytes, error) {
	if len(text) <= limit {
		return text, spilledBytes{}, nil
	}
	if len(text) > maxLosslessSpillBytes {
		return "", spilledBytes{}, evidenceGapErr("lossless payload exceeds transport cap")
	}
	spilled, err := spillLosslessBytes(stateDir, []byte(text))
	if err != nil {
		return "", spilledBytes{}, err
	}
	ref := fmt.Sprintf("[LOSSLESS rel=%s bytes=%d sha256=%s]", spilled.RelPath, spilled.OriginalBytes, spilled.OriginalSHA256)
	return ref, spilled, nil
}

func spillLosslessBytes(stateDir string, raw []byte) (spilledBytes, error) {
	root, err := openLosslessRoot(stateDir)
	if err != nil {
		return spilledBytes{}, err
	}
	defer root.Close()
	spill, err := spillIntoRoot(root, raw)
	if err != nil {
		return spilledBytes{}, err
	}
	if err := verifyLosslessRoot(root); err != nil {
		return spilledBytes{}, err
	}
	return spill, nil
}

func spillIntoRoot(root *os.Root, raw []byte) (spilledBytes, error) {
	if root == nil || len(raw) == 0 || len(raw) > maxLosslessSpillBytes {
		return spilledBytes{}, evidenceGapErr("lossless spill rejected by size cap")
	}
	sum := digestHex(raw)
	name := "spill-" + sum + ".bin"
	if !spillNameRe.MatchString(name) {
		return spilledBytes{}, evidenceGapErr("lossless spill name rejected")
	}
	if existing, rerr := readSpillFile(root, name); rerr == nil {
		if digestHex(existing) != sum || !bytes.Equal(existing, raw) {
			return spilledBytes{}, evidenceGapErr("lossless spill checksum mismatch")
		}
		return spilledBytes{RelPath: path.Join("lossless", name), OriginalBytes: len(raw), OriginalSHA256: sum}, nil
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return spilledBytes{}, rerr
	}
	tmp := ".tmp-" + name + "-" + strings.ToLower(rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return spilledBytes{}, err
	}
	_, werr := f.Write(raw)
	err = errors.Join(werr, f.Sync(), f.Close())
	if err != nil {
		_ = root.Remove(tmp)
		return spilledBytes{}, err
	}
	published, err := publishSpillExclusive(root, tmp, name, raw, sum)
	if err != nil {
		_ = root.Remove(tmp)
		return spilledBytes{}, err
	}
	return published, nil
}

func publishSpillExclusive(root *os.Root, tmp, name string, raw []byte, sum string) (spilledBytes, error) {
	err := root.Link(tmp, name)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return spilledBytes{}, err
	}
	if err != nil {
		existing, rerr := readSpillFile(root, name)
		if rerr != nil || digestHex(existing) != sum || !bytes.Equal(existing, raw) {
			return spilledBytes{}, evidenceGapErr("lossless spill checksum mismatch")
		}
	}
	if rerr := root.Remove(tmp); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return spilledBytes{}, rerr
	}
	got, err := readSpillFile(root, name)
	if err != nil || digestHex(got) != sum || !bytes.Equal(got, raw) {
		return spilledBytes{}, evidenceGapErr("lossless spill checksum mismatch")
	}
	return spilledBytes{RelPath: path.Join("lossless", name), OriginalBytes: len(raw), OriginalSHA256: sum}, nil
}

func readSpilledBytes(stateDir, rel, expectSHA string) ([]byte, error) {
	name, err := spillBaseName(rel)
	if err != nil || !isLowerHex64(expectSHA) {
		return nil, evidenceGapErr("lossless spill path rejected")
	}
	if !strings.HasSuffix(name, expectSHA+".bin") {
		return nil, evidenceGapErr("lossless spill tampered")
	}
	root, err := openLosslessRoot(stateDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := readSpillFile(root, name)
	if err != nil {
		return nil, evidenceGapErr("lossless spill unreadable")
	}
	if len(raw) > maxLosslessSpillBytes || digestHex(raw) != expectSHA {
		return nil, evidenceGapErr("lossless spill tampered")
	}
	if err := verifyLosslessRoot(root); err != nil {
		return nil, err
	}
	return raw, nil
}

func openLosslessRoot(stateDir string) (*os.Root, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, evidenceGapErr("state dir missing for lossless spill")
	}
	dir := filepath.Join(stateDir, "lossless")
	checked, err := openPrivateDirectory(dir, true)
	if err != nil {
		return nil, evidenceGapErr("private lossless directory unavailable")
	}
	defer checked.Close()
	// Keep the validated handle live until the confined root is bound to it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, evidenceGapErr("lossless root unavailable")
	}
	if err := matchLosslessRoot(root, checked); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func matchLosslessRoot(root *os.Root, checked *os.File) error {
	original, oerr := checked.Stat()
	pinned, perr := root.Stat(".")
	named, nerr := os.Lstat(root.Name())
	if oerr != nil || perr != nil || nerr != nil || !named.IsDir() ||
		!os.SameFile(original, pinned) || !os.SameFile(pinned, named) {
		return evidenceGapErr("lossless root identity changed")
	}
	if runtime.GOOS != "windows" && pinned.Mode().Perm() != 0700 {
		return evidenceGapErr("lossless spill root permissions")
	}
	return nil
}

// Verify the binding again without creating missing directories. All writes
// still go through the original root, even if a rename follows this check.
func verifyLosslessRoot(root *os.Root) error {
	if root == nil {
		return evidenceGapErr("missing lossless root")
	}
	checked, err := openPrivateDirectory(root.Name(), false)
	if err != nil {
		return evidenceGapErr("lossless root no longer private or present")
	}
	defer checked.Close()
	return matchLosslessRoot(root, checked)
}

func spillBaseName(rel string) (string, error) {
	rel = filepath.ToSlash(rel)
	if strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return "", evidenceGapErr("lossless spill path rejected")
	}
	name := filepath.Base(rel)
	if strings.HasPrefix(rel, "lossless/") {
		if rel != "lossless/"+name {
			return "", evidenceGapErr("lossless spill path rejected")
		}
	} else if rel != name {
		return "", evidenceGapErr("lossless spill path rejected")
	}
	if !spillNameRe.MatchString(name) {
		return "", evidenceGapErr("lossless spill path rejected")
	}
	return name, nil
}

func readSpillFile(root *os.Root, name string) ([]byte, error) {
	linfo, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, evidenceGapErr("lossless spill is not a bounded regular file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !os.SameFile(linfo, finfo) || !finfo.Mode().IsRegular() {
		return nil, evidenceGapErr("lossless spill is not a bounded regular file")
	}
	if runtime.GOOS != "windows" && finfo.Mode()&0o077 != 0 {
		return nil, evidenceGapErr("lossless spill is not a bounded regular file")
	}
	if finfo.Size() > maxLosslessSpillBytes {
		return nil, evidenceGapErr("lossless spill is not a bounded regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLosslessSpillBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxLosslessSpillBytes {
		return nil, evidenceGapErr("lossless spill exceeds cap")
	}
	return raw, nil
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

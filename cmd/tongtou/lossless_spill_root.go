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
	return spillIntoRoot(root, raw)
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
	return raw, nil
}

func openLosslessRoot(stateDir string) (*os.Root, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, evidenceGapErr("state dir missing for lossless spill")
	}
	dir := filepath.Join(stateDir, "lossless")
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	linfo, lerr := os.Lstat(dir)
	rinfo, rerr := root.Stat(".")
	if lerr != nil || rerr != nil || !os.SameFile(linfo, rinfo) || !rinfo.IsDir() || linfo.Mode()&os.ModeSymlink != 0 {
		root.Close()
		return nil, evidenceGapErr("lossless spill root changed during open")
	}
	if runtime.GOOS != "windows" && rinfo.Mode()&0o077 != 0 {
		root.Close()
		return nil, evidenceGapErr("lossless spill root permissions")
	}
	return root, nil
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

package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

const (
	minBusChunkBytes    = 4 << 10
	maxBusChunkBytes    = 64 << 10
	maxBusChunks        = 64
	maxBusChunkMetadata = 8 << 10 // serialized JSON including all framing and escapes
	maxBusBlobFiles     = 4096
	maxBusBlobBytes     = 64 << 20
	busBlobTempLifetime = time.Hour
)

func busChunkWireLimit(dataBytes int) int {
	return base64.StdEncoding.EncodedLen(dataBytes) + maxBusChunkMetadata
}

var errCorruptBusChunk = errors.New("invalid bus chunk JSON or size")

// Both reconstruction and collection check the opened file against its
// directory entry before reading anything. Collection never deletes on I/O error.
func readBusChunk(root *os.Root, name string, before os.FileInfo) (busBlobChunk, error) {
	var ch busBlobChunk
	if !before.Mode().IsRegular() {
		return ch, os.ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return ch, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) {
		return ch, os.ErrInvalid
	}
	limit := busChunkWireLimit(maxBusChunkBytes)
	if st.Size() > int64(limit) {
		return ch, errCorruptBusChunk
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return ch, err
	}
	if len(raw) > limit || json.Unmarshal(raw, &ch) != nil || len(ch.Data) > maxBusChunkBytes || len(raw) > busChunkWireLimit(len(ch.Data)) {
		return ch, errCorruptBusChunk
	}
	return ch, nil
}

func staleBusBlob(root *os.Root, name string, info os.FileInfo, now time.Time) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	if strings.HasPrefix(name, ".tmp-") {
		if now.Sub(info.ModTime()) < busBlobTempLifetime {
			return false
		}
		f, err := root.Open(name)
		if err != nil {
			return false
		}
		defer f.Close()
		st, err := f.Stat()
		return err == nil && os.SameFile(st, info) && now.Sub(st.ModTime()) >= busBlobTempLifetime
	}
	if !validBlobRefRe.MatchString(name) {
		return false
	}
	ch, err := readBusChunk(root, name, info)
	if err != nil {
		return errors.Is(err, errCorruptBusChunk)
	}
	// Keep legacy unsigned chunks (ExpiresAtUnix <= 0) untouched on GC so upgrades
	// never destroy historical attachments; they remain fail-closed on read.
	return (ch.ExpiresAtUnix > 0 && now.Unix() > ch.ExpiresAtUnix) ||
		ch.ChunkSHA256 != digestHex(ch.Data) || (ch.MetaSHA256 != "" && (ch.metadataDigest() != ch.MetaSHA256 || name != ch.reference()))
}

func removeSameBlob(root *os.Root, name string, before os.FileInfo) bool {
	st, err := root.Lstat(name)
	return err == nil && st.Mode().IsRegular() && os.SameFile(st, before) && root.Remove(name) == nil
}

type busBlobUsage struct {
	removed, files int
	bytes          int64
}

// Called with the writer lock. Count even unknown regular files against
// quota, but collect only owned names. Use bounded batches for large directories.
func collectBusBlobs(root *os.Root, now time.Time) (busBlobUsage, error) {
	var usage busBlobUsage
	dir, err := root.Open(".")
	if err != nil {
		return usage, err
	}
	defer dir.Close()
	// Deleting while iterating a directory can skip live files on some
	// filesystems and undercount their bytes. Defer bounded removals to EOF.
	stale := make(map[string]os.FileInfo)
	for {
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			break
		}
		if err != nil {
			return usage, err
		}
		for _, entry := range entries {
			name := entry.Name()
			st, err := root.Lstat(name)
			if err != nil {
				return usage, err
			}
			if len(stale) < maxBusBlobFiles && staleBusBlob(root, name, st, now) {
				stale[name] = st
				continue
			}
			usage.files++
			if st.Mode().IsRegular() && usage.bytes <= maxBusBlobBytes {
				usage.bytes += min(st.Size(), int64(maxBusBlobBytes)+1)
			}
		}
	}
	for name, info := range stale {
		if !removeSameBlob(root, name, info) {
			return usage, os.ErrInvalid
		}
		usage.removed++
	}
	return usage, nil
}

func gcExpiredBusBlobs(stateDir string, now time.Time) int {
	path, root, err := openBusBlobsRoot(stateDir)
	if err != nil {
		return 0
	}
	defer root.Close()
	unlock, err := acquireFileLock(path+".lock", 0)
	if err != nil {
		return 0
	}
	defer unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	usage, _ := collectBusBlobs(root, now)
	return usage.removed
}

func persistBusChunks(stateDir string, now time.Time, batch []encodedBusChunk) ([]string, error) {
	path, root, err := openBusBlobsRoot(stateDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// One cross-process lock covers GC, actual serialized quota and publication.
	unlock, err := acquireFileLock(path+".lock", 0)
	if err != nil {
		return nil, err
	}
	defer unlock()
	usage, err := collectBusBlobs(root, now)
	if err != nil {
		return nil, evidenceGapErr("cannot account for bus-blobs directory")
	}
	for _, chunk := range batch {
		usage.bytes += int64(len(chunk.raw))
	}
	if usage.files+len(batch) > maxBusBlobFiles || usage.bytes > maxBusBlobBytes {
		return nil, evidenceGapErr("bus-blobs file count or byte quota exceeded")
	}
	refs := make([]string, 0, len(batch))
	published := make([]os.FileInfo, 0, len(batch))
	for _, chunk := range batch {
		st, err := publishBusChunk(root, chunk)
		if err != nil {
			for i, ref := range refs {
				removeSameBlob(root, ref, published[i])
			}
			return nil, evidenceGapErr("failed atomic write of bus-blob chunk")
		}
		refs = append(refs, chunk.name)
		published = append(published, st)
	}
	return refs, nil
}

func publishBusChunk(root *os.Root, chunk encodedBusChunk) (os.FileInfo, error) {
	if _, err := root.Lstat(chunk.name); !errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrExist
	}
	tmp := ".tmp-" + chunk.name + "-" + strings.ToLower(rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	_, writeErr := f.Write(chunk.raw)
	st, statErr := f.Stat()
	err = errors.Join(writeErr, statErr, f.Sync(), f.Close())
	if err == nil {
		err = root.Rename(tmp, chunk.name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return st, err
}

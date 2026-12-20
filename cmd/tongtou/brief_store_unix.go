//go:build unix

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// A 256 KiB brief can expand by a factor of six in JSON.
const maxBriefReceiptBytes = 2 << 20

var errBriefStoreUnsafe = errors.New("unsafe brief store path or file")

type briefStore struct {
	dir int
	mu  sync.Mutex
}

// Every directory is opened relative to the preceding descriptor. The
// workspace must remain on the state root's filesystem.
func openBriefStore(root, workspaceID string, create bool) (*briefStore, error) {
	if !validBriefStoreID(workspaceID) || !filepath.IsAbs(root) ||
		filepath.Clean(root) != root || root == "/" {
		return nil, errBriefStoreUnsafe
	}
	dir, err := unix.Open("/", briefDirFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(dir) }()
	parts := strings.Split(strings.TrimPrefix(root, "/"), "/")
	for i, part := range parts {
		next, _, err := openBriefDir(dir, part, create, i == len(parts)-1)
		if err != nil {
			return nil, err
		}
		_ = unix.Close(dir)
		dir = next
	}
	var rootInfo unix.Stat_t
	if err := unix.Fstat(dir, &rootInfo); err != nil {
		return nil, err
	}
	workspace, workspaceInfo, err := openBriefDir(dir, workspaceID, create, true)
	if err != nil {
		return nil, err
	}
	if workspaceInfo.Dev != rootInfo.Dev {
		_ = unix.Close(workspace)
		return nil, errBriefStoreUnsafe
	}
	return &briefStore{dir: workspace}, nil
}

const briefDirFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_DIRECTORY

func openBriefDir(parent int, name string, create, managed bool) (int, unix.Stat_t, error) {
	var info unix.Stat_t
	fd, err := unix.Openat(parent, name, briefDirFlags, 0)
	if errors.Is(err, fs.ErrNotExist) && create {
		err = unix.Mkdirat(parent, name, 0o700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return -1, info, err
		}
		fd, err = unix.Openat(parent, name, briefDirFlags, 0)
		if err == nil {
			if syncErr := unix.Fsync(parent); syncErr != nil {
				_ = unix.Close(fd)
				return -1, info, syncErr
			}
		}
	}
	if err != nil {
		return -1, info, err
	}
	err = unix.Fstat(fd, &info)
	if err == nil && (info.Mode&unix.S_IFMT != unix.S_IFDIR ||
		managed && info.Mode&0o7777 != 0o700) {
		err = errBriefStoreUnsafe
	}
	if err != nil {
		_ = unix.Close(fd)
		return -1, info, err
	}
	return fd, info, nil
}

func (s *briefStore) close() {
	_ = unix.Close(s.dir)
}

// Keep the same dirfd locked from durable intent through the last transition.
// Recovery probes without waiting so a live dispatcher can never be mistaken
// for an interrupted one. The mutex also serializes users of the same fd.
func (s *briefStore) lock(nonblocking bool) error {
	mode := unix.LOCK_EX
	if nonblocking {
		mode |= unix.LOCK_NB
		if !s.mu.TryLock() {
			return unix.EWOULDBLOCK
		}
	} else {
		s.mu.Lock()
	}
	for {
		err := unix.Flock(s.dir, mode)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			s.mu.Unlock()
		}
		return err
	}
}

func (s *briefStore) tryLock() (bool, error) {
	err := s.lock(true)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return err == nil, err
}

func (s *briefStore) unlock() {
	_ = unix.Flock(s.dir, unix.LOCK_UN)
	s.mu.Unlock()
}

func (s *briefStore) write(id string, data []byte) error {
	if err := s.lock(false); err != nil {
		return err
	}
	defer s.unlock()
	return s.writeLocked(id, data)
}

func (s *briefStore) writeLocked(id string, data []byte) error {
	if !validBriefStoreID(id) || len(data) > maxBriefReceiptBytes {
		return errBriefStoreUnsafe
	}
	if err := s.cleanTemps(); err != nil {
		return err
	}
	name := id + ".json"
	var existing unix.Stat_t
	err := unix.Fstatat(s.dir, name, &existing, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil {
		return fs.ErrExist
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.publish(name, data)
}

func (s *briefStore) replace(id string, data []byte) error {
	if err := s.lock(false); err != nil {
		return err
	}
	defer s.unlock()
	return s.replaceLocked(id, data)
}

// Transitions may replace only an existing regular single-link receipt.
func (s *briefStore) replaceLocked(id string, data []byte) error {
	if !validBriefStoreID(id) || len(data) > maxBriefReceiptBytes {
		return errBriefStoreUnsafe
	}
	if err := s.cleanTemps(); err != nil {
		return err
	}
	name := id + ".json"
	file, _, err := s.openReceipt(name)
	if err != nil {
		return err
	}
	defer file.Close()
	return s.publish(name, data)
}

func (s *briefStore) publish(name string, data []byte) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := ".tmp-" + hex.EncodeToString(nonce[:])
	fd, err := unix.Openat(s.dir, temp, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|
		unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), temp)
	defer file.Close()
	published := false
	defer func() {
		if !published {
			_ = unix.Unlinkat(s.dir, temp, 0)
		}
	}()
	if err := unix.Fchmod(fd, 0o600); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := unix.Fsync(fd); err != nil {
		return err
	}
	var opened, named unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil {
		return err
	}
	if err := unix.Fstatat(s.dir, temp, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if !validBriefFile(opened) || !validBriefFile(named) ||
		opened.Dev != named.Dev || opened.Ino != named.Ino || opened.Size != int64(len(data)) {
		return errBriefStoreUnsafe
	}
	if err := unix.Renameat(s.dir, temp, s.dir, name); err != nil {
		return err
	}
	published = true
	return unix.Fsync(s.dir)
}

func validBriefFile(info unix.Stat_t) bool {
	return info.Mode&unix.S_IFMT == unix.S_IFREG && info.Nlink == 1 &&
		info.Size >= 0 && info.Size <= maxBriefReceiptBytes
}

func (s *briefStore) read(id string) ([]byte, error) {
	if !validBriefStoreID(id) {
		return nil, errBriefStoreUnsafe
	}
	// A concurrent rename can change the inode between stat and open, or
	// unlink the opened file during a read. Retry with all checks intact.
	for range 3 {
		data, err := s.readSnapshot(id)
		if !errors.Is(err, errBriefStoreUnsafe) {
			return data, err
		}
	}
	return nil, errBriefStoreUnsafe
}

func (s *briefStore) readSnapshot(id string) ([]byte, error) {
	file, before, err := s.openReceipt(id + ".json")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBriefReceiptBytes+1))
	if err != nil {
		return nil, err
	}
	var after unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &after); err != nil {
		return nil, err
	}
	if !validBriefFile(after) || after.Size != before.Size || after.Size != int64(len(data)) ||
		after.Mtim != before.Mtim || after.Ctim != before.Ctim {
		return nil, errBriefStoreUnsafe
	}
	return data, nil
}

func (s *briefStore) openReceipt(name string) (*os.File, unix.Stat_t, error) {
	var entry, opened, directory unix.Stat_t
	if err := unix.Fstat(s.dir, &directory); err != nil {
		return nil, opened, err
	}
	if err := unix.Fstatat(s.dir, name, &entry, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, opened, err
	}
	if !validBriefFile(entry) || entry.Dev != directory.Dev {
		return nil, opened, errBriefStoreUnsafe
	}
	// O_NONBLOCK prevents a substituted FIFO from blocking the open.
	fd, err := unix.Openat(s.dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|
		unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, opened, err
	}
	err = unix.Fstat(fd, &opened)
	if err == nil && (!validBriefFile(opened) || opened.Dev != entry.Dev || opened.Ino != entry.Ino) {
		err = errBriefStoreUnsafe
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, opened, err
	}
	return os.NewFile(uintptr(fd), name), opened, nil
}

func (s *briefStore) directoryNames() ([]string, error) {
	// Opening "." creates a fresh read offset without resolving any path
	// from outside the held workspace directory.
	fd, err := unix.Openat(s.dir, ".", briefDirFlags, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), "brief workspace")
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func (s *briefStore) cleanTemps() error {
	names, err := s.directoryNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, ".tmp-") {
			continue
		}
		var info unix.Stat_t
		err := unix.Fstatat(s.dir, name, &info, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode&unix.S_IFMT == unix.S_IFREG && info.Nlink == 1 {
			if err := unix.Unlinkat(s.dir, name, 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func (s *briefStore) list() ([]string, error) {
	names, err := s.directoryNames()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0)
	for _, name := range names {
		id, ok := strings.CutSuffix(name, ".json")
		if ok && validBriefStoreID(id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

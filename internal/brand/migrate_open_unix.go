//go:build unix

package brand

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

type fileIdentity struct {
	dev  uint64
	ino  uint64
	size int64
	mode uint32
}

func identityFromStat(st unix.Stat_t) fileIdentity {
	return fileIdentity{dev: uint64(st.Dev), ino: st.Ino, size: st.Size, mode: uint32(st.Mode)}
}

func openPinnedRegular(dir *os.File, name string) (*os.File, fileIdentity, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fileIdentity{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, fileIdentity{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return nil, fileIdentity{}, fmt.Errorf("brand migration entry must be regular")
	}
	return os.NewFile(uintptr(fd), name), identityFromStat(st), nil
}

func openPinnedDirectory(dir *os.File, name string) (*os.File, fileIdentity, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fileIdentity{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, fileIdentity{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(fd)
		return nil, fileIdentity{}, fmt.Errorf("brand migration entry must be directory")
	}
	return os.NewFile(uintptr(fd), name), identityFromStat(st), nil
}

func pinnedIdentity(file *os.File) (fileIdentity, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return fileIdentity{}, err
	}
	return identityFromStat(st), nil
}

func pathIdentityAt(dir *os.File, name string) (fileIdentity, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileIdentity{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fileIdentity{}, fmt.Errorf("brand migration entry is no longer regular")
	}
	return identityFromStat(st), nil
}

func pathDirectoryIdentityAt(dir *os.File, name string) (fileIdentity, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fileIdentity{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fileIdentity{}, fmt.Errorf("brand migration entry is no longer directory")
	}
	return identityFromStat(st), nil
}

//go:build windows

package main

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func isSafeFilePerm(os.FileInfo, os.FileMode) bool { return true }

func winPathAttrs(path string) (uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.GetFileAttributes(p)
}

func isWinPathNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

// restrictPrivateACL replaces the DACL on path with a protected ACL granting
// full control only to the current user and LocalSystem.
func restrictPrivateACL(path string) error {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	entries := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(tu.User.Sid),
			},
		},
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
				TrusteeValue: windows.TrusteeValueFromSID(sysSID),
			},
		},
	}
	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
}

// Walk from the volume root, rejecting .git worktrees and reparse points, and
// applying an owner-only protected DACL to newly created directories.
func privateDirectory(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return errState
	}
	vol := filepath.VolumeName(root)
	if vol == "" {
		return errState
	}
	current := vol + string(filepath.Separator)
	rest := strings.TrimPrefix(root, current)
	parts := strings.Split(rest, string(filepath.Separator))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if _, err := winPathAttrs(filepath.Join(current, ".git")); err == nil || strings.EqualFold(part, ".git") {
			return errState
		} else if !isWinPathNotExist(err) {
			return errState
		}
		next := filepath.Join(current, part)
		attrs, err := winPathAttrs(next)
		if isWinPathNotExist(err) {
			if mkErr := os.Mkdir(next, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return mkErr
			}
			_ = restrictPrivateACL(next)
			attrs, err = winPathAttrs(next)
		}
		if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errState
		}
		current = next
	}
	if _, err := winPathAttrs(filepath.Join(current, ".git")); err == nil {
		return errState
	} else if !isWinPathNotExist(err) {
		return errState
	}
	return nil
}

// Serialize first use across processes with a dedicated sibling lock file
// (Windows LockFileEx cannot reliably lock directory handles). Never rotate a
// missing or invalid key implicitly when the session directory already exists.
func stateKey(root string) ([]byte, error) {
	attrs, err := winPathAttrs(root)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errState
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()

	lockFile, err := r.OpenFile(".state.lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	defer lockFile.Close()
	lh := windows.Handle(lockFile.Fd())
	var ov windows.Overlapped
	if err := windows.LockFileEx(lh, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, ^uint32(0), ^uint32(0), &ov); err != nil {
		return nil, err
	}
	defer func() {
		var uov windows.Overlapped
		_ = windows.UnlockFileEx(lh, 0, ^uint32(0), ^uint32(0), &uov)
	}()

	const name = "transcript.key"
	f, err := r.Open(name)
	if isWinPathNotExist(err) {
		if _, statErr := r.Lstat(filepath.Join("transcript", "sessions")); statErr == nil || !isWinPathNotExist(statErr) {
			return nil, errCipher
		}
		nf, createErr := r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if createErr != nil {
			return nil, createErr
		}
		key := make([]byte, 32)
		if _, err = rand.Read(key); err == nil {
			_, err = nf.Write(key)
		}
		if errors.Join(err, nf.Sync(), nf.Close()) != nil {
			clear(key)
			return nil, errCipher
		}
		_ = restrictPrivateACL(filepath.Join(root, name))
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	h := windows.Handle(f.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_DISK {
		return nil, errCipher
	}
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return nil, errCipher
	}
	size := int64(st.FileSizeHigh)<<32 | int64(st.FileSizeLow)
	if st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 ||
		st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		st.NumberOfLinks != 1 || size != 32 {
		return nil, errCipher
	}
	key, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(key) != 32 {
		clear(key)
		return nil, errCipher
	}
	return key, nil
}

//go:build windows

package main

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// State directories also trust SYSTEM and Administrators. Attachments do not:
// assign the current user as owner and sole grantee at creation on both objects.
func createCLIEntry(parent *os.Root, name string, directory bool) (*os.File, error) {
	dir, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	leaf, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(dir.Fd()), ObjectName: leaf,
		Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: sd,
	}
	oa.Length = uint32(unsafe.Sizeof(oa))
	access, kind := uint32(windows.GENERIC_WRITE), uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		access, kind = windows.GENERIC_READ, windows.FILE_DIRECTORY_FILE
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		&oa, &windows.IO_STATUS_BLOCK{}, nil, 0, windows.FILE_SHARE_READ, windows.FILE_CREATE,
		kind|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), filepath.Join(parent.Name(), name)), nil
}

func ownerOnlyCLIEntry(f *os.File, directory bool) bool {
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	const bad = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DEVICE
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&bad != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
		(!directory && info.NumberOfLinks != 1) {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	const fields = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, fields)
	if err != nil {
		return false
	}
	ctrl, _, err := sd.Control()
	if err != nil || ctrl&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		return false
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	return windows.GetAce(acl, 0, &ace) == nil && ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE &&
		ace.Header.AceFlags == 0 && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid)
}

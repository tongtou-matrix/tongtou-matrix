//go:build windows

package brand

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWinStateDescriptor(t *testing.T) {
	t.Run("sandbox group", testSandboxGroupDescriptor)
	const installer = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	check := func(owner, grants string, private, want bool) {
		t.Helper()
		sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P" + grants)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkStateDescriptor(sd, user.User.Sid, private); (err == nil) != want {
			t.Errorf("owner=%s grants=%s private=%t want allowed=%t: %v", owner, grants, private, want, err)
		}
	}
	const system = "(A;;FA;;;SY)(A;;FA;;;BA)"
	check(installer, system+"(A;;FRFX;;;BU)", false, true)
	check(installer, system, true, false)
	check("SY", system+"(A;;FA;;;"+installer+")", false, true)
	check("SY", system+"(A;;FA;;;"+installer+")", true, false)
	check("BU", system, false, false)
	check("SY", system+"(A;;FR;;;BU)", true, false)
	check("BA", system, true, true)
	check(user.User.Sid.String(), system, true, true)
	for _, mask := range []uint32{windows.WRITE_DAC, windows.WRITE_OWNER, windows.DELETE,
		windows.FILE_WRITE_ATTRIBUTES, 0x40, windows.GENERIC_ALL, windows.GENERIC_WRITE} {
		check(installer, system+fmt.Sprintf("(A;;0x%x;;;BU)", mask), false, false)
	}
}

func testSandboxGroupDescriptor(t *testing.T) {
	// Synthetic CodexSandboxUsers SID with (OI)(CI)(M,DC). No local group is required.
	const group = "S-1-5-21-12345-23456-34567-1001"
	const modifyDeleteChild = 0x1301bf | 0x40
	user, err := windows.StringToSid("S-1-5-21-12345-23456-34567-1000")
	if err != nil {
		t.Fatal(err)
	}
	sddl := fmt.Sprintf("O:SYD:P(A;OICI;0x%x;;;%s)", modifyDeleteChild, group)
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkStateDescriptor(sd, user, false); err != ErrStateUnsafeAncestor {
		t.Fatalf("ancestor with Modify and delete-child: %v", err)
	}
	if err := checkStateDescriptor(sd, user, true); err != errUnsafeState {
		t.Fatalf("private directory with sandbox grant: %v", err)
	}
}

func TestWinOpenStateDirHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := os.MkdirTemp(home, "tongtou-state-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(tmp); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(tmp, "state")
	h, err := OpenStateDir(path, true)
	if err != nil {
		t.Errorf("OpenStateDir(%q, true): %v", path, err)
		traceStatePath(t, path)
		return
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
}

func traceStatePath(t *testing.T, path string) {
	parent, err := openVolume(path)
	if err != nil {
		t.Logf("openVolume: %v", err)
		return
	}
	defer windows.CloseHandle(parent)
	dir := path[:3]
	gitErr := noGit(parent)
	t.Logf("%s noGit=%v", dir, gitErr)
	safe := gitErr == nil
	parts := strings.Split(path[3:], `\`)
	for i, name := range parts {
		dir = filepath.Join(dir, name)
		if !validLeaf(name) {
			t.Logf("%s invalid leaf", dir)
			return
		}
		private := i == len(parts)-1
		const access = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE
		h, err := ntOpen(parent, name, access, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
		t.Logf("%s ntOpen(FILE_OPEN) err=%v", dir, err)
		// Only replay creation for the disposable leaf after every ancestor passed.
		if private && safe && errors.Is(err, os.ErrNotExist) {
			h, err = ntOpen(parent, name, access, windows.FILE_OPEN_IF, windows.FILE_DIRECTORY_FILE)
			t.Logf("%s ntOpen(FILE_OPEN_IF) err=%v", dir, err)
		}
		if err != nil {
			return
		}
		defer windows.CloseHandle(h)
		aclErr, gitErr := checkACL(h, private), noGit(h)
		t.Logf("%s private=%t checkACL=%v noGit=%v", dir, private, aclErr, gitErr)
		logStateDescriptor(t, h)
		safe = safe && aclErr == nil && gitErr == nil
		parent = h
	}
}

func logStateDescriptor(t *testing.T, h windows.Handle) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(h, &info)
	t.Logf("FileAttributes=%#x err=%v", info.FileAttributes, err)
	const fields = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, fields)
	if err != nil {
		t.Logf("GetSecurityInfo: %v", err)
		return
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		t.Logf("Owner SID unavailable: %v", err)
	} else {
		t.Logf("Owner SID=%s", owner.String())
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		t.Logf("DACL unavailable: %v", err)
		return
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Logf("GetAce[%d]: %v", i, err)
			continue
		}
		t.Logf("ACE[%d] type=%#x flags=%#x mask=%#x sid=%s", i,
			ace.Header.AceType, ace.Header.AceFlags, ace.Mask, stateACESID(ace))
	}
}

func stateACESID(ace *windows.ACCESS_ALLOWED_ACE) string {
	offset := unsafe.Offsetof(ace.SidStart)
	switch ace.Header.AceType {
	case windows.ACCESS_ALLOWED_ACE_TYPE, windows.ACCESS_DENIED_ACE_TYPE, 9, 10: // Includes callbacks.
	case 5, 6, 11, 12: // Object ACEs insert flags and up to two GUIDs before the SID.
		offset += 4
		for _, flag := range []uint32{1, 2} {
			if ace.SidStart&flag != 0 {
				offset += unsafe.Sizeof(windows.GUID{})
			}
		}
	default:
		return "<unknown ACE layout>"
	}
	if offset+8 > uintptr(ace.Header.AceSize) {
		return "<short ACE>"
	}
	sid := (*windows.SID)(unsafe.Add(unsafe.Pointer(ace), offset))
	if !sid.IsValid() || offset+uintptr(sid.Len()) > uintptr(ace.Header.AceSize) {
		return "<invalid SID>"
	}
	return sid.String()
}

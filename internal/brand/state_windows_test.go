//go:build windows

package brand

import (
	"fmt"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWinStateDescriptor(t *testing.T) {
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

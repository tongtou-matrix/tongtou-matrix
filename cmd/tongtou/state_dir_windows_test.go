//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWinStateACL(t *testing.T) {
	for _, name := range []string{"parent", "state", "transcript.key", "audit.jsonl"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "parent", "state")
			if _, err := openState(root); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, name)
			if name == "parent" {
				target = filepath.Dir(root)
			}
			if name == "state" {
				target = root
			}
			// Keep the fixture empty of user data. Grant Users read on the key or
			// delete-child on the ancestor. Both must be rejected on the next open.
			perm := "FR"
			if name == "parent" {
				perm = "0x40"
			}
			user, err := windows.GetCurrentProcessToken().GetTokenUser()
			if err != nil {
				t.Fatal(err)
			}
			sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;" + perm + ";;;BU)")
			if err != nil {
				t.Fatal(err)
			}
			dacl, _, err := sd.DACL()
			if err != nil {
				t.Fatal(err)
			}
			if err = windows.SetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := openState(root); err == nil {
				t.Fatal("unsafe DACL accepted")
			}
		})
	}
}

func TestWinNativePairPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	old := os.Stdout
	os.Stdout = w
	accepted := privatePairPipe(int(w.Fd()))
	os.Stdout = old
	if accepted {
		t.Fatal("redirected stdout accepted")
	}
	if interactiveTerminal(r) || interactiveTerminal(w) || !privatePairPipe(int(w.Fd())) {
		t.Fatal("native pipe misclassified")
	}
}

func TestWinLocalInput(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	if err := privateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "example.txt")
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := readEvidenceInput(path, "", 4); err != nil || string(b) != "test" {
		t.Fatalf("read: %v", err)
	}
	if _, err := readEvidenceInput(path, dir, 4); err == nil {
		t.Fatal("state opened as workspace input")
	}
	if _, err := readEvidenceInput(path, "", 3); err == nil {
		t.Fatal("input cap ignored")
	}
	if err := os.Link(path, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := readEvidenceInput(path, "", 4); err == nil {
		t.Fatal("hard link accepted")
	}
}

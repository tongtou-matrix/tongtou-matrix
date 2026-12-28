package adapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func TestWinExecDriveBoundary(t *testing.T) {
	p := searchPolicy{fixed: []string{"C:", "D:", "E:", "F:"}, banned: []string{`D:\work`, `E:\Temp`}}
	for _, path := range []string{`C:\Program Files\nodejs`, `D:\nodejs`, `E:\Dev`, `F:\中文 空格`} {
		if !p.local(path) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{`\\server\share`, `\\?\C:\bin`, `X:\foo`, `E:\TEMP\bin`, `D:\Work\bin`, `C:\Users\foo\Downloads\app`, `..\bin`, `D:\bin:stream`} {
		if p.local(path) {
			t.Fatal(path)
		}
	}
	path, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if id, e := volumeIdentity(f); e != nil || id == "" {
		t.Fatal(e)
	}
}

func TestWinExecBindingLifecycle(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := os.MkdirTemp(home, "tongtou-binding-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(tmp); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(tmp, "state")
	h, err := brand.OpenStateDir(path, true)
	if err != nil {
		t.Fatal(err)
	}
	d := Discovery{Reason: "approval_required", Fingerprint: "first", cli: CLIExecutable{Name: "grok"}}
	changed := d
	changed.Fingerprint = "second"
	if d.commitPin(h, func() Discovery { return changed }) == nil {
		t.Fatal("accepted stale discovery")
	}
	fresh := func() Discovery { return d }
	err = d.commitPin(h, fresh)
	windows.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	h, err = brand.OpenStateDir(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	p, err := readPin(h, "grok")
	if err != nil || p.Digest != "first" || p.Revision == "" {
		t.Fatal("reopen", err)
	}
	if d.commitPin(h, fresh) == nil {
		t.Fatal("accepted old generation")
	}
	d.Reason, d.Revision = "bound", p.Revision
	if err := d.commitPin(h, fresh); err != nil {
		t.Fatal(err)
	}
	revoked, err := readPin(h, "grok")
	if err != nil || revoked.Digest != "" || revoked.Revision == p.Revision {
		t.Fatal("revoke", err)
	}
}

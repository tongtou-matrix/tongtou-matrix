package adapter

import (
	"os"
	"testing"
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

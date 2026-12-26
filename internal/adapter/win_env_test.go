package adapter

import (
	"os/exec"
	"runtime"
	"slices"
	"testing"
)

func TestWinExecMergeCLIEnv(t *testing.T) {
	base := []string{"Path=old", "PATH=stale", "Temp=old", "=C:=one", "=D:=two"}
	extra := []string{"pAtH=中文 目录;a=b", "TEMP=", "=c:=three", "NEW=1", "new=2"}
	want := []string{"Path=中文 目录;a=b", "Temp=", "=C:=three", "=D:=two", "NEW=2"}
	if got := mergeCLIEnv(true, base, extra); !slices.Equal(got, want) {
		t.Fatalf("Windows environment = %q, want %q", got, want)
	}
	if base[0] != "Path=old" || extra[0] != "pAtH=中文 目录;a=b" {
		t.Fatal("modified input environment")
	}
	if got := MergeCLIEnv(nil); got == nil {
		t.Fatal("nil Env makes os/exec inherit the parent environment")
	}
}

func TestWinExecNativeCLIEnv(t *testing.T) {
	got := MergeCLIEnv([]string{"Path=original"}, "PATH=first", "PATH=last")
	want := []string{"Path=original", "PATH=last"}
	if runtime.GOOS == "windows" {
		want = []string{"Path=last"}
	} else {
		cmd := &exec.Cmd{}
		ConfigureBackground(cmd)
		if cmd.SysProcAttr != nil {
			t.Fatal("unexpected process settings on non-Windows host")
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("native environment = %q, want %q", got, want)
	}
}

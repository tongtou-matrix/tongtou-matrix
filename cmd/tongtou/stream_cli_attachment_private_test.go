package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestStreamCLIPrivateAttachment(t *testing.T) {
	state := filepath.Join(testStateDir(t), "中文 路径")
	root, err := openLosslessRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	spec := seatExecSpec{stateDir: state, losslessRoot: root}
	body := "\r\n" + strings.Repeat("文&|^%\r\n", 40000) + "END\r\n"
	first, finish, err := stageCLIFile(spec, body)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	second, release, err := stageCLIFile(spec, body)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if first == second || filepath.Dir(filepath.Dir(first)) != root.Name() {
		t.Fatal("expected distinct private files under the borrowed root")
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Dir(first)); !os.IsNotExist(err) {
		t.Fatalf("first prompt directory survived release: %v", err)
	}
	if b, err := os.ReadFile(second); err != nil || string(b) != body {
		t.Fatalf("remaining prompt changed: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := verifyLosslessRoot(root); err != nil {
		t.Fatal("borrowed root was closed", err)
	}
}

func TestStreamCLIPrivateAttachmentRejectsPaths(t *testing.T) {
	state := testStateDir(t)
	root, err := openLosslessRoot(state)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, spec := range []seatExecSpec{
		{},
		{stateDir: filepath.Join(state, "line\nbreak")},
		{stateDir: filepath.Join(state, "line\rbreak")},
		{stateDir: filepath.Join(state, "other"), losslessRoot: root},
	} {
		if path, finish, err := stageCLIFile(spec, "test"); !errors.Is(err, errEvidenceGap) || path != "" || finish != nil {
			t.Fatalf("unsafe path accepted: %v", err)
		}
	}
}

func TestStreamCLIPrivateAttachmentChanged(t *testing.T) {
	actions := []string{"bytes", "replace"}
	if runtime.GOOS != "windows" {
		actions = append(actions, "permissions")
	}
	for _, action := range actions {
		t.Run(action, func(t *testing.T) {
			path, finish, err := stageCLIFile(seatExecSpec{stateDir: testStateDir(t)}, "initial")
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			switch action {
			case "permissions":
				err = os.Chmod(path, 0640)
			case "replace":
				if err = os.Rename(path, path+".moved"); err == nil {
					err = os.WriteFile(path, []byte("initial"), 0600)
				}
			case "bytes":
				err = os.WriteFile(path, []byte("changed"), 0600)
			}
			const sharingViolation = syscall.Errno(32)
			if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, sharingViolation)) {
				err = finish() // The retained handle prevented the change.
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := finish(); !errors.Is(err, errEvidenceGap) {
				t.Fatalf("change undetected: %v", err)
			}
			if action == "replace" {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != "initial" {
					t.Fatal("cleanup touched the replacement")
				}
			} else if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("cleanup left the changed file")
			}
		})
	}
}

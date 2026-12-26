package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestB03JobSuspendedAdmission(t *testing.T) {
	for _, tc := range []struct {
		fail string
		want []string
	}{
		{"assign", []string{"assign", "terminate"}},
		{"verify", []string{"assign", "verify", "terminate"}},
		{"resume", []string{"assign", "verify", "resume", "terminate"}},
		{"none", []string{"assign", "verify", "resume"}},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			var got []string
			denied := errors.New("denied")
			step := func(name string) func() error {
				return func() error {
					got = append(got, name)
					if name == tc.fail {
						return denied
					}
					return nil
				}
			}
			err := admitSuspended(step("assign"), step("verify"), step("resume"), step("terminate"))
			if !slices.Equal(got, tc.want) || (tc.fail == "none") != (err == nil) ||
				(err != nil && !errors.Is(err, denied)) {
				t.Fatalf("steps=%v err=%v", got, err)
			}
		})
	}
}

func TestB03JobDenialPreservesTerminationFailure(t *testing.T) {
	denied := errors.New("nested job denied")
	notDead := errors.New("termination unconfirmed")
	mustSkip := func() error { t.Fatal("proceeded past failed assignment"); return nil }
	err := admitSuspended(func() error { return denied }, mustSkip, mustSkip, func() error { return notDead })
	if !errors.Is(err, denied) || !errors.Is(err, notDead) {
		t.Fatal(err)
	}
}

func TestB03JobExecutableSearch(t *testing.T) {
	cwd, bin := t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	if err := os.Mkdir("relative", 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bin, "git.exe")
	for _, file := range []string{"git.exe", filepath.Join("relative", "git.exe"), filepath.Join(bin, "git.cmd"), target} {
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sep := string(os.PathListSeparator)
	unsafePath := strings.Join([]string{"", ".", "relative", cwd}, sep)
	if got, err := resolveJobExecutable("git", unsafePath); err == nil || got != "" {
		t.Fatalf("searched CWD or relative directory: %q, %v", got, err)
	}
	if err := os.Mkdir(filepath.Join(bin, "folder.exe"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveJobExecutable("folder", bin); err == nil || got != "" {
		t.Fatalf("accepted a directory as an executable: %q", got)
	}
	for _, name := range []string{"git", "git.exe", target} {
		got, err := resolveJobExecutable(name, unsafePath+sep+bin)
		if err != nil || got != target {
			t.Errorf("resolve %q: got %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"", ".", "..", "./git.exe", "..\\git", "C:git", "git.cmd", "git\t", "git\x00", target + "\n"} {
		if got, err := resolveJobExecutable(name, bin); err == nil || got != "" {
			t.Errorf("accepted %q as %q", name, got)
		}
	}
}

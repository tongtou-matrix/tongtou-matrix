//go:build !windows

package adapter

import (
	"os"
	"time"
)

func volumeIdentity(f *os.File) (string, error)                { return "", nil }
func plainDirectory(dir string) bool                           { return true }
func redirected(st os.FileInfo) bool                           { return st == nil || st.Mode()&os.ModeSymlink != 0 }
func platformPolicy(string, []string, time.Time) *searchPolicy { return nil }
func loadPin(string) (installationPin, error)                  { return installationPin{}, nil }
func (d Discovery) UpdateBinding(string) error                 { return ErrAdapterUnavailable }
func localModelDirectory(path, _ string) bool {
	st, e := os.Lstat(path)
	return e == nil && st.IsDir()
}

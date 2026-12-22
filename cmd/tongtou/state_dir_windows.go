//go:build windows

package main

import (
	"crypto/rand"
	"errors"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
)

func privateDirectory(root string) error {
	return checkPrivateDirectory(root, true)
}

func checkPrivateDirectory(root string, create bool) error {
	h, err := brand.OpenStateDir(root, create)
	if err != nil {
		return errState
	}
	return windows.CloseHandle(h)
}

func writePrivateFile(dir, name string, data []byte) error {
	h, err := brand.OpenStateDir(dir, true)
	if err != nil {
		return errState
	}
	defer windows.CloseHandle(h)
	return brand.WriteStateFile(h, name, data, false)
}

func readPrivateFile(dir, name string, limit int64) ([]byte, error) {
	h, err := brand.OpenStateDir(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, errState
	}
	defer windows.CloseHandle(h)
	return brand.ReadStateFile(h, name, limit)
}

func stateKey(root string) ([]byte, error) {
	dir, err := brand.OpenStateDir(root, false)
	if err != nil {
		return nil, errCipher
	}
	defer windows.CloseHandle(dir)
	lock, err := brand.LockStateFile(dir, ".key.lock", true)
	if err != nil {
		return nil, errCipher
	}
	defer lock.Close()
	const name = "transcript.key"
	key, err := brand.ReadStateFile(dir, name, 32)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, errCipher
	}
	history, err := brand.StateChild(dir, "transcript", false, false)
	if err != nil {
		return nil, errCipher
	}
	defer windows.CloseHandle(history)
	sessions, err := brand.StateChild(history, "sessions", false, false)
	if err == nil {
		windows.CloseHandle(sessions)
		return nil, errCipher
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, errCipher
	}
	key = make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, errCipher
	}
	if err = brand.WriteStateFile(dir, name, key, true); err != nil {
		clear(key)
		return nil, errCipher
	}
	return key, nil
}

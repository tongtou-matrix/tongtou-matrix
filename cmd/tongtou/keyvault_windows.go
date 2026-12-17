//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func defaultKeyVault(stateDir string) keyVaultBackend {
	return windowsDPAPIVault{stateDir: stateDir}
}

// windowsDPAPIVault stores API keys encrypted with the current Windows user's
// DPAPI credential (CryptProtectData / CRYPTPROTECT_UI_FORBIDDEN) inside a
// private vault subdirectory. No plaintext secret is ever written to disk.
type windowsDPAPIVault struct {
	stateDir string
}

func (v windowsDPAPIVault) Supported() bool {
	return v.stateDir != ""
}

func (v windowsDPAPIVault) vaultDir() string {
	return filepath.Join(v.stateDir, "vault")
}

func (v windowsDPAPIVault) Put(account, secret string) error {
	if !v.Supported() || !validProviderKeyRe.MatchString(account) {
		return errors.New("OS keychain unavailable")
	}
	if strings.ContainsAny(secret, "\n\r\x00") {
		return errors.New("key contains unsupported control characters")
	}
	dir := v.vaultDir()
	if err := privateDirectory(dir); err != nil {
		return err
	}
	plain := []byte(secret)
	defer clear(plain)
	var inBlob windows.DataBlob
	if len(plain) > 0 {
		inBlob.Size = uint32(len(plain))
		inBlob.Data = &plain[0]
	}
	var outBlob windows.DataBlob
	if err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return errors.New("keychain write rejected")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	cipher := append([]byte(nil), unsafe.Slice(outBlob.Data, outBlob.Size)...)

	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return err
	}
	tmp := ".tmp-" + hex.EncodeToString(rnd)
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(cipher)
	serr := f.Sync()
	cerr := f.Close()
	if errors.Join(werr, serr, cerr) != nil {
		_ = r.Remove(tmp)
		return errors.New("keychain write rejected")
	}
	target := account + ".dpapi"
	if err := r.Rename(tmp, target); err != nil {
		_ = r.Remove(tmp)
		return errors.New("keychain write rejected")
	}
	_ = restrictPrivateACL(filepath.Join(dir, target))
	return nil
}

func (v windowsDPAPIVault) Get(account string) (string, error) {
	if !v.Supported() || !validProviderKeyRe.MatchString(account) {
		return "", errors.New("OS keychain unavailable")
	}
	r, err := os.OpenRoot(v.vaultDir())
	if err != nil {
		return "", err
	}
	defer r.Close()
	cipher, err := r.ReadFile(account + ".dpapi")
	if err != nil {
		return "", err
	}
	if len(cipher) == 0 {
		return "", errors.New("empty vault entry")
	}
	inBlob := windows.DataBlob{Size: uint32(len(cipher)), Data: &cipher[0]}
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	plain := unsafe.Slice(outBlob.Data, outBlob.Size)
	defer clear(plain)
	return strings.TrimSpace(string(plain)), nil
}

func (v windowsDPAPIVault) Delete(account string) error {
	if !v.Supported() || !validProviderKeyRe.MatchString(account) {
		return nil
	}
	r, err := os.OpenRoot(v.vaultDir())
	if err != nil {
		return nil
	}
	defer r.Close()
	_ = r.Remove(account + ".dpapi")
	return nil
}

//go:build !windows

package main

func defaultKeyVault(string) keyVaultBackend {
	return macOSKeychainVault{}
}

//go:build !windows && !darwin

package brand

import "os"

func syncFilePlatform(f *os.File) error {
	return f.Sync()
}

//go:build !(darwin || linux || freebsd || openbsd || netbsd)

package adapter

func openRelayFileNoFollow(rootDir, classDir, relPath string) ([]byte, error) {
	return nil, ErrRelayUnboundPayloadDenied
}

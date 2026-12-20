//go:build !unix

package main

type briefStore struct{}

func openBriefStore(string, string, bool) (*briefStore, error) {
	return nil, errBriefStoreUnsupportedPlatform
}

func (*briefStore) close() {}

func (*briefStore) read(string) ([]byte, error) { return nil, errBriefStoreUnsupportedPlatform }
func (*briefStore) write(string, []byte) error  { return errBriefStoreUnsupportedPlatform }
func (*briefStore) list() ([]string, error)     { return nil, errBriefStoreUnsupportedPlatform }

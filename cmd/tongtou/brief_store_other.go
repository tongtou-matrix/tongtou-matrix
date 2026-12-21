//go:build !unix && !windows

package main

type briefStore struct{}

func openBriefStore(string, string, bool) (*briefStore, error) {
	return nil, errBriefStoreUnsupportedPlatform
}

func (*briefStore) close() {}

func (*briefStore) tryLock() (bool, error)             { return false, errBriefStoreUnsupportedPlatform }
func (*briefStore) unlock()                            {}
func (*briefStore) writeLocked(string, []byte) error   { return errBriefStoreUnsupportedPlatform }
func (*briefStore) replace(string, []byte) error       { return errBriefStoreUnsupportedPlatform }
func (*briefStore) replaceLocked(string, []byte) error { return errBriefStoreUnsupportedPlatform }
func (*briefStore) read(string) ([]byte, error)        { return nil, errBriefStoreUnsupportedPlatform }
func (*briefStore) write(string, []byte) error         { return errBriefStoreUnsupportedPlatform }
func (*briefStore) list() ([]string, error)            { return nil, errBriefStoreUnsupportedPlatform }

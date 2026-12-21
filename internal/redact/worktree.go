package redact

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// WorktreePathID is a display-only identifier scoped to the caller's secret
// key. Hash the original path bytes, including non-UTF-8 names and whitespace.
func WorktreePathID(key, path []byte) string {
	if len(key) == 0 || len(path) == 0 {
		return ""
	}
	h := hmac.New(sha256.New, key)
	h.Write(path)
	return hex.EncodeToString(h.Sum(nil)[:8])
}

package seal

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// HashDomain keeps the three public digests from being substituted for each other.
type HashDomain string

const (
	DomainCaliberAPrefix HashDomain = "caliber_a_prefix"
	DomainWholeFileVote  HashDomain = "whole_file_vote"
	DomainD09PostCommit  HashDomain = "d09_post_commit"
)

// D09Seal is the post-commit binding of HEAD, diff, and measured receipt.
type D09Seal struct {
	Head            string
	DiffSHA256      string
	ReceiptSHA256   string
	ObservedHead    string
	ObservedDiff    string
	ObservedReceipt string
}

func VerifyDomainDigest(claimed, useAs HashDomain, digest string, prefix, whole []byte, fullFileSHA string) error {
	if claimed == "" || useAs == "" || claimed != useAs {
		return errors.New("cross-domain digest rejected")
	}
	digest = strings.TrimSpace(digest)
	switch claimed {
	case DomainCaliberAPrefix:
		if len(digest) != 16 || fullFileSHA == "" || len(fullFileSHA) != 64 {
			return errors.New("caliber prefix requires sha256_16 and a separate full-file sha256")
		}
		sumPrefix := sha256.Sum256(prefix)
		if hex.EncodeToString(sumPrefix[:])[:16] != digest {
			return errors.New("caliber prefix digest mismatch")
		}
		sumWhole := sha256.Sum256(whole)
		if hex.EncodeToString(sumWhole[:]) != strings.ToLower(fullFileSHA) {
			return errors.New("full-file sha256 mismatch")
		}
		if hex.EncodeToString(sumWhole[:])[:16] == digest && !sameBytes(prefix, whole) {
			return errors.New("whole-file digest used as caliber prefix")
		}
		return nil
	case DomainWholeFileVote:
		if len(digest) != 64 {
			return errors.New("vote digest must be the whole-file sha256")
		}
		sumWhole := sha256.Sum256(whole)
		if hex.EncodeToString(sumWhole[:]) != strings.ToLower(digest) {
			return errors.New("whole-file vote digest mismatch")
		}
		return nil
	case DomainD09PostCommit:
		return errors.New("d09 digest must be checked with VerifyD09Seal")
	default:
		return errors.New("unknown hash domain")
	}
}

func VerifyD09Seal(s D09Seal) error {
	if strings.TrimSpace(s.Head) == "" || strings.TrimSpace(s.DiffSHA256) == "" || strings.TrimSpace(s.ReceiptSHA256) == "" {
		return errors.New("d09 binding incomplete")
	}
	if s.Head != s.ObservedHead || s.DiffSHA256 != s.ObservedDiff || s.ReceiptSHA256 != s.ObservedReceipt {
		return errors.New("STALE")
	}
	return nil
}

func RejectWriterVote(writer, reviewer string) error {
	writer = strings.TrimSpace(writer)
	reviewer = strings.TrimSpace(reviewer)
	if writer == "" || reviewer == "" {
		return errors.New("writer and reviewer are required")
	}
	if writer == reviewer {
		return errors.New("writer cannot cast an independent accept vote")
	}
	return nil
}

func sameBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

// HashDomain keeps the three public digests from being substituted for each other.
type HashDomain string

const (
	DomainCaliberAPrefix HashDomain = "caliber_a_prefix"
	DomainWholeFileVote  HashDomain = "whole_file_vote"
	DomainD09PostCommit  HashDomain = "d09_post_commit"
)

// D09Seal is the post-commit binding of HEAD, diff, and an independent receipt.
// JSON uses the field names. RepoDir is the worktree, never the state directory.
type D09Seal struct {
	RepoDir         string
	BaseCommit      string
	Head            string
	DiffSHA256      string
	ReceiptPath     string
	ReceiptSHA256   string
	ObservedHead    string
	ObservedDiff    string
	ObservedReceipt string
}

var (
	lowerHex16     = regexp.MustCompile(`^[0-9a-f]{16}$`)
	lowerHex64     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	lowerHex40or64 = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// VerifyDomainDigest rejects cross-domain substitution.
// Caliber A acceptance requires VerifyDomainDigestWithPath and a non-empty path.
func VerifyDomainDigest(claimed, useAs HashDomain, digest string, prefix, whole []byte, fullFileSHA string) error {
	if claimed == DomainCaliberAPrefix {
		return errors.New("caliber acceptance requires an external expected path")
	}
	return VerifyDomainDigestWithPath(claimed, useAs, digest, prefix, whole, fullFileSHA, "")
}

// VerifyDomainDigestWithPath accepts Caliber A only by rebuilding the canonical
// bytes with VerifyCanonicalBytes. An empty expected path is rejected.
func VerifyDomainDigestWithPath(claimed, useAs HashDomain, digest string, prefix, whole []byte, fullFileSHA, expectedPath string) error {
	if claimed == "" || useAs == "" || claimed != useAs {
		return errors.New("cross-domain digest rejected")
	}
	switch claimed {
	case DomainCaliberAPrefix:
		return verifyCaliberPrefix(digest, prefix, whole, fullFileSHA, expectedPath)
	case DomainWholeFileVote:
		return verifyWholeVote(digest, whole)
	case DomainD09PostCommit:
		return errors.New("d09 digest must be checked with VerifyD09Seal")
	default:
		return errors.New("unknown hash domain")
	}
}

func verifyCaliberPrefix(digest string, prefix, whole []byte, fullFileSHA, expectedPath string) error {
	if strings.TrimSpace(expectedPath) == "" {
		return errors.New("caliber acceptance requires an external expected path")
	}
	if len(whole) == 0 || len(whole) > MaxArtifactBytes || !lowerHex16.MatchString(digest) || !lowerHex64.MatchString(fullFileSHA) {
		return errors.New("caliber prefix requires lowercase sha256_16 and a separate full-file sha256")
	}
	res, err := VerifyCanonicalBytes(whole, expectedPath)
	if err != nil {
		return err
	}
	if res.SHA256_16 != digest || res.FullSHA256 != fullFileSHA {
		return errors.New("caliber prefix digest mismatch")
	}
	if fullFileSHA[:16] == digest {
		return errors.New("whole-file digest used as caliber prefix")
	}
	mark := []byte("\nsha256_16: ")
	idx := bytes.LastIndex(whole, mark)
	if idx <= 0 {
		return errors.New("missing canonical footer")
	}
	derived := whole[:idx]
	if bytes.Equal(derived, whole) {
		return errors.New("prefix must not equal the whole artifact")
	}
	if prefix != nil && !bytes.Equal(prefix, derived) {
		return errors.New("prefix is not the canonical caliber prefix of whole")
	}
	return nil
}

// ParseCaliberArtifact splits a footer for inspection. It is not an acceptance
// entry: Caliber A acceptance always goes through VerifyCanonicalBytes.
func ParseCaliberArtifact(whole []byte) (prefix []byte, footer string, err error) {
	if len(whole) == 0 {
		return nil, "", errors.New("caliber artifact is empty")
	}
	if bytes.Contains(whole, []byte{'\r'}) || whole[len(whole)-1] != '\n' {
		return nil, "", errors.New("caliber artifact must be LF-terminated without CR")
	}
	const mark = "\nsha256_16: "
	idx := bytes.LastIndex(whole, []byte(mark))
	if idx < 0 || idx+len(mark)+16+1 != len(whole) {
		return nil, "", errors.New("caliber footer missing or trailing bytes present")
	}
	footer = string(whole[idx+len(mark) : len(whole)-1])
	if !lowerHex16.MatchString(footer) {
		return nil, "", errors.New("caliber footer is not 16 lowercase hex")
	}
	prefix = whole[:idx]
	if len(prefix) == 0 || prefix[len(prefix)-1] != '\n' {
		return nil, "", errors.New("caliber prefix does not end on the path line")
	}
	lines := bytes.Split(prefix, []byte{'\n'})
	pathLines := 0
	var declared string
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("path:")) {
			pathLines++
			if i != len(lines)-2 {
				return nil, "", errors.New("path line is not the final prefix line")
			}
			declared = strings.TrimPrefix(string(line), "path: ")
			if declared == string(line) || strings.TrimSpace(declared) != declared {
				return nil, "", errors.New("path line is not canonical")
			}
		}
	}
	if pathLines != 1 {
		return nil, "", errors.New("caliber artifact requires exactly one path line")
	}
	if err := validateDeclaredPath(declared); err != nil {
		return nil, "", err
	}
	return prefix, footer, nil
}

func verifyWholeVote(digest string, whole []byte) error {
	if len(whole) == 0 || !lowerHex64.MatchString(digest) {
		return errors.New("vote digest must be the whole-file sha256")
	}
	sum := sha256.Sum256(whole)
	if hex.EncodeToString(sum[:]) != digest {
		return errors.New("whole-file vote digest mismatch")
	}
	return nil
}

// VerifyD09Seal distinguishes a missing observation from a drifted one.
// RepoDir, BaseCommit, and ReceiptPath are enforced by the snapshot loader so
// existing bindings of the three hex fields keep their current result.
func VerifyD09Seal(s D09Seal) error {
	if !lowerHex40or64.MatchString(s.Head) || !lowerHex64.MatchString(s.DiffSHA256) || !lowerHex64.MatchString(s.ReceiptSHA256) {
		return errors.New("EVIDENCE_GAP: d09 binding incomplete")
	}
	if s.ObservedHead == "" && s.ObservedDiff == "" && s.ObservedReceipt == "" {
		return errors.New("EVIDENCE_GAP: d09 observation missing")
	}
	if !lowerHex40or64.MatchString(s.ObservedHead) || !lowerHex64.MatchString(s.ObservedDiff) || !lowerHex64.MatchString(s.ObservedReceipt) {
		return errors.New("EVIDENCE_GAP: d09 observation missing")
	}
	if s.Head != s.ObservedHead || s.DiffSHA256 != s.ObservedDiff || s.ReceiptSHA256 != s.ObservedReceipt {
		return errors.New("STALE")
	}
	return nil
}

// CanonicalIdentity folds case, vendor names, route prefixes, and role aliases.
func CanonicalIdentity(raw string) (string, error) {
	tok := strings.ToLower(strings.TrimSpace(raw))
	for {
		switch {
		case strings.HasPrefix(tok, "cli:"):
			tok = strings.TrimPrefix(tok, "cli:")
		case strings.HasPrefix(tok, "sub:"):
			tok = strings.TrimPrefix(tok, "sub:")
		case strings.HasPrefix(tok, "api:"):
			tok = strings.TrimPrefix(tok, "api:")
		case strings.HasPrefix(tok, "local:"):
			tok = strings.TrimPrefix(tok, "local:")
		default:
			goto mapped
		}
	}
mapped:
	switch tok {
	case "grok", "codex", "agy", "claude", "qwen", "kimi", "deepseek", "glm", "minimax", "doubao", "ollama", "lead", "deputy_a", "deputy_b", "blade":
		return tok, nil
	case "xai":
		return "grok", nil
	case "openai", "gpt":
		return "codex", nil
	case "google", "antigravity", "gemini":
		return "agy", nil
	case "anthropic", "agy-claude", "sonnet", "opus":
		return "claude", nil
	case "glm-coding", "qwen-coding", "kimi-coding", "minimax-coding", "doubao-coding":
		return strings.TrimSuffix(tok, "-coding"), nil
	case "deepseek-reasoner":
		return "deepseek", nil
	case "deputy-a", "right-top", "right_top", "chair":
		if tok == "chair" {
			return "lead", nil
		}
		return "deputy_a", nil
	case "deputy-b", "right-bottom", "right_bot":
		return "deputy_b", nil
	default:
		return "", errors.New("unknown voter identity")
	}
}

// RejectWriterVote stops an unknown identity and a writer approving their own draft.
func RejectWriterVote(writer, reviewer string) error {
	w, err := CanonicalIdentity(writer)
	if err != nil {
		return err
	}
	r, err := CanonicalIdentity(reviewer)
	if err != nil {
		return err
	}
	if w == r {
		return errors.New("writer cannot cast an independent accept vote")
	}
	return nil
}

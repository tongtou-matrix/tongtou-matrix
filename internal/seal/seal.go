package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const MaxArtifactBytes = 1024 * 1024 // 1 MiB cap matching hash_seal.py

var (
	evasionRe = regexp.MustCompile(`求同存异|保留意见|另行请示|待用户(?:决定|选择)|交由用户(?:选择|拍板|定夺)|方案[甲乙丙]|选项\s*[ABC123]|二选一|分歧(?:暂|仍)存`)
)

// Result contains verified double-hash digests for a sealed artifact.
type Result struct {
	SHA256_16  string
	FullSHA256 string
	SizeBytes  int
}

// SealBytes appends the canonical Caliber-A path + sha256_16 footer.
func SealBytes(body []byte, declaredPath string) ([]byte, Result, error) {
	if bytes.ContainsRune(body, '\r') {
		return nil, Result{}, errors.New("CR characters forbidden in sealed artifact")
	}
	slashPath := filepath.ToSlash(declaredPath)
	if strings.TrimSpace(declaredPath) == "" || strings.ContainsAny(declaredPath, "\r\n") || path.Clean(slashPath) != slashPath {
		return nil, Result{}, errors.New("CR or LF characters forbidden in declared path")
	}
	for _, line := range bytes.Split(body, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("path:")) || bytes.HasPrefix(line, []byte("path=")) ||
			bytes.HasPrefix(line, []byte("sha256_16:")) || bytes.HasPrefix(line, []byte("sha256_16=")) {
			return nil, Result{}, errors.New("footer anchor inside sealed body")
		}
	}
	prefix := append([]byte(nil), bytes.TrimRight(body, "\n")...)
	prefix = append(prefix, '\n', '\n')
	prefix = append(prefix, []byte("path: "+declaredPath+"\n")...)
	sumPrefix := sha256.Sum256(prefix)
	sha16 := hex.EncodeToString(sumPrefix[:])[:16]
	out := append(prefix, []byte("\nsha256_16: "+sha16+"\n")...)
	if len(out) > MaxArtifactBytes {
		return nil, Result{}, fmt.Errorf("sealed artifact exceeds %d byte cap", MaxArtifactBytes)
	}
	fullSum := sha256.Sum256(out)
	return out, Result{
		SHA256_16:  sha16,
		FullSHA256: hex.EncodeToString(fullSum[:]),
		SizeBytes:  len(out),
	}, nil
}

// VerifyFileTwice opens target stepwise from root with O_NOFOLLOW twice and double-verifies digests.
func VerifyFileTwice(target, root string) (Result, error) {
	rootClean := filepath.Clean(root)
	targetClean := filepath.Clean(target)
	rel, err := filepath.Rel(rootClean, targetClean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return Result{}, fmt.Errorf("target outside trusted root: %s", target)
	}

	raw1, err := readFileStepwiseNoFollow(rootClean, rel)
	if err != nil {
		return Result{}, err
	}
	res1, err := VerifyCanonicalBytes(raw1, targetClean)
	if err != nil {
		return Result{}, err
	}
	raw2, err := readFileStepwiseNoFollow(rootClean, rel)
	if err != nil {
		return Result{}, err
	}
	if !bytes.Equal(raw1, raw2) {
		return Result{}, errors.New("artifact mutated between double-verification reads")
	}
	return res1, nil
}

// VerifyCanonicalBytes verifies the sole Caliber-A byte grammar by
// reconstructing the exact bytes that SealBytes would produce.
func VerifyCanonicalBytes(raw []byte, expectedPath string) (Result, error) {
	if len(raw) == 0 || len(raw) > MaxArtifactBytes || raw[len(raw)-1] != '\n' ||
		strings.TrimSpace(expectedPath) == "" || filepath.Clean(expectedPath) != expectedPath {
		return Result{}, errors.New("noncanonical sealed artifact")
	}
	anchor := []byte("\n\npath: " + expectedPath + "\n\nsha256_16: ")
	i := bytes.LastIndex(raw, anchor)
	if i < 0 {
		return Result{}, errors.New("missing canonical footer")
	}
	canonical, result, err := SealBytes(raw[:i], expectedPath)
	if err != nil || !bytes.Equal(canonical, raw) {
		return Result{}, errors.New("noncanonical sealed artifact")
	}
	return result, nil
}

func verifyRaw(raw []byte, expectedTarget string) (Result, error) {
	return VerifyCanonicalBytes(raw, expectedTarget)
}

// FindEvasionPhrases returns any matched evasion phrases as a semantic advisory lint.
func FindEvasionPhrases(text string) []string {
	return evasionRe.FindAllString(text, -1)
}

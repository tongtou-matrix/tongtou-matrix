package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const maxUpdateArchiveBytes = 64 << 20 // 64 MiB hard ceiling against decompression bombs

var semver3Re = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

type releaseArtifact struct {
	URL    string `json:"url"`
	CNURL  string `json:"cn_url,omitempty"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type releaseManifest struct {
	Schema       string                     `json:"schema"`
	Version      string                     `json:"version"`
	Channel      string                     `json:"channel"`
	PublishedAt  string                     `json:"published_at"`
	Artifacts    map[string]releaseArtifact `json:"artifacts"`
	SignatureHex string                     `json:"ed25519_sig_hex"`
}

func canonicalManifestBytes(m releaseManifest) []byte {
	var b strings.Builder
	b.WriteString("tongtou-release-v1\n")
	b.WriteString("version=" + strings.TrimSpace(m.Version) + "\n")
	b.WriteString("channel=" + strings.TrimSpace(m.Channel) + "\n")
	b.WriteString("published_at=" + strings.TrimSpace(m.PublishedAt) + "\n")
	keys := make([]string, 0, len(m.Artifacts))
	for k := range m.Artifacts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := m.Artifacts[k]
		fmt.Fprintf(&b, "artifact=%s|%s|%d|%s|%s\n",
			k, strings.ToLower(strings.TrimSpace(a.SHA256)), a.Size, strings.TrimSpace(a.URL), strings.TrimSpace(a.CNURL))
	}
	return []byte(b.String())
}

func verifyReleaseManifest(m releaseManifest, pubKeyHex string) error {
	if m.Schema != "tongtou-release-v1" {
		return errors.New("ERR_UPDATE_SCHEMA: unsupported release manifest schema")
	}
	if !semver3Re.MatchString(strings.TrimSpace(m.Version)) {
		return fmt.Errorf("ERR_UPDATE_VERSION: invalid 3-digit version %q", m.Version)
	}
	if len(m.Artifacts) == 0 {
		return errors.New("ERR_UPDATE_EMPTY: manifest contains no platform artifacts")
	}
	pubRaw, err := hex.DecodeString(strings.TrimSpace(pubKeyHex))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return errors.New("ERR_UPDATE_NO_TRUST_ANCHOR: official Ed25519 release public key not configured")
	}
	sigRaw, err := hex.DecodeString(strings.TrimSpace(m.SignatureHex))
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return errors.New("ERR_UPDATE_SIGNATURE_INVALID: malformed Ed25519 signature")
	}
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), canonicalManifestBytes(m), sigRaw) {
		return errors.New("ERR_UPDATE_SIGNATURE_INVALID: Ed25519 signature verification failed (mirror tampering blocked)")
	}
	return nil
}

func signReleaseManifest(m *releaseManifest, priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return errors.New("invalid Ed25519 private key length")
	}
	for _, a := range m.Artifacts {
		if err := seal.ValidateReleaseURLs(a.URL, a.CNURL); err != nil {
			return err
		}
	}
	if m.Schema == "" {
		m.Schema = "tongtou-release-v1"
	}
	sig := ed25519.Sign(priv, canonicalManifestBytes(*m))
	m.SignatureHex = hex.EncodeToString(sig)
	return nil
}

// compareSemVer3 compares two X.Y.Z numeric versions (-1 if a<b, 0 if a==b, +1 if a>b).
func compareSemVer3(a, b string) int {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexByte(v, '-'); idx > 0 {
			v = v[:idx]
		}
		m := semver3Re.FindStringSubmatch(v)
		if len(m) != 4 {
			return [3]int{0, 0, 0}
		}
		x, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		z, _ := strconv.Atoi(m[3])
		return [3]int{x, y, z}
	}
	pa, pb := parse(a), parse(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func verifyArtifactDigest(raw []byte, expectedSHA256 string, expectedSize int64) error {
	if expectedSize > 0 && int64(len(raw)) != expectedSize {
		return fmt.Errorf("ERR_UPDATE_SIZE_MISMATCH: got %d bytes, expected %d", len(raw), expectedSize)
	}
	sum := sha256.Sum256(raw)
	gotHex := hex.EncodeToString(sum[:])
	if !strings.EqualFold(gotHex, strings.TrimSpace(expectedSHA256)) {
		return fmt.Errorf("ERR_UPDATE_SHA256_MISMATCH: got %s, expected %s", gotHex, expectedSHA256)
	}
	return nil
}

func extractBinaryFromArchiveOrRaw(payload []byte, targetBinName string) ([]byte, error) {
	if len(payload) < 4 {
		return nil, errors.New("downloaded payload is empty")
	}
	// Gzip magic bytes: 0x1f 0x8b
	if payload[0] == 0x1f && payload[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("invalid gzip archive: %w", err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("corrupt tar entry: %w", err)
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			base := filepath.Base(hdr.Name)
			if base == targetBinName || base == targetBinName+".exe" {
				if hdr.Size <= 0 || hdr.Size > maxUpdateArchiveBytes {
					return nil, errors.New("archive binary exceeds 64 MiB safety limit")
				}
				binBytes, rerr := io.ReadAll(io.LimitReader(tr, maxUpdateArchiveBytes+1))
				if rerr != nil || int64(len(binBytes)) > maxUpdateArchiveBytes {
					return nil, errors.New("failed reading binary from archive")
				}
				return binBytes, nil
			}
		}
		return nil, fmt.Errorf("binary %q not found inside tar.gz archive", targetBinName)
	}
	return payload, nil
}

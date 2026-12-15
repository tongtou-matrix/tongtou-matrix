package transcript

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var ErrCipherAuthFailed = errors.New("transcript cipher authentication failed")

type Cipher interface {
	Encrypt(sessionID string, seq uint64, plaintext []byte) ([]byte, error)
	Decrypt(sessionID string, seq uint64, ciphertext []byte) ([]byte, error)
	Encrypted() bool
}
type Mode string

const (
	ModeFull    Mode = "full"
	ModeSummary Mode = "summary"
	ModeNone    Mode = "none"
)

func validMode(m Mode) bool { return m == ModeFull || m == ModeSummary || m == ModeNone }

type Options struct {
	StateDir string
	// Subdir selects the workbench layout. Empty keeps the original "transcripts" layout.
	Subdir                             string
	MaxSessionBytes, MaxWorkspaceBytes int64
	RetentionDays                      int
	Cipher                             Cipher
	AllowPlaintext                     bool
}
type Store struct{ opts Options }
type TurnHandle struct{ UserModeSnapshot Mode }
type AppendInput struct {
	SessionID, RawInput, RawOutput string
	DeclaredDataClass              protocol.DataClass
	WorkspaceForceNone, Incomplete bool
}
type AppendResult struct {
	Persisted     bool
	EffectiveMode Mode
	Seq           uint64
}
type Record struct {
	SessionID     string `json:"session_id"`
	Seq           uint64 `json:"seq"`
	CreatedAtUnix int64  `json:"created_at_unix"`
	Mode          Mode   `json:"mode"`
	Preview       string `json:"preview"`
	Content       string `json:"content"`
	Incomplete    bool   `json:"incomplete"`
	Encrypted     bool   `json:"encrypted"`
}
type EntrySummary struct {
	SessionID     string `json:"session_id"`
	Seq           uint64 `json:"seq"`
	Preview       string `json:"preview"`
	Incomplete    bool   `json:"incomplete"`
	CreatedAtUnix int64  `json:"created_at_unix"`
}
type Summary struct {
	ConfiguredMode   Mode           `json:"configured_mode"`
	EffectiveMode    Mode           `json:"effective_mode"`
	ForcedNoneReason string         `json:"forced_none_reason,omitempty"`
	HistoryPresent   bool           `json:"history_present"`
	SessionCount     int            `json:"session_count"`
	TotalBytes       int64          `json:"total_bytes"`
	CapBytes         int64          `json:"cap_bytes"`
	CapReached       bool           `json:"cap_reached"`
	RetentionBlocked bool           `json:"retention_blocked"`
	Encrypted        bool           `json:"encrypted"`
	QuarantinedCount int            `json:"quarantined_count,omitempty"`
	StatusNotice     string         `json:"status_notice,omitempty"`
	RecentEntries    []EntrySummary `json:"recent_entries,omitempty"`
}
type PurgeOptions struct {
	SessionID, ExpectedScopeDigest string
	Confirm                        bool
}
type PurgeTarget struct {
	SessionID string `json:"session_id"`
	Count     int    `json:"count"`
	Bytes     int64  `json:"bytes"`
}
type PurgePreviewResult struct {
	Targets     []PurgeTarget `json:"targets"`
	ScopeDigest string        `json:"scope_digest"`
}
type PurgeResult struct {
	Deleted int    `json:"deleted"`
	Notice  string `json:"notice"`
}
type configJSON struct {
	Mode           Mode   `json:"mode"`
	ForceNone      bool   `json:"force_none,omitempty"`
	LastDropNotice string `json:"last_drop_notice,omitempty"`
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func validID(s string) bool       { return safeID.MatchString(s) && s != "." && s != ".." }
func validFilename(s string) bool { return validID(s) && !strings.HasPrefix(s, ".") }

type NoopCipher struct{}

func (NoopCipher) Encrypt(_ string, _ uint64, b []byte) ([]byte, error) { return bytes.Clone(b), nil }
func (NoopCipher) Decrypt(_ string, _ uint64, b []byte) ([]byte, error) { return bytes.Clone(b), nil }
func (NoopCipher) Encrypted() bool                                      { return false }

type AEADCipher struct{ aead cipher.AEAD }

func NewAEADCipher(key []byte) (*AEADCipher, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("AES-256-GCM requires 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	a, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &AEADCipher{aead: a}, nil
}
func (c *AEADCipher) Encrypted() bool         { return true }
func aad(sessionID string, seq uint64) []byte { return []byte(fmt.Sprintf("%s|%d", sessionID, seq)) }
func (c *AEADCipher) Encrypt(sessionID string, seq uint64, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return c.aead.Seal(nonce, nonce, plaintext, aad(sessionID, seq)), nil
}
func (c *AEADCipher) Decrypt(sessionID string, seq uint64, ciphertext []byte) ([]byte, error) {
	n := c.aead.NonceSize()
	if len(ciphertext) < n {
		return nil, ErrCipherAuthFailed
	}
	plaintext, err := c.aead.Open(nil, ciphertext[:n], ciphertext[n:], aad(sessionID, seq))
	if err != nil {
		return nil, ErrCipherAuthFailed
	}
	return plaintext, nil
}

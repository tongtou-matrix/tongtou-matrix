package redact

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestV0110_RedactSecretsPathsAndP3FailClosed(t *testing.T) {
	if got := ClassifyFragments([]string{"ordinary"}, []protocol.DataClass{protocol.DataClassP1, protocol.DataClassP2}); got != protocol.DataClassP2 {
		t.Fatalf("highest declared class: %s", got)
	}
	privateKey := "-----BEGIN RSA PRIVATE " + "KEY-----\nABC\n-----END RSA PRIVATE KEY-----"
	for name, fragments := range map[string][]string{
		"split private key": {"prefix -----BEGIN RSA PRIVATE ", "KEY-----\nABC\n-----END RSA PRIVATE KEY-----"},
		"split keychain":    {"file .keychain", "-db"},
		"explicit P3":       {"classification ", "P3"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ClassifyFragments(fragments, []protocol.DataClass{protocol.DataClassP0}); got != protocol.DataClassP3 {
				t.Fatalf("sensitive raw input downgraded to %s", got)
			}
		})
	}
	secret := "sk-" + "test0123456789abcdef0123"
	path := "/Users/" + "alice/secret"
	input := map[string]any{"content": privateKey + " " + secret + " " + path + " Bearer abcdefgh1234", "token": "samplevalue"}
	wire, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	clean, err := RedactFinalBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"PRIVATE KEY", secret, path, "abcdefgh1234", "samplevalue"} {
		if strings.Contains(string(clean), forbidden) {
			t.Fatalf("secret survived redaction: %q", forbidden)
		}
	}
	if err := VerifyCleanFinalBytes(clean); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, raw string }{
		{"github token", "ghp_" + "test0123456789abcdef012345"},
		{"AWS access ID", "AK" + "IAABCDEFGHIJKLMNOP"},
		{"JWT", "eyJ" + "hbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghi"},
		{"Cookie header", "Cookie: session=abc123456789"},
		{"Set-Cookie header", "Set-Cookie: session=abc123456789"},
		{"Authorization header", "Authorization: Basic abc123456789"},
		{"Windows home", "C:" + `\` + "Users" + `\` + "Alice" + `\` + "secret.txt"},
		{"Unix home", "/home/" + "alice/secret.txt"},
		{"Keychain", "login." + "keychain-db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := json.Marshal(map[string]string{"content": tc.raw})
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyCleanFinalBytes(encoded); !errors.Is(err, ErrRedactionFailed) {
				t.Fatalf("raw secret passed final scan: %v", err)
			}
			clean, err := RedactFinalBytes(encoded)
			if err != nil || strings.Contains(string(clean), tc.raw) {
				t.Fatalf("secret survived redaction: %s %v", clean, err)
			}
			if err := VerifyCleanFinalBytes(clean); err != nil {
				t.Fatalf("redacted wire rejected: %v", err)
			}
		})
	}
	encoded := []byte(`{"content":"\u0073\u006b-` + "test0123456789abcdef0123" + `"}`)
	if err := VerifyCleanFinalBytes(encoded); !errors.Is(err, ErrRedactionFailed) {
		t.Fatalf("escaped secret bypassed final check: %v", err)
	}
	if err := VerifyCleanFinalBytes([]byte(`{"token":"plain-secret"}`)); !errors.Is(err, ErrRedactionFailed) {
		t.Fatalf("credential key bypassed final check: %v", err)
	}
	if _, err := RedactFinalBytes([]byte(`{"broken":`)); !errors.Is(err, ErrRedactionFailed) {
		t.Fatalf("malformed wire accepted: %v", err)
	}
	if out, err := redactFinalBytesWithVerifier([]byte(`{"content":"safe"}`), func([]byte) error {
		return errors.New("injected residual scanner failure")
	}); out != nil || !errors.Is(err, ErrRedactionFailed) {
		t.Fatalf("scanner failure returned writeable bytes: %q %v", out, err)
	}
}

func TestV0110_RedactDeterministicSummaryNoModelCall(t *testing.T) {
	secret := "ghp_" + "test0123456789abcdef012345"
	raw := "objective: ship local view\ndecision: keep audit separate\ntodo: verify next pass\npath: ./docs/plan.md\nhash: abcdef0123456789abcdef0123456789abcdef01\nerror_code: ERR_004\nreference_id: REF_42\nfree-form unrelated paragraph " + secret
	one := ExtractDeterministicSummary(raw)
	two := ExtractDeterministicSummary(raw)
	if one != two || one == "" {
		t.Fatalf("summary not deterministic: %q / %q", one, two)
	}
	for _, label := range []string{"objective:", "decision:", "todo:", "path:", "hash:", "error_code:", "reference_id:"} {
		if !strings.Contains(one, label) {
			t.Fatalf("missing summary fact %q: %q", label, one)
		}
	}
	if strings.Contains(one, "unrelated paragraph") || strings.Contains(one, secret) {
		t.Fatalf("summary retained unrelated or secret content: %q", one)
	}
	if err := VerifyCleanFinalBytes([]byte(one)); err != nil {
		t.Fatal(err)
	}
}

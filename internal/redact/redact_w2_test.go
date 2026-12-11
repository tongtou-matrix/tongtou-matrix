package redact

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestRedact_DupKeyUnicodeEscapeNewTokensAndMarkdownBrackets(t *testing.T) {
	for _, raw := range []string{
		`{"token":"safe","TOKEN":"hidden"}`,
		`{"to\u006ben":"safe","token":"hidden"}`,
		`{"outer":{"a":1,"A":2}}`,
	} {
		if _, err := RedactFinalBytes([]byte(raw)); !errors.Is(err, ErrRedactionFailed) {
			t.Errorf("duplicate key accepted: %s: %v", raw, err)
		}
		if err := VerifyCleanFinalBytes([]byte(raw)); !errors.Is(err, ErrRedactionFailed) {
			t.Errorf("duplicate key verified: %s: %v", raw, err)
		}
	}
	for _, token := range []string{"sk-ant-abc123456789", "sk-proj-abc123456789", "xai-abc123456789", "AIzaABCDEF123456789", "gho_abc123456789", "ghu_abc123456789", "ghs_abc123456789", "github_pat_abc123456789", "npm_abc123456789", "pypi-abc123456789"} {
		t.Run(token[:3], func(t *testing.T) {
			plain := "[credential](https://user:" + token + "@example.com/x)"
			clean, err := RedactPlainText(plain)
			if err != nil || strings.Contains(clean, token) {
				t.Fatalf("token survived plain text: %q %v", clean, err)
			}
			if err := VerifyCleanPlainText(token); !errors.Is(err, ErrRedactionFailed) {
				t.Fatalf("token verified: %v", err)
			}
		})
	}
	if got, err := RedactPlainText("[SEC-01] check ok"); err != nil || got != "[SEC-01] check ok" {
		t.Fatalf("Markdown bracket rejected: %q %v", got, err)
	}
	clean, err := RedactFinalBytes([]byte(`{"count":9007199254740993}`))
	if err != nil || !bytes.Contains(clean, []byte(`9007199254740993`)) {
		t.Fatalf("large integer changed: %s %v", clean, err)
	}
}

func TestW2R2_JSONNDJSONEscapedP3FailsClosed(t *testing.T) {
	for _, raw := range []string{
		`{"level":"\u00503"}`,
		`"\u00503"`,
		`{"tag":"core_\u00703"}`,
		"{\"safe\":1}\n{\"level\":\"\\u00503\"}\n",
		"{\"safe\":1}\n\"\\u00503\"\n",
		`{"a":1,"A":2}`,
	} {
		if got := ClassifyFragments([]string{raw}, nil); got != protocol.DataClassP3 {
			t.Errorf("P3 or malformed JSON downgraded: %q => %s", raw, got)
		}
	}
	for _, raw := range []string{`{"safe":1,"Safe":2}`, "{\"ok\":1}\n{\"tag\":\"core_\\u00703\"}\n"} {
		if !HasCoreP3Marker([]byte(raw)) {
			t.Errorf("core marker or malformed JSON missed: %q", raw)
		}
	}
}

func TestW2V3_MixedTextJSONLinesFailClosed(t *testing.T) {
	for _, raw := range []string{
		"[SEC-01] ok\n{\"note\":\"\\u0073k-ant-abc123456789\"}",
		"[SEC-01] ok\n{\"safe\":1,\"Safe\":2}",
		"[SEC-01] ok\n{\"level\":\"\\u00503\"}",
		"note:\n{\"tag\":\"core_\\u00703\"}",
		"[SEC-01] ok {\"level\":\"\\u00503\"}",
		"[SEC-01] ok {\"note\":\"\\u0073k-ant-abc123456789\"}",
		"note:\r{\"level\":\"\\u00503\"}",
	} {
		if err := VerifyCleanMixedText([]byte(raw)); err == nil {
			t.Errorf("mixed JSON accepted: %q", raw)
		}
		if strings.Contains(raw, "level") || strings.Contains(raw, "tag") {
			if got := ClassifyFragments([]string{raw}, nil); got != protocol.DataClassP3 {
				t.Errorf("mixed P3 missed: %q", raw)
			}
		}
	}
	if err := VerifyCleanMixedText([]byte("[SEC-01] ok\n{\"ok\":1}")); err != nil {
		t.Fatalf("clean mixed text rejected: %v", err)
	}
	if err := VerifyCleanMixedText([]byte("[SEC-01] ok [docs](https://example.com/x) {plain}")); err != nil {
		t.Fatalf("ordinary Markdown rejected: %v", err)
	}
}

func TestRedactEnvelopeSummary_MultilineSecretAndControls(t *testing.T) {
	secret := "sk-" + "test0123456789abcdef0123"
	got, err := RedactEnvelopeSummary("objective: local transcript\ndecision: preserve audit\nsecret: " + secret)
	if err != nil || strings.Contains(got, secret) || strings.ContainsAny(got, "\r\n\t") || !strings.Contains(got, "decision: preserve audit") {
		t.Fatalf("unsafe normalized summary: %q %v", got, err)
	}
	if got, err := RedactEnvelopeSummary("safe\x00\x7fsecret"); err != nil || got != "safe secret" {
		t.Fatalf("embedded controls not normalized: %q %v", got, err)
	}
	if _, err := RedactEnvelopeSummary("\x00\x7f\n\t"); !errors.Is(err, ErrRedactionFailed) {
		t.Fatalf("empty normalized summary accepted: %v", err)
	}
}

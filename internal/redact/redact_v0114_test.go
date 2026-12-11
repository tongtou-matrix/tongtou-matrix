package redact

import (
	"strings"
	"testing"
)

func TestV0114_RedactBypassAndPlainTextBracketSafe(t *testing.T) {
	secret := "sample" + "SecretValue"
	for _, raw := range []string{
		`"api_key":"` + secret + `"`, "password=[REDACTED]" + secret,
		`"access_token":"` + secret + `"`, `"refresh_token":"` + secret + `"`,
		`"client_secret":"` + secret + `"`, `"private_key":"` + secret + `"`,
		`"db_password":"` + secret + `"`,
		"password=hunter2[REDACTED]", "password=\"hunter2[REDACTED]\"",
		"token='sk_live[REDACTED]'", "db_password=secret123", "access_token=tok123",
	} {
		if err := VerifyCleanPlainText(raw); err == nil {
			t.Fatalf("bypass accepted: %q", raw)
		}
		if err := VerifyCleanFinalBytes([]byte(raw)); err == nil {
			t.Fatalf("final wire bypass accepted: %q", raw)
		}
		clean, err := RedactPlainText(raw)
		if err != nil || strings.Contains(clean, secret) {
			t.Fatalf("secret survived: %q %v", clean, err)
		}
	}
	for _, raw := range []string{"password=[REDACTED]", "password='[REDACTED]'", "token=\"[REDACTED]\""} {
		if err := VerifyCleanPlainText(raw); err != nil {
			t.Fatalf("exact placeholder rejected: %q %v", raw, err)
		}
	}
	for _, raw := range []string{"[SEC-01] check ok", "{SEC-01} check ok"} {
		clean, err := RedactPlainText(raw)
		if err != nil || clean != raw || VerifyCleanPlainText(clean) != nil {
			t.Fatalf("prose rejected: %q %v", clean, err)
		}
		if _, err := RedactFinalBytes([]byte(raw)); err == nil {
			t.Fatal("JSON wire contract weakened")
		}
	}
}

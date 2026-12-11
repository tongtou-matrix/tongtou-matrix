package redact

import "testing"

func TestV0115_QuotedSecretRequiresExactPlaceholder(t *testing.T) {
	for _, raw := range []string{
		`"password":"hunter2[REDACTED]"`,
		`"token":"sk_live[REDACTED]"`,
		`"db_password":"secret[REDACTED]"`,
	} {
		if VerifyCleanPlainText(raw) == nil || VerifyCleanFinalBytes([]byte(raw)) == nil {
			t.Fatalf("quoted secret bypass accepted: %q", raw)
		}
	}
	for _, raw := range []string{`"password":"[REDACTED]"`, `"token":"[REDACTED]"`} {
		if err := VerifyCleanPlainText(raw); err != nil {
			t.Fatalf("exact placeholder rejected: %v", err)
		}
	}
}

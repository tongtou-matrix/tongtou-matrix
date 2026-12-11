package redact

import (
	"strings"
	"unicode"
)

// RedactEnvelopeSummary converts a human multiline brief to one safe protocol
// field. The raw brief can still be retained by the separate transcript path.
func RedactEnvelopeSummary(raw string) (string, error) {
	clean, err := RedactPlainText(raw)
	if err != nil {
		return "", err
	}
	clean = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, clean)
	clean = strings.Join(strings.Fields(clean), " ")
	if clean == "" {
		return "", ErrRedactionFailed
	}
	if err := VerifyCleanPlainText(clean); err != nil {
		return "", err
	}
	return clean, nil
}

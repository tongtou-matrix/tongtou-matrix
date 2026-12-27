package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	maxCLIDetail = 1600 // fit the web error detail limit including the CLI prefix
	maxCLIPlain  = 2048
)

var cliDiagnosticURL = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)

type cliDiagnostics struct {
	frame string
	plain string
}

// Never present a partial sign-in link as usable. Prefer a complete URL over
// a long preamble, but only after applying the normal secret and path filters.
func cliDiagnosticText(raw string, limit int) string {
	clean := strings.TrimSpace(redact.RedactCrashText(stripANSI(raw)))
	clean = strings.ToValidUTF8(clean, "\uFFFD")
	if len(clean) <= limit {
		return clean
	}
	if link := cliDiagnosticURL.FindString(clean); link != "" {
		if len(link) > limit {
			return "URL too long to display safely; sign in directly with the CLI"
		}
		return strings.Clone(link)
	}
	for !utf8.RuneStart(clean[limit]) {
		limit--
	}
	return strings.Clone(clean[:limit])
}

func (d *cliDiagnostics) notePlain(line string) {
	if len(d.plain) >= maxCLIPlain && !cliDiagnosticURL.MatchString(line) {
		return
	}
	msg := cliDiagnosticText(line, maxCLIPlain)
	if msg == "" {
		return
	}
	d.plain = cliDiagnosticText(d.plain+"\n"+msg, maxCLIPlain)
}

func (d *cliDiagnostics) detail(stderr string) string {
	// drainOwned retains only the first 8192 bytes. An unterminated URL
	// at that boundary could have been cut even if it fits the display.
	if len(stderr) >= 8192 {
		if i := strings.LastIndexAny(stderr, " \t\r\n"); cliDiagnosticURL.MatchString(stderr[i+1:]) {
			stderr = "Incomplete URL; sign in directly with the CLI"
		}
	}
	return cliDiagnosticText(firstNonEmpty(d.frame, stripANSI(stderr), d.plain), maxCLIDetail)
}

// Decode only diagnostic fields. Never serialize a raw tool frame as an error.
func cliFailureFrame(line string) string {
	var fields map[string]any
	if json.Unmarshal([]byte(line), &fields) != nil {
		return ""
	}
	for _, key := range []string{"error", "message", "detail", "data"} {
		var msg string
		switch v := fields[key].(type) {
		case string:
			msg = v
		case map[string]any:
			msg = strParam(v, "message", "detail", "error")
		}
		if clean := cliDiagnosticText(msg, maxCLIDetail); clean != "" {
			return clean
		}
	}
	return ""
}

// Package redact classifies raw transcript fragments and sanitizes final wire bytes.
package redact

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var ErrRedactionFailed = errors.New("redaction verification failed")

var (
	pemBlock       = regexp.MustCompile(`(?is)-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY-----.*?-----END (?:RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY-----`)
	pemHead        = regexp.MustCompile(`(?i)-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY-----`)
	keychain       = regexp.MustCompile(`(?i)[^\s"']*\.keychain-db`)
	p3Mark         = regexp.MustCompile(`(?i)\b(?:P3|core_p3)\b`)
	coreP3Mark     = regexp.MustCompile(`(?i)\bcore_p3\b`)
	apiToken       = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{8,}|sk_live_[a-z0-9_-]{8,}|rk_[a-z0-9_-]{8,}|ya29\.[a-z0-9._-]{12,}|xai-[a-z0-9_-]{8,}|AIza[a-z0-9_-]{8,}|(?:ghp|gho|ghu|ghs|ghr)_[a-z0-9_]{8,}|github_pat_[a-z0-9_]{8,}|glpat-[a-z0-9_-]{8,}|npm_[a-z0-9_]{8,}|pypi-[a-z0-9_-]{8,}|(?:AKIA|ASIA)[A-Z0-9]{16}|xox[bpas]-[a-z0-9-]{8,})\b`)
	jwt            = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	authLine       = regexp.MustCompile(`(?i)\b(?:Authorization|Proxy-Authorization|Cookie|Set-Cookie)\s*:\s*[^\r\n,}]+`)
	bearer         = regexp.MustCompile(`(?i)\bBearer\s+[a-z0-9._~+/-]{4,}={0,2}`)
	secretKV       = regexp.MustCompile(`(?i)\b(?:[a-z0-9_]*?(?:api[_-]?key|access[_-]?key|secret[_-]?access[_-]?key|access_token|refresh_token|client_secret|private_key|db_password|passw(?:or)?d|secret|token))\b\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s"',;}]+)`)
	secretQuotedKV = regexp.MustCompile(`(?i)"(?:[a-z0-9_]*?(?:api[_-]?key|access[_-]?key|secret[_-]?access[_-]?key|access_token|refresh_token|client_secret|private_key|db_password|passw(?:or)?d|secret|token))"\s*:\s*"[^"]+"`)
	secretJSONKey  = regexp.MustCompile(`(?i)^(?:api[_-]?key|access_token|refresh_token|client_secret|private_key|db_password|token|secret|password|authorization|cookie|set-cookie)$`)
	unixHome       = regexp.MustCompile(`(?i)/(?:Users|home)/[^\s"',;)}\]]+`)
	winHome        = regexp.MustCompile(`(?i)\b[A-Z]:\\Users\\[^\s"',;)}\]]+`)
	tildeHome      = regexp.MustCompile(`(?i)~/(?:\.ssh|\.aws|\.gnupg)(?:/[^\s"',;)}\]]*)?`)
	allTildeHome   = regexp.MustCompile(`~/(?:[^\s"',;)}\]]+)`)
	urlUserInfo    = regexp.MustCompile(`(?i)(?:https?|postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis)://[^\s/@:]+:[^\s/@]+@`)
	kbPath         = regexp.MustCompile(`(?i)\bkb/[^\s"',;)}\]]+`)
	crashUnixPath  = regexp.MustCompile(`(^|[\s(="':])/(?:[^\s:/"']+/)*[^\s:/"']+`)
	crashWinPath   = regexp.MustCompile(`[A-Za-z]:\\(?:[^\s\\:]+\\)*[^\s\\:]+`)
	// The summary accepts only labeled, auditable facts and a short closed set of IDs.
	summaryLine = regexp.MustCompile(`(?i)^\s*(?:目标|objective|goal|决定|decision|待办|todo|next|路径|path|hash|sha256|错误码|error(?:_code)?|引用|ref(?:erence)?(?:_id)?)\s*[:：=]\s*(.+)$`)
	shaID       = regexp.MustCompile(`(?i)\b[0-9a-f]{40,64}\b`)
	errID       = regexp.MustCompile(`\b[A-Z][A-Z0-9_]{3,}\b`)
)

func classRank(c protocol.DataClass) int {
	switch c {
	case protocol.DataClassP3:
		return 3
	case protocol.DataClassP2:
		return 2
	case protocol.DataClassP1:
		return 1
	default:
		return 0
	}
}

// ClassifyFragments joins the unabridged raw input before scanning so a split
// private key or sensitive marker cannot disappear during summarization.
func ClassifyFragments(fragments []string, declaredClasses []protocol.DataClass) protocol.DataClass {
	level := protocol.DataClassP0
	for _, declared := range declaredClasses {
		if classRank(declared) > classRank(level) {
			level = declared
		}
	}
	raw := strings.Join(fragments, "")
	if pemBlock.MatchString(raw) || pemHead.MatchString(raw) || keychain.MatchString(raw) || p3Mark.MatchString(raw) {
		return protocol.DataClassP3
	}
	if inspectStructured([]byte(raw), func(v any) bool {
		return walkJSONStrings(v, func(s string) bool { return p3Mark.MatchString(s) || hasSensitive(s) })
	}) {
		return protocol.DataClassP3
	}
	return level
}

// HasCrashForbiddenP3Marker checks raw crash fragments before sanitization.
// PEM material is sanitized by the crash path and checked again on final wire.
func HasCrashForbiddenP3Marker(fragments []string) bool {
	raw := strings.Join(fragments, "")
	return p3Mark.MatchString(raw) || keychain.MatchString(raw)
}

// HasCoreP3Marker flags the internal marker in both wire and decoded JSON.
func HasCoreP3Marker(raw []byte) bool {
	if coreP3Mark.Match(raw) {
		return true
	}
	return inspectStructured(raw, hasCoreP3Value)
}

func hasCoreP3Value(v any) bool {
	switch value := v.(type) {
	case string:
		return coreP3Mark.MatchString(value)
	case []any:
		for _, item := range value {
			if hasCoreP3Value(item) {
				return true
			}
		}
	case map[string]any:
		for key, item := range value {
			if coreP3Mark.MatchString(key) || hasCoreP3Value(item) {
				return true
			}
		}
	}
	return false
}

// ExtractDeterministicSummary performs no network or model call. It keeps only
// explicitly labeled facts and bounded hashes/error identifiers.
func ExtractDeterministicSummary(raw string) string {
	var facts []string
	for _, line := range strings.Split(raw, "\n") {
		if m := summaryLine.FindStringSubmatch(line); len(m) == 2 {
			value := strings.TrimSpace(m[1])
			runes := []rune(value)
			if len(runes) > 240 {
				value = string(runes[:240])
			}
			facts = append(facts, strings.TrimSpace(line[:strings.IndexAny(line, ":：=")])+": "+value)
		}
		if len(facts) >= 16 {
			break
		}
	}
	if len(facts) == 0 {
		if hash := shaID.FindString(raw); hash != "" {
			facts = append(facts, "hash: "+hash)
		} else if code := errID.FindString(raw); code != "" {
			facts = append(facts, "error_code: "+code)
		}
	}
	text := strings.Join(facts, "; ")
	clean, err := RedactFinalBytes([]byte(text))
	if err != nil {
		return "[REDACTED]"
	}
	return string(clean)
}

func redactString(s string) string {
	for _, pattern := range []*regexp.Regexp{pemBlock, pemHead, keychain, coreP3Mark, authLine, bearer, apiToken, jwt, secretKV, secretQuotedKV, urlUserInfo, unixHome, winHome, tildeHome, allTildeHome, kbPath} {
		s = pattern.ReplaceAllString(s, "[REDACTED]")
	}
	return s
}

// RedactCrashText retains the crash preview's stricter absolute-path policy
// while sharing the same secret patterns and final-byte verifier.
func RedactCrashText(s string) string {
	s = crashWinPath.ReplaceAllString(s, "[PATH]")
	s = crashUnixPath.ReplaceAllString(s, "${1}[PATH]")
	s = urlUserInfo.ReplaceAllString(s, "[REDACTED]")
	s = allTildeHome.ReplaceAllString(s, "[PATH]")
	return redactString(s)
}

// RedactPlainText treats prose as prose even when it begins with JSON punctuation.
func RedactPlainText(s string) (string, error) {
	clean := redactString(s)
	if err := VerifyCleanPlainText(clean); err != nil {
		return "", err
	}
	return clean, nil
}

func VerifyCleanPlainText(s string) error {
	if hasSensitive(s) {
		return ErrRedactionFailed
	}
	return nil
}

func redactJSON(v any) any {
	switch x := v.(type) {
	case string:
		return redactString(x)
	case []any:
		for i := range x {
			x[i] = redactJSON(x[i])
		}
	case map[string]any:
		for k, value := range x {
			if secretJSONKey.MatchString(k) {
				x[k] = "[REDACTED]"
			} else {
				x[k] = redactJSON(value)
			}
		}
	}
	return v
}

// RedactFinalBytes sanitizes serialized JSON or NDJSON string fields, then
// independently verifies both wire and unescaped values before returning.
func RedactFinalBytes(wire []byte) ([]byte, error) {
	return redactFinalBytesWithVerifier(wire, VerifyCleanFinalBytes)
}

// The injected verifier is scoped to one call, so tests can prove fail-closed
// behavior without a mutable package-level hook or cross-test interference.
func redactFinalBytesWithVerifier(wire []byte, verify func([]byte) error) ([]byte, error) {
	var value any
	var out []byte
	trimmed := bytes.TrimSpace(wire)
	if json.Valid(wire) {
		var err error
		if value, err = parseStrictJSON(wire); err != nil {
			return nil, ErrRedactionFailed
		}
		out, _ = json.Marshal(redactJSON(value))
	} else if bytes.Contains(wire, []byte("\n")) {
		lines := bytes.Split(bytes.TrimSuffix(wire, []byte("\n")), []byte("\n"))
		validNDJSON := len(lines) > 0
		for _, line := range lines {
			validNDJSON = validNDJSON && json.Valid(line)
		}
		if validNDJSON {
			var clean [][]byte
			for _, line := range lines {
				var item any
				var err error
				if item, err = parseStrictJSON(line); err != nil {
					return nil, ErrRedactionFailed
				}
				encoded, _ := json.Marshal(redactJSON(item))
				clean = append(clean, encoded)
			}
			out = append(bytes.Join(clean, []byte("\n")), '\n')
		} else if len(trimmed) != 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			return nil, ErrRedactionFailed
		} else {
			out = []byte(redactString(string(wire)))
		}
	} else if len(trimmed) != 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		return nil, ErrRedactionFailed
	} else {
		out = []byte(redactString(string(wire)))
	}
	if err := verify(out); err != nil {
		return nil, ErrRedactionFailed
	}
	return out, nil
}

func hasSensitive(text string) bool {
	for _, pattern := range []*regexp.Regexp{pemBlock, pemHead, keychain, coreP3Mark, authLine, bearer, apiToken, jwt, urlUserInfo, unixHome, winHome, tildeHome, allTildeHome, kbPath} {
		if pattern.MatchString(text) {
			return true
		}
	}
	for _, match := range secretQuotedKV.FindAllString(text, -1) {
		sep := strings.IndexByte(match, ':')
		if sep < 0 || strings.Trim(strings.TrimSpace(match[sep+1:]), `"`) != "[REDACTED]" {
			return true
		}
	}
	for _, match := range secretKV.FindAllString(text, -1) {
		sep := strings.IndexAny(match, ":=")
		if sep < 0 {
			return true
		}
		val := strings.TrimSpace(match[sep+1:])
		if len(val) >= 2 && (val[0] == '"' && val[len(val)-1] == '"' || val[0] == '\'' && val[len(val)-1] == '\'') {
			val = val[1 : len(val)-1]
		}
		if val != "[REDACTED]" {
			return true
		}
	}
	return false
}

func verifyJSON(v any) error {
	switch x := v.(type) {
	case string:
		if hasSensitive(x) {
			return ErrRedactionFailed
		}
	case []any:
		for _, item := range x {
			if err := verifyJSON(item); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, item := range x {
			if hasSensitive(k) {
				return ErrRedactionFailed
			}
			if secretJSONKey.MatchString(k) && item != "[REDACTED]" {
				return ErrRedactionFailed
			}
			if err := verifyJSON(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// VerifyCleanFinalBytes rejects secrets in raw wire bytes and in every JSON
// string field after escape and Unicode decoding. It never writes output.
func VerifyCleanFinalBytes(wire []byte) error {
	if hasSensitive(string(wire)) {
		return ErrRedactionFailed
	}
	trimmed := bytes.TrimSpace(wire)
	if json.Valid(wire) {
		var value any
		var err error
		if value, err = parseStrictJSON(wire); err != nil {
			return ErrRedactionFailed
		}
		return verifyJSON(value)
	}
	if len(trimmed) != 0 && (trimmed[0] == '{' || trimmed[0] == '[') && !bytes.Contains(trimmed, []byte("\n")) {
		return ErrRedactionFailed
	}
	for _, line := range bytes.Split(wire, []byte("\n")) {
		if !json.Valid(line) {
			part := bytes.TrimSpace(line)
			if len(part) != 0 && (part[0] == '{' || part[0] == '[') {
				return ErrRedactionFailed
			}
			continue
		}
		var value any
		var err error
		if value, err = parseStrictJSON(line); err != nil {
			return ErrRedactionFailed
		}
		if err := verifyJSON(value); err != nil {
			return err
		}
	}
	return nil
}

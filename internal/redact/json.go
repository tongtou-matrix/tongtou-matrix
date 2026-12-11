package redact

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"unicode"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var markdownBracketLine = regexp.MustCompile(`^\[[A-Za-z][A-Za-z0-9_-]*\](?:\s|\(|$)`)

func markdownBracketSpan(s string) int {
	if !markdownBracketLine.MatchString(s) {
		return 0
	}
	return strings.IndexByte(s, ']') + 1
}

// VerifyCleanMixedText scans each JSON-looking line without treating prose as
// one malformed JSON document. Escaped strings and duplicate keys are checked.
func VerifyCleanMixedText(raw []byte) error {
	if err := VerifyCleanPlainText(string(raw)); err != nil {
		return err
	}
	if inspectStructured(raw, func(v any) bool { return verifyJSON(v) != nil }) {
		return ErrRedactionFailed
	}
	if ClassifyFragments([]string{string(raw)}, nil) == protocol.DataClassP3 {
		return ErrRedactionFailed
	}
	return nil
}

// inspectStructured scans decoded JSON and NDJSON. A document that looks like
// JSON but fails strict parsing is sensitive so classification fails closed.
func inspectStructured(raw []byte, sensitive func(any) bool) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if json.Valid(trimmed) {
		v, err := parseStrictJSON(trimmed)
		return err != nil || sensitive(v)
	}
	for _, line := range bytes.FieldsFunc(trimmed, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if json.Valid(bytes.TrimSpace(line)) {
			v, err := parseStrictJSON(line)
			if err != nil || sensitive(v) {
				return true
			}
			continue
		}
		for i := 0; i < len(line); i++ {
			if line[i] != '{' && line[i] != '[' {
				continue
			}
			candidate := line[i:]
			dec := json.NewDecoder(bytes.NewReader(candidate))
			var value json.RawMessage
			if err := dec.Decode(&value); err == nil {
				v, err := parseStrictJSON(value)
				if err != nil || sensitive(v) {
					return true
				}
				i += int(dec.InputOffset()) - 1
				continue
			}
			if line[i] == '[' {
				if span := markdownBracketSpan(string(candidate)); span > 0 {
					i += span - 1
					continue
				}
			}
			if looksLikeJSONCandidate(candidate) {
				return true
			}
		}
	}
	return false
}

func looksLikeJSONCandidate(raw []byte) bool {
	if len(raw) < 2 {
		return false
	}
	next := bytes.TrimLeft(raw[1:], " \t")
	if len(next) == 0 {
		return false
	}
	if raw[0] == '{' {
		return next[0] == '"' || next[0] == '}'
	}
	return strings.ContainsRune(`{["-0123456789tfn]`, rune(next[0]))
}

func walkJSONStrings(v any, predicate func(string) bool) bool {
	switch x := v.(type) {
	case string:
		return predicate(x)
	case []any:
		for _, item := range x {
			if walkJSONStrings(item, predicate) {
				return true
			}
		}
	case map[string]any:
		for key, item := range x {
			if predicate(key) || walkJSONStrings(item, predicate) {
				return true
			}
		}
	}
	return false
}

// parseStrictJSON preserves integers and rejects keys which Go's JSON struct
// decoder would treat as aliases, including escaped and Unicode case variants.
func parseStrictJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := readJSONValue(dec, 0)
	if err != nil {
		return nil, ErrRedactionFailed
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, ErrRedactionFailed
	}
	return v, nil
}

// ValidateJSONStructure checks a complete JSON document before a caller binds
// it to a struct, where duplicate keys could otherwise be silently replaced.
func ValidateJSONStructure(raw []byte) error {
	_, err := parseStrictJSON(raw)
	return err
}

func readJSONValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 1000 {
		return nil, ErrRedactionFailed
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		out := make(map[string]any)
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			s, ok := key.(string)
			if !ok || seen[foldJSONKey(s)] {
				return nil, ErrRedactionFailed
			}
			seen[foldJSONKey(s)] = true
			value, err := readJSONValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			out[s] = value
		}
		if end, err := dec.Token(); err != nil || end != json.Delim('}') {
			return nil, ErrRedactionFailed
		}
		return out, nil
	case '[':
		out := make([]any, 0)
		for dec.More() {
			value, err := readJSONValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		if end, err := dec.Token(); err != nil || end != json.Delim(']') {
			return nil, ErrRedactionFailed
		}
		return out, nil
	}
	return nil, ErrRedactionFailed
}

func foldJSONKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		lowest := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < lowest {
				lowest = next
			}
		}
		b.WriteRune(lowest)
	}
	return b.String()
}

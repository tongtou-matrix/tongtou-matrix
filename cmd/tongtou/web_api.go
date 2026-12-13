package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func jsonReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (a *webApp) registerWorkbench(mux *http.ServeMux) {
	for _, name := range []string{"demo/run", "demo/tamper", "redact", "provenance/check", "mcp-snippet"} {
		mux.HandleFunc("/api/v1/"+name, func(w http.ResponseWriter, r *http.Request) {
			method := http.MethodPost
			if name == "mcp-snippet" {
				method = http.MethodGet
			}
			if r.Method != method {
				w.Header().Set("Allow", method)
				http.Error(w, "method not allowed", 405)
				return
			}
			if method == http.MethodGet {
				workbenchResult(w, a.mcpSnippets)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					http.Error(w, "request exceeds 64 KiB", 413)
					return
				}
				http.Error(w, "invalid request", 400)
				return
			}
			postWorkbench(w, name, bytes.TrimSpace(body))
		})
	}
}

func workbenchResult(w http.ResponseWriter, run func() (any, error)) {
	result, err := run()
	if err != nil {
		http.Error(w, "local operation failed", 500)
		return
	}
	jsonReply(w, result)
}

func decodePayload(body []byte, dst any) bool {
	if len(body) == 0 || body[0] != '{' || redact.ValidateJSONStructure(body) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}

func postWorkbench(w http.ResponseWriter, name string, body []byte) {
	switch name {
	case "demo/run":
		if len(body) == 0 || decodePayload(body, &struct{}{}) {
			workbenchResult(w, runWebDemo)
			return
		}
	case "demo/tamper":
		var in struct {
			Tamper *bool `json:"tamper"`
		}
		if decodePayload(body, &in) && in.Tamper != nil {
			workbenchResult(w, func() (any, error) { return runWebTamper(*in.Tamper) })
			return
		}
	case "redact":
		var in struct {
			Text *string `json:"text"`
		}
		if decodePayload(body, &in) && in.Text != nil {
			webRedact(w, *in.Text)
			return
		}
	case "provenance/check":
		var in provenanceRequest
		if decodePayload(body, &in) {
			if verdict, err := checkProvenance(in); err == nil {
				jsonReply(w, verdict)
				return
			}
		}
	}
	http.Error(w, "invalid request", 400)
}

// Apply the stricter local path rules to decoded log values, never to
// serialized JSON keys or delimiters. Leave numeric precision intact.
func cleanLogValues(value any) any {
	switch v := value.(type) {
	case string:
		return redact.RedactCrashText(v)
	case []any:
		for i, item := range v {
			v[i] = cleanLogValues(item)
		}
	case map[string]any:
		for key, item := range v {
			v[key] = cleanLogValues(item)
		}
	}
	return value
}

func cleanWebLog(text string) (string, error) {
	raw := []byte(text)
	if !json.Valid(raw) {
		return redact.RedactCrashText(text), nil
	}
	if err := redact.ValidateJSONStructure(raw); err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	original, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	masked, err := json.Marshal(cleanLogValues(value))
	if err != nil {
		return "", err
	}
	clean, err := redact.RedactFinalBytes(masked)
	if err != nil {
		return "", err
	}
	if bytes.Equal(clean, original) {
		return text, nil
	}
	return string(clean), nil
}

func webRedact(w http.ResponseWriter, text string) {
	clean, err := cleanWebLog(text)
	if err != nil || redact.VerifyCleanMixedText([]byte(clean)) != nil {
		http.Error(w, "could not verify redaction", 422)
		return
	}
	added := func(tag string) int { return max(0, strings.Count(clean, tag)-strings.Count(text, tag)) }
	jsonReply(w, map[string]any{"redacted": clean, "changed": clean != text,
		"counts": map[string]int{"secrets": added("[REDACTED]"), "paths": added("[PATH]")}})
}

func (a *webApp) mcpSnippets() (any, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"mcp"}
	if def, err := resolveStateDir(""); err != nil || def != a.state.dir {
		args = append(args, "--state-dir", a.state.dir)
	}
	if a.worktree != "" {
		args = append(args, "--worktree", a.worktree)
	}
	tomlArgs, _ := json.Marshal(args)
	server := map[string]any{"command": path, "args": args}
	config := map[string]any{"mcpServers": map[string]any{"tongtou": server}}
	// Codex's user configuration is TOML. Also expose a JSON representation.
	return map[string]any{
		"claude": config, "cursor": config,
		"codex":      map[string]any{"mcp_servers": map[string]any{"tongtou": server}},
		"codex_toml": "[mcp_servers.tongtou]\ncommand = " + strconv.Quote(path) + "\nargs = " + string(tomlArgs),
	}, nil
}

func bodyLimit(path string) int64 {
	switch {
	case path == "/api/v1/stream" || path == "/api/v1/synthesize" || path == "/api/v1/crossexam" || path == "/api/v1/handoff":
		return 512 << 10
	case strings.HasPrefix(path, "/api/v1/run/"):
		return 256 << 10
	case path == "/api/v1/pack":
		return maxPackArtifact + (64 << 10) // MIME overhead only
	case path == "/api/v1/verify":
		return 32 << 20
	default:
		return 64 << 10
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	body, err := io.ReadAll(r.Body)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		http.Error(w, "request too large", 413)
		return false
	}
	if err != nil || !utf8.Valid(body) || !decodePayload(bytes.TrimSpace(body), dst) {
		http.Error(w, "invalid request", 400)
		return false
	}
	return true
}

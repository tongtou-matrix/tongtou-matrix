package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func jsonReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (a *webApp) registerWorkbench(mux webRoutes) {
	for _, name := range []string{"demo/run", "demo/tamper", "redact", "provenance/check", "mcp-snippet"} {
		method := http.MethodPost
		if name == "mcp-snippet" {
			method = http.MethodGet
		}
		mux.HandleFunc(method+" /api/v1/"+name, func(w http.ResponseWriter, r *http.Request) {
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
		var lineupReq lineupProvenanceRequest
		if decodePayload(body, &lineupReq) && len(lineupReq.Seats) > 0 {
			seats := make([]provenance.LineupSeat, len(lineupReq.Seats))
			for i, st := range lineupReq.Seats {
				seats[i] = provenance.LineupSeat{Role: st.Role, Route: st.Route, Model: st.Model}
			}
			jsonReply(w, provenance.EvaluateLineupHeterogeneity(seats))
			return
		}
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
	case path == briefPrefix+"/preview":
		return 320 << 10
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

func readStoredBrief(store *briefStore, workspaceID, id string) ([]byte, error) {
	raw, err := store.read(id)
	if err != nil {
		return nil, err
	}
	var receipt briefReceipt
	if redact.VerifyCleanFinalBytes(raw) != nil || json.Unmarshal(raw, &receipt) != nil ||
		receipt.ID != id || receipt.WorkspaceID != workspaceID || !validBriefState(receipt) ||
		receipt.SHA16 != briefDigest(receipt.Text)[:16] {
		return nil, errors.New("invalid brief receipt")
	}
	return raw, nil
}

func validBriefState(r briefReceipt) bool {
	if r.Action == "archive" {
		return r.State == "stored" && r.ModelCalls == 0 && len(r.DispatchLedger) == 0
	}
	return r.Action == "review" && r.ModelCalls >= 0 && r.ModelCalls <= 4 &&
		float64(r.ModelCalls) <= r.BudgetCap && slices.Contains([]string{"queued", "reviewing", "done", "blocked", "unknown"}, r.State)
}

func recoverBriefReceipt(root, workspaceID, id string) ([]byte, error) {
	store, err := openBriefStore(root, workspaceID, false)
	if err != nil {
		return nil, err
	}
	defer store.close()
	return loadBriefSnapshot(store, workspaceID, id)
}

func (a *webApp) serveBriefRead(w http.ResponseWriter, r *http.Request) {
	a.studio.mu.RLock()
	dir, status, err := a.studio.studioBoundWorktreeLocked(r)
	a.studio.mu.RUnlock()
	if err != nil {
		http.Error(w, "brief workspace unavailable", status)
		return
	}
	ws := briefDigest(dir)
	root := filepath.Join(a.state.dir, "briefs")
	if r.URL.Path == briefPrefix+"/get" {
		id := r.URL.Query().Get("id")
		if !validBriefStoreID(id) {
			http.Error(w, "invalid brief id", 400)
			return
		}
		raw, err := recoverBriefReceipt(root, ws, id)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			http.NotFound(w, r)
		case err != nil:
			http.Error(w, "brief receipt unavailable", 500)
		default:
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(raw)
		}
		return
	}
	receipts, err := listBriefReceipts(root, ws)
	if err != nil {
		http.Error(w, "brief archive unavailable", 500)
		return
	}
	jsonReply(w, map[string]any{"receipts": receipts})
}

func listBriefReceipts(root, ws string) ([]briefMetadata, error) {
	receipts := []briefMetadata{}
	store, err := openBriefStore(root, ws, false)
	if errors.Is(err, fs.ErrNotExist) {
		return receipts, nil
	}
	if err != nil {
		return nil, err
	}
	defer store.close()
	ids, err := store.list()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		raw, err := loadBriefSnapshot(store, ws, id)
		if err != nil {
			return nil, err
		}
		var item briefMetadata
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		receipts = append(receipts, item)
	}
	slices.SortFunc(receipts, func(a, b briefMetadata) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return receipts, nil
}

func briefRevision(ctx context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if raw, err := gitOneShot(ctx, dir, nil, "rev-parse", "--verify", "HEAD"); err == nil {
		return strings.TrimSpace(string(raw)), nil
	}
	hash := sha256.New()
	entries := 0
	remaining := 64 << 20
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if entries >= 10000 {
			return errors.New("workspace fingerprint exceeds entry limit")
		}
		entries++
		if entry.IsDir() && path != dir && entry.Name() == ".git" {
			return filepath.SkipDir
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%q %v %d %d\n", rel, info.Mode(), info.Size(), info.ModTime().UnixNano())
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > int64(remaining) {
			return errors.New("workspace fingerprint exceeds byte limit")
		}
		data, err := readEvidenceInput(path, "", remaining)
		if err != nil {
			return err
		}
		if int64(len(data)) != info.Size() {
			return errors.New("workspace changed during fingerprint")
		}
		hash.Write(data)
		remaining -= len(data)
		return nil
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

func (s *studioState) briefContextLocked(r *http.Request, dir string) (briefContext, error) {
	b := briefContext{workspaceID: briefDigest(dir), threadID: r.URL.Query().Get("thread_id")}
	for _, ch := range defaultRoleCharters() {
		b.seats = append(b.seats, briefSeat{streamSeatReq{Role: ch.Role, Route: ch.DefaultRoute, Model: ch.DefaultModel, Effort: ch.DefaultEffort}, "read_only"})
	}
	var latest *studioThread
	for _, th := range s.threads {
		if b.threadID != "" && th.ID == b.threadID {
			latest = th
			break
		}
		if b.threadID == "" && (th.Worktree == dir || th.Worktree == "" && s.workspace == dir) &&
			len(th.Turns) > 0 && (latest == nil || th.UpdatedAt.After(latest.UpdatedAt)) {
			latest = th
		}
	}
	if latest != nil && len(latest.Turns) != 0 {
		for _, seat := range latest.Turns[len(latest.Turns)-1].Seats {
			for i := range b.seats {
				if b.seats[i].Role == seat.Role {
					b.seats[i].streamSeatReq = streamSeatReq{Role: seat.Role, Route: seat.Route, Model: seat.Model, Effort: seat.Effort}
				}
			}
		}
	}
	var err error
	b.revision, err = briefRevision(r.Context(), dir)
	return b, err
}

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	briefPrefix        = "/api/v1/briefs"
	briefPreviewTTL    = 10 * time.Minute
	briefPreviewLimit  = 64
	briefRateLimit     = 30
	briefOutboundMax   = 64 << 10
	briefInboundMax    = 256 << 10
	defaultBriefBudget = 1
	maxBriefBudget     = 100
)

var errBriefStoreUnsupportedPlatform = errors.New("brief store is unsupported on this platform")

type briefProvider struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Primary bool   `json:"primary"`
}

var briefProviders = [...]briefProvider{
	{"gemini", "Gemini", "https://gemini.google.com/app", true},
	{"chatgpt", "ChatGPT", "https://chatgpt.com/", true},
	{"grok", "Grok", "https://grok.com/", true},
	{"claude", "Claude", "https://claude.ai/", false},
	{"kimi", "Kimi", "https://kimi.moonshot.cn/", true},
	{"deepseek", "DeepSeek", "https://chat.deepseek.com/", true},
	{"qwen", "通义千问 / Qwen", "https://chat.qwen.ai/", false},
	{"doubao", "豆包 / Doubao", "https://www.doubao.com/", false},
	{"glm", "智谱清言 / GLM", "https://chatglm.cn/", false},
	{"minimax", "MiniMax", "https://www.minimaxi.com/", false},
}

func validBriefStoreID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' ||
			c >= 'A' && c <= 'Z' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func validateBriefHomepageURL(raw string) (briefProvider, bool) {
	for _, p := range briefProviders {
		if raw == p.URL {
			return p, true
		}
	}
	return briefProvider{}, false
}

func findBriefProvider(id string) (briefProvider, bool) {
	for _, p := range briefProviders {
		if id == p.ID {
			return validateBriefHomepageURL(p.URL)
		}
	}
	return briefProvider{}, false
}

type briefBridge struct {
	mu           sync.Mutex
	previews     map[string]briefPreview
	writes       []time.Time
	generation   uint64
	reviewRunner briefSeatRunner
}

type briefSeat struct {
	streamSeatReq
	Permission string `json:"permission"`
}

type briefContext struct {
	workspaceID string
	revision    string
	threadID    string
	seats       []briefSeat
}

type briefPreview struct {
	context             briefContext
	destinations        []briefDestination
	authorizedProviders []string
	targetProviders     []string
	sourceProvider      string
	readonlySeats       []briefSeat
	budgetCap           float64
	sessionFP           [32]byte
	expiresAt           time.Time
	generation          uint64
	text                string
}

type briefPreviewRequest struct {
	Direction       string          `json:"direction"`
	Text            *string         `json:"text"`
	ProviderID      string          `json:"provider_id"`
	SourceProvider  string          `json:"source_provider,omitempty"`
	TargetProviders []string        `json:"target_providers"`
	ReadonlySeats   []streamSeatReq `json:"readonly_seats"`
	BudgetCap       *float64        `json:"budget_cap"`
}

type briefCommitRequest struct {
	PreviewID       string          `json:"preview_id"`
	Action          string          `json:"action"`
	RequestID       string          `json:"request_id"`
	SourceProvider  *string         `json:"source_provider,omitempty"`
	TargetProviders []string        `json:"target_providers"`
	BudgetCap       *float64        `json:"budget_cap"`
	ReadonlySeats   []streamSeatReq `json:"readonly_seats"`
}

type briefMetadata struct {
	ID                  string    `json:"id"`
	CreatedAt           time.Time `json:"created_at"`
	SHA16               string    `json:"sha256_16"`
	State               string    `json:"state"`
	Action              string    `json:"action"`
	ModelCalls          int       `json:"model_calls"`
	ReviewGrade         string    `json:"review_grade,omitempty"`
	SourceProvider      string    `json:"source_provider,omitempty"`
	SourceProvenance    string    `json:"source_provenance,omitempty"`
	SameSourceWarning   bool      `json:"same_source_warning,omitempty"`
	SameSourceNotice    string    `json:"same_source_notice,omitempty"`
	SummaryTruncated    bool      `json:"summary_truncated,omitempty"`
	StopReason          string    `json:"stop_reason,omitempty"`
	NeedsReconciliation bool      `json:"needs_reconciliation,omitempty"`
}

type briefReceipt struct {
	briefMetadata
	ArchiveThreadSHA256 string                      `json:"archive_thread_sha256,omitempty"`
	AuthorizedProviders []string                    `json:"authorized_providers,omitempty"`
	DispatchLedger      map[string]briefLedgerEntry `json:"dispatch_ledger"`
	Text                string                      `json:"text"`
	WorkspaceID         string                      `json:"workspace_id"`
	FrozenRevision      string                      `json:"frozen_revision"`
	TargetProviders     []string                    `json:"target_providers"`
	ReadonlySeats       []briefSeat                 `json:"readonly_seats"`
	BudgetCap           float64                     `json:"budget_cap"`
}

func briefDisabled(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, briefPrefix+"/") &&
		os.Getenv("TONGTOU_DISABLE_BRIEF_BRIDGE") == "1"
}

func (a *webApp) registerBriefBridge(mux webRoutes) {
	mux.HandleFunc("GET "+briefPrefix+"/providers", func(w http.ResponseWriter, _ *http.Request) {
		jsonReply(w, map[string]any{"providers": briefProviders})
	})
	mux.HandleFunc("GET "+briefPrefix, a.serveBriefRead)
	mux.HandleFunc("GET "+briefPrefix+"/get", a.serveBriefRead)
	mux.HandleFunc("POST "+briefPrefix+"/preview", a.serveBriefPreview)
	mux.HandleFunc("POST "+briefPrefix+"/commit", a.serveBriefCommit)
}

func (a *webApp) allowBriefWrite(w http.ResponseWriter, r *http.Request) bool {
	if !a.exactSource(r) {
		http.Error(w, "exact loopback Host and Origin required", http.StatusForbidden)
		return false
	}
	if webMedia(r) == "application/json" {
		return a.limitBriefWrites(w)
	}
	http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
	return false
}

func (a *webApp) limitBriefWrites(w http.ResponseWriter) bool {
	now := time.Now()
	b := &a.briefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes = slices.DeleteFunc(b.writes, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	if len(b.writes) >= briefRateLimit {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "brief write rate exceeded", http.StatusTooManyRequests)
		return false
	}
	b.writes = append(b.writes, now)
	return true
}

// Serialize studio rebinds and seat swaps with archive validation.
func (a *webApp) trackBriefMutation(mux http.Handler, w http.ResponseWriter, r *http.Request) {
	a.briefs.mu.Lock()
	defer a.briefs.mu.Unlock()
	result := &briefMutationResponse{ResponseWriter: w}
	mux.ServeHTTP(result, r)
	if result.status < 300 {
		a.briefs.generation++
	}
}

type briefMutationResponse struct {
	http.ResponseWriter
	status int
}

func (w *briefMutationResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func briefDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

var briefSeatValue = regexp.MustCompile(`^[a-zA-Z0-9._:/+@-]{0,128}$`)

func validateBriefSeats(raw []streamSeatReq, catalog map[string]studioModel) ([]briefSeat, bool) {
	if len(raw) > 4 {
		return nil, false
	}
	if len(raw) == 0 {
		return nil, true
	}
	seen := make(map[string]bool, len(raw))
	seats := make([]briefSeat, 0, len(raw))
	for _, seat := range raw {
		switch seat.Role {
		case "lead", "deputy_a", "deputy_b", "blade":
		default:
			return nil, false
		}
		if seen[seat.Role] || catalog[seat.Route].Route == "" || !briefSeatValue.MatchString(seat.Model) || !briefSeatValue.MatchString(seat.Effort) ||
			redact.VerifyCleanPlainText(seat.Model) != nil || redact.VerifyCleanPlainText(seat.Effort) != nil {
			return nil, false
		}
		seen[seat.Role] = true
		seats = append(seats, briefSeat{seat, "read_only"})
	}
	return seats, true
}

func (in briefPreviewRequest) targets() ([]string, bool) {
	targets := append([]string{}, in.TargetProviders...)
	if in.ProviderID != "" && !slices.Contains(targets, in.ProviderID) {
		targets = append(targets, in.ProviderID)
	}
	seen := make(map[string]bool, len(briefProviders))
	for _, id := range targets {
		if _, ok := findBriefProvider(id); !ok || seen[id] {
			return nil, false
		}
		seen[id] = true
	}
	return targets, true
}

func (a *webApp) serveBriefPreview(w http.ResponseWriter, r *http.Request) {
	var in briefPreviewRequest
	if !readJSON(w, r, &in) {
		return
	}
	if in.Text == nil || strings.TrimSpace(*in.Text) == "" || (in.Direction != "outbound" && in.Direction != "inbound") {
		http.Error(w, "direction and brief text required", 400)
		return
	}
	limit := briefInboundMax
	if in.Direction == "outbound" {
		limit = briefOutboundMax
	}
	if len(*in.Text) > limit {
		http.Error(w, "brief text exceeds byte limit", 413)
		return
	}
	targets, ok := in.targets()
	if !ok || !validBriefSourceProvider(in.SourceProvider) {
		http.Error(w, "unknown or duplicate brief provider", 400)
		return
	}
	budget := float64(defaultBriefBudget)
	if in.BudgetCap != nil {
		budget = *in.BudgetCap
	}
	if !(budget >= 0 && budget <= maxBriefBudget) {
		http.Error(w, "invalid brief budget cap", 400)
		return
	}
	clean, err := redact.RedactPlainText(*in.Text)
	if err != nil || redact.VerifyCleanPlainText(clean) != nil || redact.VerifyCleanMixedText([]byte(clean)) != nil {
		http.Error(w, "could not verify brief redaction", 422)
		return
	}
	if len(clean) > limit {
		http.Error(w, "redacted brief exceeds byte limit", 413)
		return
	}
	out := map[string]any{"text": clean, "sha256_16": briefDigest(clean)[:16],
		"stats": map[string]any{"changed": clean != *in.Text, "redactions": max(0, strings.Count(clean, "[REDACTED]")-strings.Count(*in.Text, "[REDACTED]"))}}
	if provider, ok := findBriefProvider(in.ProviderID); ok {
		out["provider_url"] = provider.URL
	}
	if in.Direction == "inbound" {
		id, status := a.cacheBriefPreview(r, in.ReadonlySeats, targets, in.SourceProvider, budget, clean, out)
		if status != 200 {
			http.Error(w, "cannot bind brief preview", status)
			return
		}
		out["preview_id"] = id
	}
	jsonReply(w, out)
}

func (a *webApp) cacheBriefPreview(r *http.Request, rawSeats []streamSeatReq, targets []string, sourceProvider string, budget float64, clean string, out map[string]any) (string, int) {
	b := &a.briefs
	b.mu.Lock()
	defer b.mu.Unlock()
	catalog := a.briefCatalog()
	seats, ok := validateBriefSeats(rawSeats, catalog)
	if !ok {
		return "", 400
	}
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	dir, status, err := a.studio.studioBoundWorktreeLocked(r)
	if err != nil {
		return "", status
	}
	binding, err := a.studio.briefContextLocked(r, dir)
	if err != nil {
		return "", 409
	}
	id := hex.EncodeToString(randBytesForBrief())
	if id == "" {
		return "", 500
	}
	if b.previews == nil {
		b.previews = make(map[string]briefPreview)
	}
	if len(b.previews) == briefPreviewLimit {
		var oldest string
		for key, value := range b.previews {
			if oldest == "" || value.expiresAt.Before(b.previews[oldest].expiresAt) {
				oldest = key
			}
		}
		delete(b.previews, oldest)
	}
	destinations, providers := freezeBriefDestinations(seats, targets, catalog)
	if len(targets) == 0 {
		targets = slices.Clone(providers)
	}
	out["readonly_seats"], out["target_providers"] = resolvedBriefSeats(destinations), targets
	out["authorized_providers"], out["budget_cap"] = providers, budget
	out["eligible_seat_count"], out["source_provider"], out["source_provenance"] = countEligibleDestinations(destinations), sourceProvider, briefSourceProvenance(sourceProvider)
	b.previews[id] = briefPreview{context: binding, targetProviders: targets, sourceProvider: sourceProvider, readonlySeats: seats, budgetCap: budget,
		destinations: destinations, authorizedProviders: providers,
		sessionFP: webOwner(r.Context()), expiresAt: time.Now().UTC().Add(briefPreviewTTL), generation: b.generation, text: clean}
	return id, 200
}

func randBytesForBrief() []byte {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil
	}
	return raw[:]
}

func (a *webApp) serveBriefCommit(w http.ResponseWriter, r *http.Request) {
	var in briefCommitRequest
	if !readJSON(w, r, &in) {
		return
	}
	if in.Action == "review" && os.Getenv("TONGTOU_DISABLE_BRIEF_REVIEW") == "1" {
		http.Error(w, "brief review disabled", 503)
		return
	}
	if (in.Action != "archive" && in.Action != "review") || !validBriefStoreID(in.RequestID) || !validBriefStoreID(in.PreviewID) ||
		(in.SourceProvider != nil && !validBriefSourceProvider(*in.SourceProvider)) {
		http.Error(w, "valid action, preview_id and request_id required", 400)
		return
	}
	var raw []byte
	var status int
	if in.Action == "review" {
		raw, status = a.commitBriefReview(r, in)
	} else {
		raw, status = a.beginBriefCommit(r, in, nil)
	}
	if status != 200 {
		http.Error(w, "cannot commit brief", status)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(raw)
}

func sameBriefSeats(frozen, current []briefSeat) bool {
	return slices.EqualFunc(frozen, current, func(a, b briefSeat) bool { return a.streamSeatReq == b.streamSeatReq })
}

func (p briefPreview) matches(in briefCommitRequest, current briefContext, seats []briefSeat, a *webApp, owner [32]byte) bool {
	if in.BudgetCap != nil && *in.BudgetCap != p.budgetCap || in.TargetProviders != nil && !slices.Equal(in.TargetProviders, p.targetProviders) ||
		in.SourceProvider != nil && *in.SourceProvider != p.sourceProvider {
		return false
	}
	return p.generation == a.briefs.generation && p.sessionFP == owner &&
		p.context.workspaceID == current.workspaceID && p.context.revision == current.revision && p.context.threadID == current.threadID &&
		slices.Equal(p.context.seats, current.seats) && sameBriefSeats(p.readonlySeats, seats)
}

func (a *webApp) beginBriefCommit(r *http.Request, in briefCommitRequest, tx *briefReview) ([]byte, int) {
	b := &a.briefs
	b.mu.Lock()
	defer b.mu.Unlock()
	if briefDisabled(r) {
		return nil, 503
	}
	catalog := a.briefCatalog()
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	dir, status, err := a.studio.studioBoundWorktreeLocked(r)
	if err != nil {
		return nil, status
	}
	threadID := r.URL.Query().Get("thread_id")
	if tx == nil && !a.studio.canArchiveBriefLocked(dir, threadID) {
		return nil, http.StatusConflict
	}
	ws := briefDigest(dir)
	id := briefDigest(ws + ":" + in.RequestID)
	root := filepath.Join(a.state.dir, "briefs")
	if raw, err := recoverBriefReceipt(root, ws, id); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return nil, 500
		}
		return a.studio.checkBriefResultLocked(raw, 200, dir, threadID, in.Action)
	}
	p, found := b.previews[in.PreviewID]
	if !found {
		return nil, 404
	}
	if !time.Now().Before(p.expiresAt) {
		delete(b.previews, in.PreviewID)
		return nil, 410
	}
	seats, ok := validateBriefSeats(in.ReadonlySeats, catalog)
	if in.ReadonlySeats == nil && tx != nil {
		seats = p.readonlySeats
	}
	current, err := a.studio.briefContextLocked(r, dir)
	if !ok || err != nil || !p.matches(in, current, seats, a, webOwner(r.Context())) {
		delete(b.previews, in.PreviewID)
		return nil, 409
	}
	if seats == nil && tx == nil {
		seats = current.seats
	}
	receipt := briefReceipt{
		briefMetadata: briefMetadata{
			ID: id, CreatedAt: time.Now().UTC(), SHA16: briefDigest(p.text)[:16], State: "stored", Action: "archive", ModelCalls: 0,
			SourceProvider: p.sourceProvider, SourceProvenance: briefSourceProvenance(p.sourceProvider),
		},
		Text: p.text, WorkspaceID: ws, FrozenRevision: current.revision, TargetProviders: p.targetProviders, ReadonlySeats: seats, BudgetCap: p.budgetCap,
	}
	if tx != nil {
		receipt.ReadonlySeats = p.readonlySeats
		tx.prepare(receipt, p, catalog)
		receipt = tx.receipt
	} else {
		receipt.ArchiveThreadSHA256 = briefDigest(threadID)
	}
	raw, status := publishBriefReceipt(root, receipt, tx)
	raw, status = a.studio.checkBriefResultLocked(raw, status, dir, threadID, in.Action)
	if status == 200 && (tx == nil || tx.store != nil) {
		delete(b.previews, in.PreviewID)
	}
	return raw, status
}

package adapter

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

const (
	SourceBuiltin      = "builtin"
	SourceSubscription = "subscription"
	SourceCustom       = "custom"

	ProtocolOpenAIChat        = "openai_chat"
	ProtocolOpenAIResponses   = "openai_responses"
	ProtocolAnthropicMessages = "anthropic_messages"

	AuthModeBearer  = "bearer"
	AuthModeXAPIKey = "x-api-key"
	AuthModeHeader  = "header"
	AuthModeNone    = "none"

	TrustOfficial     = "official"
	TrustCustomLocal  = "custom_local"
	TrustCustomRemote = "custom_remote"

	ProxyModeNone     = "none"
	ProxyModeEnv      = "env"
	ProxyModeExplicit = "explicit"
)

var (
	ErrProviderNotFound      = errors.New("provider not found")
	ErrProviderExists        = errors.New("provider already exists")
	ErrProviderBuiltinLocked = errors.New("built-in provider cannot be modified or deleted")
	ErrProviderInvalid       = errors.New("invalid provider specification")

	providerIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	envVarNameRe  = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
	headerNameRe  = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_` + "`" + `|~-]{1,64}$`)
	maxExtraHdrs  = 16
	maxHeaderVal  = 1024
	maxModelsList = 512
)

var forbiddenExtraHeaders = map[string]bool{
	"host":                true,
	"authorization":       true,
	"content-length":      true,
	"proxy-authorization": true,
	"transfer-encoding":   true,
	"x-api-key":           true,
	"connection":          true,
}

// ModelSpec describes a single model offered by a provider.
type ModelSpec struct {
	ID                string               `json:"id"`
	Label             string               `json:"label,omitempty"`
	ContextWindow     int                  `json:"context_window,omitempty"`
	SupportsTools     bool                 `json:"supports_tools,omitempty"`
	SupportsReasoning bool                 `json:"supports_reasoning,omitempty"`
	Pricing           *OpenAICompatPricing `json:"pricing,omitempty"`
}

// ProviderSpec is the unified specification for built-in, subscription, and custom HTTP providers.
type ProviderSpec struct {
	ID             string            `json:"id"`
	Label          string            `json:"label"`
	VendorFamily   string            `json:"vendor_family,omitempty"`
	Source         string            `json:"source,omitempty"`
	Protocol       string            `json:"protocol"`
	BaseURL        string            `json:"base_url"`
	ModelsPath     string            `json:"models_path,omitempty"`
	Auth           string            `json:"auth,omitempty"`
	AuthHeaderName string            `json:"auth_header_name,omitempty"`
	ExtraHeaders   map[string]string `json:"extra_headers,omitempty"`
	APIKeyEnv      string            `json:"api_key_env,omitempty"`
	RequiresAPIKey bool              `json:"requires_api_key"`
	DefaultModel   string            `json:"default_model,omitempty"`
	Models         []ModelSpec       `json:"models,omitempty"`
	Trust          string            `json:"trust,omitempty"`
	ProxyMode      string            `json:"proxy_mode,omitempty"`
	ProxyURL       string            `json:"proxy_url,omitempty"`
	AllowPrivateIP bool              `json:"allow_private_ip,omitempty"`
	APIVersion     string            `json:"api_version,omitempty"`
	MaxTokens      int               `json:"max_tokens,omitempty"`
}

// ProviderTemplate is a static community template used for one-click UI creation.
type ProviderTemplate struct {
	Spec          ProviderSpec `json:"spec"`
	DescriptionZH string       `json:"description_zh"`
	DescriptionEN string       `json:"description_en"`
	DocsURL       string       `json:"docs_url,omitempty"`
}

// Clone returns a deep copy of ProviderSpec.
func (s ProviderSpec) Clone() ProviderSpec {
	out := s
	if s.ExtraHeaders != nil {
		out.ExtraHeaders = maps.Clone(s.ExtraHeaders)
	}
	if s.Models != nil {
		out.Models = make([]ModelSpec, len(s.Models))
		for i, m := range s.Models {
			if m.Pricing != nil {
				p := *m.Pricing
				m.Pricing = &p
			}
			out.Models[i] = m
		}
	}
	return out
}

// DestinationHost returns the normalized host[:port] of BaseURL.
func (s ProviderSpec) DestinationHost() string {
	u, err := url.Parse(s.BaseURL)
	if err != nil {
		return ""
	}
	return u.Host
}

// DefaultAPIKeyEnv returns the canonical TONGTOU_<ID>_API_KEY env var name.
func DefaultAPIKeyEnv(id string) string {
	upper := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(id), "-", "_"))
	if upper == "" {
		return ""
	}
	return "TONGTOU_" + upper + "_API_KEY"
}

// DefaultBaseURLEnv returns the canonical TONGTOU_<ID>_BASE_URL env var name.
func DefaultBaseURLEnv(id string) string {
	upper := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(id), "-", "_"))
	if upper == "" {
		return ""
	}
	return "TONGTOU_" + upper + "_BASE_URL"
}

// RouteForSpec returns the route key prefix+id for a ProviderSpec.
func RouteForSpec(s ProviderSpec) string {
	switch s.Source {
	case SourceCustom:
		return "custom:" + s.ID
	case SourceSubscription:
		return "sub:" + s.ID
	default:
		if s.Trust == TrustCustomLocal {
			return "local:" + s.ID
		}
		return "api:" + s.ID
	}
}

// NormalizeProviderSpec fills defaults and computes honest trust metadata.
func NormalizeProviderSpec(s ProviderSpec) ProviderSpec {
	out := s.Clone()
	out.ID = strings.TrimSpace(out.ID)
	out.Label = strings.TrimSpace(out.Label)
	out.VendorFamily = strings.ToLower(strings.TrimSpace(out.VendorFamily))
	out.Protocol = strings.ToLower(strings.TrimSpace(out.Protocol))
	if out.Protocol == "" {
		out.Protocol = ProtocolOpenAIChat
	}
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	out.ModelsPath = strings.TrimSpace(out.ModelsPath)
	if out.ModelsPath == "" {
		out.ModelsPath = "/models"
	}
	out.Auth = strings.ToLower(strings.TrimSpace(out.Auth))
	if out.Auth == "" {
		switch {
		case !out.RequiresAPIKey:
			out.Auth = AuthModeNone
		case out.Protocol == ProtocolAnthropicMessages:
			out.Auth = AuthModeXAPIKey
		default:
			out.Auth = AuthModeBearer
		}
	}
	out.AuthHeaderName = strings.TrimSpace(out.AuthHeaderName)
	out.APIKeyEnv = strings.TrimSpace(out.APIKeyEnv)
	if out.APIKeyEnv == "" && out.ID != "" && out.RequiresAPIKey {
		out.APIKeyEnv = DefaultAPIKeyEnv(out.ID)
	}
	out.DefaultModel = strings.TrimSpace(out.DefaultModel)
	out.ProxyMode = strings.ToLower(strings.TrimSpace(out.ProxyMode))
	if out.ProxyMode == "" {
		out.ProxyMode = ProxyModeNone
	}
	out.ProxyURL = strings.TrimSpace(out.ProxyURL)
	out.APIVersion = strings.TrimSpace(out.APIVersion)
	if out.Protocol == ProtocolAnthropicMessages && out.APIVersion == "" {
		out.APIVersion = "2023-06-01"
	}
	if out.Label == "" {
		out.Label = out.ID
	}
	if out.Source == "" {
		out.Source = SourceCustom
	}
	out.Trust = computeSpecTrust(out.Source, out.BaseURL)
	return out
}

func computeSpecTrust(source, rawURL string) string {
	u, err := url.Parse(rawURL)
	host := ""
	if err == nil {
		host = u.Hostname()
	}
	if source == SourceCustom {
		if isLoopbackHost(host) {
			return TrustCustomLocal
		}
		return TrustCustomRemote
	}
	if isLoopbackHost(host) {
		return TrustCustomLocal
	}
	return TrustOfficial
}

// ValidateProviderSpec checks a normalized or raw ProviderSpec for safety and schema correctness.
func ValidateProviderSpec(raw ProviderSpec) error {
	s := NormalizeProviderSpec(raw)
	if !providerIDRe.MatchString(s.ID) {
		return fmt.Errorf("%w: id must match [a-z0-9][a-z0-9-]{0,39}", ErrProviderInvalid)
	}
	if len(s.Label) > 80 || strings.ContainsAny(s.Label, "\r\n") {
		return fmt.Errorf("%w: invalid label", ErrProviderInvalid)
	}
	switch s.Protocol {
	case ProtocolOpenAIChat, ProtocolOpenAIResponses, ProtocolAnthropicMessages:
	default:
		return fmt.Errorf("%w: unsupported protocol %q", ErrProviderInvalid, s.Protocol)
	}
	if err := validateSpecBaseURL(s.BaseURL, s.AllowPrivateIP); err != nil {
		return err
	}
	if !strings.HasPrefix(s.ModelsPath, "/") || strings.Contains(s.ModelsPath, "..") || strings.ContainsAny(s.ModelsPath, " \t\r\n") {
		return fmt.Errorf("%w: invalid models_path", ErrProviderInvalid)
	}
	if err := validateSpecAuth(s); err != nil {
		return err
	}
	if err := validateSpecHeaders(s.ExtraHeaders, s.AuthHeaderName); err != nil {
		return err
	}
	if s.APIKeyEnv != "" && !envVarNameRe.MatchString(s.APIKeyEnv) {
		return fmt.Errorf("%w: invalid api_key_env", ErrProviderInvalid)
	}
	if strings.ContainsAny(s.DefaultModel, "\r\n") || len(s.DefaultModel) > 128 {
		return fmt.Errorf("%w: invalid default_model", ErrProviderInvalid)
	}
	if len(s.Models) > maxModelsList {
		return fmt.Errorf("%w: too many models", ErrProviderInvalid)
	}
	for _, m := range s.Models {
		if strings.TrimSpace(m.ID) == "" || len(m.ID) > 128 || strings.ContainsAny(m.ID, "\r\n") {
			return fmt.Errorf("%w: invalid model entry", ErrProviderInvalid)
		}
		if m.Pricing != nil && (m.Pricing.PromptMicroUSDPer1M < 0 || m.Pricing.CompletionMicroUSDPer1M < 0) {
			return fmt.Errorf("%w: negative model pricing", ErrProviderInvalid)
		}
	}
	switch s.ProxyMode {
	case ProxyModeNone, ProxyModeEnv:
	case ProxyModeExplicit:
		pu, err := url.Parse(s.ProxyURL)
		if err != nil || pu == nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Hostname() == "" || strings.ContainsAny(s.ProxyURL, "\r\n") {
			return fmt.Errorf("%w: explicit proxy_url must be a valid http(s) URL", ErrProviderInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported proxy_mode %q", ErrProviderInvalid, s.ProxyMode)
	}
	if s.MaxTokens < 0 || s.MaxTokens > 1<<20 {
		return fmt.Errorf("%w: invalid max_tokens", ErrProviderInvalid)
	}
	if strings.ContainsAny(s.APIVersion, "\r\n") || len(s.APIVersion) > 32 {
		return fmt.Errorf("%w: invalid api_version", ErrProviderInvalid)
	}
	return nil
}

func validateSpecBaseURL(raw string, allowPrivateIP bool) error {
	if raw == "" || len(raw) > 512 || strings.ContainsAny(raw, "\r\n\t ") {
		return fmt.Errorf("%w: base_url is required", ErrProviderInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() == "15721" {
		return fmt.Errorf("%w: invalid base_url (no credentials, query, fragment, or port 15721)", ErrProviderInvalid)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("%w: base_url must use http or https", ErrProviderInvalid)
	}
	local := isLoopbackHost(u.Hostname())
	if !local && !allowPrivateIP && u.Scheme != "https" {
		return fmt.Errorf("%w: remote provider requires https://", ErrProviderInvalid)
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isCloudMetadataIP(ip) {
		return fmt.Errorf("%w: cloud metadata address is forbidden", ErrProviderInvalid)
	}
	return nil
}

func validateSpecAuth(s ProviderSpec) error {
	switch s.Auth {
	case AuthModeBearer, AuthModeXAPIKey, AuthModeNone:
	case AuthModeHeader:
		if !headerNameRe.MatchString(s.AuthHeaderName) || forbiddenExtraHeaders[strings.ToLower(s.AuthHeaderName)] {
			return fmt.Errorf("%w: invalid auth_header_name", ErrProviderInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported auth mode %q", ErrProviderInvalid, s.Auth)
	}
	return nil
}

func validateSpecHeaders(headers map[string]string, authHeader string) error {
	if len(headers) > maxExtraHdrs {
		return fmt.Errorf("%w: too many extra headers", ErrProviderInvalid)
	}
	lowerAuth := strings.ToLower(strings.TrimSpace(authHeader))
	for k, v := range headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !headerNameRe.MatchString(k) || forbiddenExtraHeaders[lk] || (lowerAuth != "" && lk == lowerAuth) {
			return fmt.Errorf("%w: forbidden or invalid header %q", ErrProviderInvalid, k)
		}
		if len(v) > maxHeaderVal || strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("%w: invalid header value for %q", ErrProviderInvalid, k)
		}
	}
	return nil
}

// InferVendorFamily resolves the logical model vendor family for provenance checks.
func InferVendorFamily(spec ProviderSpec, model string) string {
	if mp := inferModelVendor(model); mp != "" {
		return mp
	}
	vf := strings.ToLower(strings.TrimSpace(spec.VendorFamily))
	if vf != "" && vf != "custom" && vf != "gateway" && vf != "unknown" {
		return vf
	}
	return spec.ID
}

func inferModelVendor(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ""
	}
	if p := provenance.ModelProvider(m); p != "" && p != "unknown" {
		return p
	}
	switch {
	case strings.Contains(m, "llama") || strings.HasPrefix(m, "meta/"):
		return "meta"
	case strings.Contains(m, "mistral") || strings.Contains(m, "mixtral") || strings.Contains(m, "codestral"):
		return "mistral"
	case strings.Contains(m, "command-r") || strings.HasPrefix(m, "cohere/"):
		return "cohere"
	case strings.Contains(m, "nemotron") || strings.HasPrefix(m, "nvidia/"):
		return "nvidia"
	case strings.Contains(m, "phi-") || strings.HasPrefix(m, "microsoft/"):
		return "microsoft"
	default:
		return ""
	}
}

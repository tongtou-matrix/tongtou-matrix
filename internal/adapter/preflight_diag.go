package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

var (
	// ErrUserConfirmationRequired rejects any connectivity probe that was not explicitly requested.
	ErrUserConfirmationRequired = errors.New("connectivity check requires user confirmation")
	// ErrUnknownPreflightRoute means the id is not one of the 11 catalog routes.
	ErrUnknownPreflightRoute = errors.New("unknown preflight route")
	// ErrPreflightProberMissing means the caller confirmed a check without a prober.
	ErrPreflightProberMissing = errors.New("preflight prober is missing")
)

// CheckRequest is one user-visible connectivity check.
type CheckRequest struct {
	RouteID       string
	UserInitiated bool
	Seq           uint64
}

// SegmentReport is one of the three diagnosis segments.
type SegmentReport struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Code     string `json:"code"`
	DetailZH string `json:"detail_zh"`
}

// DiagReport is the user-triggered three-segment result. SoftwareFault stays false for network findings.
type DiagReport struct {
	RouteID          string            `json:"route_id"`
	Segments         []SegmentReport   `json:"segments"`
	AdvancedDetailZH string            `json:"advanced_detail_zh,omitempty"`
	SoftwareFault    bool              `json:"software_fault"`
	Event            ipc.EventEnvelope `json:"event"`
}

// RouteProber is the injectable local and network probe. Tests use a fake. Production uses LiveRouteProber.
type RouteProber interface {
	BinaryFound(ctx context.Context, cli string) bool
	CLILoginPresent(ctx context.Context, routeID string) bool
	APIEnvPresent(ctx context.Context, routeID string) bool
	LoopbackStatus(ctx context.Context, rawURL string) (int, error)
	HostReachable(ctx context.Context, host string) bool
	EndpointStatus(ctx context.Context, routeID string) (int, error)
}

// RunUserTriggeredConnectivityCheck refuses to probe unless the user confirmed this call.
func RunUserTriggeredConnectivityCheck(ctx context.Context, req CheckRequest, p RouteProber) (DiagReport, error) {
	if !req.UserInitiated {
		return DiagReport{}, ErrUserConfirmationRequired
	}
	if p == nil {
		return DiagReport{}, ErrPreflightProberMissing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	route, ok := FindRoute(req.RouteID)
	if !ok {
		return DiagReport{}, ErrUnknownPreflightRoute
	}
	local := probeLocal(ctx, route, p)
	network, advanced := probeNetwork(ctx, route, p)
	endpoint := probeEndpoint(ctx, route, p, network.OK, local)
	rep := DiagReport{
		RouteID:          route.Entry.ID,
		Segments:         []SegmentReport{local, network, endpoint},
		AdvancedDetailZH: advanced,
		SoftwareFault:    false,
	}
	seq := req.Seq
	if seq == 0 {
		seq = 1
	}
	rep.Event = ipc.EventEnvelope{
		SchemaVersion: ipc.EventSchemaV1,
		Seq:           seq,
		Kind:          ipc.EventConnectivityChecked,
		RouteID:       route.Entry.ID,
		UserInitiated: true,
		Summary:       diagSummary(rep),
		OccurredAt:    time.Now().UTC(),
	}
	if err := rep.Event.Validate(); err != nil {
		return DiagReport{}, err
	}
	return rep, nil
}

func probeLocal(ctx context.Context, route CatalogRoute, p RouteProber) SegmentReport {
	if route.LoopbackURL != "" {
		raw := route.LoopbackURL + "/api/ps"
		status, err := p.LoopbackStatus(ctx, raw)
		if err != nil || status != http.StatusOK {
			return SegmentReport{Name: "local", OK: false, Code: "ollama_unconfirmed", DetailZH: "尚未确认 127.0.0.1:11434/api/ps。"}
		}
		return SegmentReport{Name: "local", OK: true, Code: "ollama_ps", DetailZH: "已读到 127.0.0.1:11434/api/ps。"}
	}
	found := false
	if route.CLIName != "" {
		found = p.BinaryFound(ctx, route.CLIName)
	}
	login := p.CLILoginPresent(ctx, route.Entry.ID)
	apiEnv := p.APIEnvPresent(ctx, route.Entry.ID)
	if route.CLIName != "" && found && !login {
		return SegmentReport{Name: "local", OK: false, Code: "cli_unverified", DetailZH: "已发现本机命令，但未确认 CLI 登录态。API 环境变量不能代替登录态，也不能仅凭命令存在判定可用。"}
	}
	if route.CLIName != "" && !found && apiEnv && !login {
		return SegmentReport{Name: "local", OK: false, Code: "api_env_only", DetailZH: "只看到 API 环境变量，未确认 CLI 登录态。"}
	}
	if !found && !login && !apiEnv {
		return SegmentReport{Name: "local", OK: false, Code: "local_missing", DetailZH: "未确认本机命令、CLI 登录态或 API 环境变量。"}
	}
	if route.CLIName != "" && !found {
		return SegmentReport{Name: "local", OK: false, Code: "cli_missing", DetailZH: "已看到 CLI 登录痕迹，但未发现本机命令。"}
	}
	if route.CLIName == "" && apiEnv {
		return SegmentReport{Name: "local", OK: true, Code: "api_env_present", DetailZH: "已看到 API 环境变量。这只说明本地有键，端点仍要单独诊断。"}
	}
	return SegmentReport{Name: "local", OK: true, Code: "local_ready", DetailZH: "已看到本机命令和本地凭据文件痕迹。会话是否仍然有效，仍须实测。"}
}

func probeNetwork(ctx context.Context, route CatalogRoute, p RouteProber) (SegmentReport, string) {
	if route.LoopbackURL != "" {
		return SegmentReport{Name: "network", OK: true, Code: "loopback_only", DetailZH: "该路线只访问 127.0.0.1，不外发。"}, ""
	}
	if route.ProbeGstatic && !p.HostReachable(ctx, "gstatic.com") {
		return SegmentReport{
			Name: "network", OK: false, Code: "gstatic_environment",
			DetailZH: "gstatic.com 不可达。这是网络、代理或 DoH 环境问题，不要归因到本程序。",
		}, "高级诊断：检查系统代理、DNS over HTTPS，以及到 gstatic.com 的连通性。首屏不写代理拓扑。"
	}
	if route.ProbeHost == "" || !p.HostReachable(ctx, route.ProbeHost) {
		return SegmentReport{Name: "network", OK: false, Code: "route_network", DetailZH: "所选路线的端点主机不可达。先核对网络与代理，再重试。"}, "高级诊断：只诊断当前这条路线的主机。首屏不写代理拓扑。"
	}
	return SegmentReport{Name: "network", OK: true, Code: "route_reachable", DetailZH: "所选路线的端点主机可达。"}, ""
}

func probeEndpoint(ctx context.Context, route CatalogRoute, p RouteProber, networkOK bool, local SegmentReport) SegmentReport {
	if route.LoopbackURL != "" {
		return SegmentReport{Name: "endpoint", OK: local.OK, Code: local.Code, DetailZH: local.DetailZH}
	}
	if !networkOK {
		return SegmentReport{Name: "endpoint", OK: false, Code: "skipped", DetailZH: "网络段未通过，未探测业务端点。"}
	}
	status, err := p.EndpointStatus(ctx, route.Entry.ID)
	if err != nil {
		return SegmentReport{Name: "endpoint", OK: false, Code: "endpoint_unreachable", DetailZH: "端点没有返回 HTTP 状态。"}
	}
	if route.DomesticSplit {
		return classifyDomestic(status)
	}
	if status >= 200 && status < 300 {
		return SegmentReport{Name: "endpoint", OK: true, Code: "endpoint_ok", DetailZH: "端点已应答。"}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return SegmentReport{Name: "endpoint", OK: false, Code: "auth_rejected", DetailZH: fmt.Sprintf("HTTP %d。可能原因：凭据未被接受。未鉴权探测不能单独证实资格或费用。", status)}
	}
	return SegmentReport{Name: "endpoint", OK: false, Code: "endpoint_http", DetailZH: fmt.Sprintf("端点返回 HTTP %d。", status)}
}

func classifyDomestic(status int) SegmentReport {
	switch status {
	case http.StatusUnauthorized:
		return SegmentReport{Name: "endpoint", OK: false, Code: "coding_plan_mismatch", DetailZH: "HTTP 401。可能原因：普通按量端点与 Coding Plan 专属端点的密钥不一致。未鉴权探测不能单独证实凭据或套餐错误。"}
	case http.StatusForbidden:
		return SegmentReport{Name: "endpoint", OK: false, Code: "regional_key_isolation", DetailZH: "HTTP 403。可能原因：国内外区域密钥与端点区域不一致。这是条件性诊断，不是已证实的套餐错误。"}
	case http.StatusNotFound:
		return SegmentReport{Name: "endpoint", OK: false, Code: "endpoint_product_mismatch", DetailZH: "HTTP 404。可能原因：普通按量端点与 Coding Plan 专属端点不是同一条路径。未鉴权探测不能单独证实套餐错误。"}
	default:
		if status >= 200 && status < 300 {
			return SegmentReport{Name: "endpoint", OK: true, Code: "endpoint_ok", DetailZH: "端点已应答。产品线是否匹配仍须人工核对。"}
		}
		return SegmentReport{Name: "endpoint", OK: false, Code: "endpoint_http", DetailZH: fmt.Sprintf("端点返回 HTTP %d。", status)}
	}
}

func diagSummary(rep DiagReport) string {
	for _, seg := range rep.Segments {
		if seg.Code == "gstatic_environment" {
			return "用户已确认的连通诊断：gstatic.com 不可达，属于网络、代理或 DoH 环境"
		}
	}
	return "用户已确认的连通诊断已完成"
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// preflightHTTP never follows redirects and uses the process proxy environment as-is.
var preflightHTTP = &http.Client{
	Timeout:       3 * time.Second,
	CheckRedirect: refuseRedirect,
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
	},
}

var authEnv = map[string]string{
	"cli:grok":     "XAI_API_KEY",
	"cli:codex":    "OPENAI_API_KEY",
	"cli:claude":   "ANTHROPIC_API_KEY",
	"cli:gemini":   "GEMINI_API_KEY",
	"api:deepseek": "DEEPSEEK_API_KEY",
	"cli:qwen":     "DASHSCOPE_API_KEY",
	"cli:kimi":     "MOONSHOT_API_KEY",
	"api:glm":      "ZHIPU_API_KEY",
	"api:minimax":  "MINIMAX_API_KEY",
	"api:doubao":   "ARK_API_KEY",
}

// cliCredFiles are regular JSON files that can show a login trace.
// config.toml, settings.json, an empty directory, and a keychain-only login are absent.
// gemini, qwen, and kimi have no confirmed separate credential file here, so they stay false.
var cliCredFiles = map[string][]string{
	"cli:grok":   {".grok/auth.json"},
	"cli:codex":  {".codex/auth.json"},
	"cli:claude": {".claude/.credentials.json"},
}

// LiveRouteProber is the production prober. Callers must not use it until the user confirms.
type LiveRouteProber struct{}

func (LiveRouteProber) BinaryFound(_ context.Context, cli string) bool {
	if cli == "" {
		return false
	}
	_, err := exec.LookPath(cli)
	return err == nil
}

func (LiveRouteProber) APIEnvPresent(_ context.Context, routeID string) bool {
	name := authEnv[routeID]
	return name != "" && strings.TrimSpace(os.Getenv(name)) != ""
}

// LiveLocalFacts reads commands, login files, and environment variables. It does not dial.
func LiveLocalFacts() LocalFacts {
	p := LiveRouteProber{}
	return LocalFacts{
		BinaryFound: func(cli string) bool { return p.BinaryFound(context.Background(), cli) },
		CLILogin:    func(id string) bool { return p.CLILoginPresent(context.Background(), id) },
		APIEnv:      func(id string) bool { return p.APIEnvPresent(context.Background(), id) },
	}
}

// CLILoginPresent is true only when a listed file is JSON with a non-empty login field.
// The read is capped and cleared. An API environment variable does not count.
func (LiveRouteProber) CLILoginPresent(_ context.Context, routeID string) bool {
	rels := cliCredFiles[routeID]
	if len(rels) == 0 {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	for _, rel := range rels {
		if credentialFileHasLogin(filepath.Join(home, rel)) {
			return true
		}
	}
	return false
}

func credentialFileHasLogin(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
		return false
	}
	buf, err := io.ReadAll(io.LimitReader(f, 64<<10))
	defer clear(buf)
	if err != nil || len(buf) == 0 {
		return false
	}
	return jsonHasLoginTrace(buf)
}

func jsonHasLoginTrace(buf []byte) bool {
	var v any
	if err := json.Unmarshal(buf, &v); err != nil {
		return false
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return false
	}
	return valueHasLogin(obj, 0)
}

func valueHasLogin(v any, depth int) bool {
	if depth > 4 {
		return false
	}
	switch n := v.(type) {
	case map[string]any:
		for key, child := range n {
			if loginLeaf(key) && nonEmptyLoginString(child) {
				return true
			}
			if valueHasLogin(child, depth+1) {
				return true
			}
		}
	case []any:
		for _, child := range n {
			if valueHasLogin(child, depth+1) {
				return true
			}
		}
	}
	return false
}

func loginLeaf(key string) bool {
	switch key {
	case "access_token", "refresh_token", "id_token", "api_key", "accessToken", "refreshToken", "apiKey":
		return true
	default:
		return false
	}
}

func nonEmptyLoginString(v any) bool {
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) != ""
}

func (LiveRouteProber) LoopbackStatus(ctx context.Context, rawURL string) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() != "127.0.0.1" || strings.Contains(strings.ToLower(rawURL), "localhost") {
		return 0, errors.New("loopback probe only allows 127.0.0.1")
	}
	return doStatus(ctx, rawURL)
}

func (LiveRouteProber) HostReachable(ctx context.Context, host string) bool {
	if host == "" || strings.Contains(host, "/") || strings.EqualFold(host, "localhost") {
		return false
	}
	status, err := doStatus(ctx, "https://"+host+"/")
	return err == nil && status > 0
}

func (LiveRouteProber) EndpointStatus(ctx context.Context, routeID string) (int, error) {
	route, ok := FindRoute(routeID)
	if !ok || route.EndpointURL == "" {
		return 0, errors.New("route has no endpoint path")
	}
	u, err := url.Parse(route.EndpointURL)
	if err != nil || u.Hostname() == "" || strings.EqualFold(u.Hostname(), "localhost") || u.Path == "" || u.Path == "/" {
		return 0, errors.New("endpoint must name a non-root path")
	}
	return doStatus(ctx, route.EndpointURL)
}

func doStatus(ctx context.Context, rawURL string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := preflightHTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return resp.StatusCode, nil
}

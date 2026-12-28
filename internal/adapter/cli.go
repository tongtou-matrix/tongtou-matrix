package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var ErrUnsupportedPlatformIsolation = errors.New("platform isolation unsupported")

func safeCommandPath(executable, resolvedPath string) string {
	var dirs []string
	seen := make(map[string]bool)
	add := func(dir string, checkPerm bool) {
		dir = strings.TrimSpace(dir)
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(dir)
		}
		if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir ||
			strings.ContainsAny(dir, "\x00\r\n"+string(os.PathListSeparator)) || seen[key] {
			return
		}
		if checkPerm {
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0002 != 0) {
				return
			}
		}
		seen[key] = true
		dirs = append(dirs, dir)
	}
	for _, candidate := range []string{resolvedPath, executable} {
		if candidate != "" && filepath.IsAbs(candidate) {
			add(filepath.Dir(candidate), true)
		}
	}
	if runtime.GOOS != "windows" {
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			add(dir, true)
		}
	}
	if runtime.GOOS != "windows" {
		for _, sysDir := range []string{"/opt/homebrew/bin", "/home/linuxbrew/.linuxbrew/bin", "/run/current-system/sw/bin"} {
			add(sysDir, true)
		}
		for _, fallback := range []string{"/usr/local/bin", "/usr/bin", "/bin"} {
			add(fallback, false)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// runCommand invokes an explicitly configured CLI without a shell.
func runCommand(ctx context.Context, executable string, args []string, input []byte) ([]byte, error) {
	if executable == "" || strings.ContainsAny(executable, "\x00\n") {
		return nil, ErrAdapterUnavailable
	}
	cli, err := ResolveCLI(executable)
	if err != nil {
		return nil, err
	}
	cmd := cli.CommandContext(ctx, args...)
	cmd.Stdin = CLIInput(input)
	key := "PATH"
	if runtime.GOOS == "windows" {
		for _, kv := range os.Environ() {
			if k, _, _ := strings.Cut(kv, "="); strings.EqualFold(k, "PATH") {
				key = k
				break
			}
		}
	}
	env := []string{key + "=" + safeCommandPath(cli.Path, cmd.Path), "LANG=C"}
	if runtime.GOOS == "windows" {
		if sysRoot, ok := os.LookupEnv("SystemRoot"); ok && !strings.ContainsAny(sysRoot, "\x00\r\n") {
			env = append(env, "SystemRoot="+sysRoot)
		}
	}
	cmd.Env = MergeCLIEnv(env)
	if !cli.Current("") {
		return nil, ErrAdapterUnavailable
	}
	return cmd.CombinedOutput()
}

type cliAdapter struct {
	mu          sync.Mutex
	provider    string
	destination string
	path        string
	schema      string
	runner      CommandRunner
	receipts    map[string]Receipt
	stopped     bool
}

func newCLIAdapter(provider, destination, path, schema string, run CommandRunner) *cliAdapter {
	if run == nil {
		run = runCommand
	}
	return &cliAdapter{provider: provider, destination: destination, path: path, schema: schema, runner: run, receipts: make(map[string]Receipt)}
}

func (a *cliAdapter) Capabilities(context.Context) (CapManifest, error) {
	if a.path == "" || a.schema == "" {
		return CapManifest{}, ErrAdapterUnavailable
	}
	return CapManifest{Provider: a.provider, DispatchMode: "stream_json", EffectiveMaxRisk: protocol.RiskR0,
		TransportKind: TransportOfficialCLI, AuthBinding: AuthOfficialCLISession, Destination: a.destination,
		BillingMode: BillingSubscriptionQuota, CapabilityVersion: "v1",
		ProviderAtMostOnceGuaranteed: false, RequiresNetwork: true, ReachableProviders: []string{a.provider}, VerifiedAt: time.Now().UTC()}, nil
}

func (a *cliAdapter) Dispatch(ctx context.Context, env protocol.Envelope) (DispatchResult, error) {
	if !hasDispatchPermit(ctx) {
		return DispatchResult{}, ErrDispatchPermitRequired
	}
	if err := env.Validate(); err != nil {
		return DispatchResult{}, err
	}
	a.mu.Lock()
	stopped := a.stopped
	a.mu.Unlock()
	if stopped || a.path == "" || a.schema == "" {
		return DispatchResult{}, ErrAdapterUnavailable
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return DispatchResult{}, err
	}
	// The fixed schema is a local file supplied by trusted assembly, never by the envelope.
	args := []string{"--output", "stream_json", "--json-schema", a.schema}
	out, err := a.runner(ctx, a.path, args, payload)
	if err != nil {
		return DispatchResult{}, fmt.Errorf("%s dispatch failed: %w", a.provider, err)
	}
	if len(out) == 0 {
		return DispatchResult{}, ErrExternalIndeterminate
	}
	r := Receipt{ExternalID: env.EnvelopeID, Phase: "receipt", Summary: "provider response received", At: time.Now().UTC()}
	a.mu.Lock()
	a.receipts[env.EnvelopeID] = r
	a.mu.Unlock()
	return DispatchResult{ExternalID: env.EnvelopeID, Phase: "receipt", Receipt: r}, nil
}

func (a *cliAdapter) PollReceipt(_ context.Context, extID string) (Receipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.receipts[extID]
	if !ok {
		return Receipt{}, ErrExternalIndeterminate
	}
	return r, nil
}

func (a *cliAdapter) Interrupt(context.Context, bool) error {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
	return nil
}

type AgyAdapter struct{ *cliAdapter }
type GrokAdapter struct{ *cliAdapter }

func NewAgyAdapter(path, schema string, run CommandRunner) *AgyAdapter {
	return &AgyAdapter{newCLIAdapter("google", "https://generativelanguage.googleapis.com", path, schema, run)}
}

func NewGrokAdapter(path, schema string, run CommandRunner) *GrokAdapter {
	return &GrokAdapter{newCLIAdapter("xai", "https://api.x.ai", path, schema, run)}
}

// CodexAdapter cannot invoke codex exec in this Slice; all dispatch attempts fail closed.
type CodexAdapter struct{}

func (CodexAdapter) Capabilities(context.Context) (CapManifest, error) {
	return CapManifest{Provider: "openai", DispatchMode: "disabled", EffectiveMaxRisk: protocol.RiskR0,
		ProviderAtMostOnceGuaranteed: false, ReachableProviders: []string{"openai"}, VerifiedAt: time.Now().UTC()}, nil
}
func (CodexAdapter) Dispatch(context.Context, protocol.Envelope) (DispatchResult, error) {
	return DispatchResult{}, ErrCodexExecForbidden
}
func (CodexAdapter) PollReceipt(context.Context, string) (Receipt, error) {
	return Receipt{}, ErrCodexExecForbidden
}
func (CodexAdapter) Interrupt(context.Context, bool) error { return nil }

// SupervisorDirect is a trusted MCP supervisor transport; no nested CLI fallback is allowed.
type SupervisorDirect interface {
	Dispatch(context.Context, protocol.Envelope) (DispatchResult, error)
	PollReceipt(context.Context, string) (Receipt, error)
	Interrupt(context.Context, bool) error
}

type ProviderStatusError struct {
	StatusCode int
	RetryAfter time.Duration
}

func (e ProviderStatusError) Error() string { return fmt.Sprintf("provider status %d", e.StatusCode) }

type ClaudeAdapter struct {
	mu         sync.Mutex
	supervisor SupervisorDirect
	stopped    bool
	backoff    time.Time
}

func NewClaudeAdapter(s SupervisorDirect) *ClaudeAdapter { return &ClaudeAdapter{supervisor: s} }
func (a *ClaudeAdapter) Capabilities(context.Context) (CapManifest, error) {
	if a.supervisor == nil {
		return CapManifest{}, ErrAdapterUnavailable
	}
	return CapManifest{Provider: "anthropic", DispatchMode: "mcp_supervisor_direct", EffectiveMaxRisk: protocol.RiskR0,
		TransportKind: TransportSupervisorDirect, AuthBinding: AuthSupervisor, BillingMode: BillingSubscriptionQuota,
		Destination: "https://api.anthropic.com", CapabilityVersion: "v1",
		ProviderAtMostOnceGuaranteed: false, RequiresNetwork: true, ReachableProviders: []string{"anthropic"}, VerifiedAt: time.Now().UTC()}, nil
}
func (a *ClaudeAdapter) Dispatch(ctx context.Context, env protocol.Envelope) (DispatchResult, error) {
	if !hasDispatchPermit(ctx) {
		return DispatchResult{}, ErrDispatchPermitRequired
	}
	if err := env.Validate(); err != nil {
		return DispatchResult{}, err
	}
	a.mu.Lock()
	blocked := a.stopped || time.Now().Before(a.backoff)
	a.mu.Unlock()
	if blocked || a.supervisor == nil {
		return DispatchResult{}, ErrAdapterUnavailable
	}
	r, err := a.supervisor.Dispatch(ctx, env)
	var status ProviderStatusError
	if errors.As(err, &status) {
		a.mu.Lock()
		switch status.StatusCode {
		case 401, 403:
			a.stopped = true
		case 429:
			delay := status.RetryAfter
			if delay <= 0 {
				delay = time.Minute
			}
			a.backoff = time.Now().Add(delay)
		}
		a.mu.Unlock()
	}
	return r, err
}
func (a *ClaudeAdapter) PollReceipt(ctx context.Context, id string) (Receipt, error) {
	if !hasDispatchPermit(ctx) {
		return Receipt{}, ErrDispatchPermitRequired
	}
	if a.supervisor == nil {
		return Receipt{}, ErrAdapterUnavailable
	}
	return a.supervisor.PollReceipt(ctx, id)
}
func (a *ClaudeAdapter) Interrupt(ctx context.Context, hard bool) error {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
	if a.supervisor == nil {
		return nil
	}
	return a.supervisor.Interrupt(ctx, hard)
}

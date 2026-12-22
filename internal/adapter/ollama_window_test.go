package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type ollamaDoer func(*http.Request) (*http.Response, error)

func loadedPS(window int, digest string) string {
	return fmt.Sprintf(`{"models":[{"name":"a:latest","context_length":%d,"digest":%q}]}`, window, digest)
}

func TestOllamaDispatcherLedger(t *testing.T) {
	st := NewMemoryDispatchStore()
	if err := st.CreateTask("task", "synthetic", "lead", "stage", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(st)
	a, err := NewOpenAICompatFromPreset("ollama", "a", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cap, err := a.Capabilities(t.Context())
	if err != nil || d.BindSeat("agy", a, cap) != nil {
		t.Fatal("binding failed")
	}
	req := DispatchRequest{Envelope: testEnvelope("envelope-001"), Risk: protocol.RiskR0,
		ExternalActionID: "action-001", IdempotencyKey: "idem-001", RouteKey: "local:ollama", Destination: cap.Destination}
	a.client = psFixture(t, `{"models":[]}`)
	_, err = d.Dispatch(t.Context(), req)
	if gate, ok := errors.AsType[*OllamaError](err); !ok || gate.Budget.Code != OllamaUnknown {
		t.Fatal(err)
	}
	if _, err = st.GetExternalAction(req.ExternalActionID); !errors.Is(err, ErrDispatchNotFound) {
		t.Fatal("premature action")
	}
	calls := 0
	a.client = ollamaDoer(func(r *http.Request) (*http.Response, error) {
		calls++
		n := 32768
		if calls == 2 {
			n = 512
		}
		return psFixture(t, loadedPS(n, strings.Repeat("a", 64)))(r)
	})
	_, err = d.Dispatch(t.Context(), req)
	action, readErr := st.GetExternalAction(req.ExternalActionID)
	if !errors.Is(err, ErrExternalIndeterminate) || readErr != nil || action.Phase != "indeterminate" || calls != 2 {
		t.Fatal(err, action.Phase, calls)
	}
}

func (f ollamaDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func psResponse(s string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(s))}
}

func psFixture(t *testing.T, raw string) ollamaDoer {
	return func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > 2*time.Second || r.Body != nil || r.Method != "GET" ||
			r.URL.String() != "http://127.0.0.1:11434/api/ps" || len(r.Header) != 0 {
			t.Fatal("unexpected probe")
		}
		return psResponse(raw), nil
	}
}

func TestOllamaLoadedWindow(t *testing.T) {
	const digest = `"digest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"`
	for _, tc := range []struct {
		row    string
		ram    uint64
		window int64
		clue   bool
	}{
		{`{"model":"a:latest","context_length":32768,"size":1,` + digest + `}`, 8, 32768, false},
		{`{"name":"a","context_length":4096,` + digest + `},{"name":"a:x","context_length":123}`, 32, 4096, false},
		{`{"name":"a","size":99999999999,` + digest + `}`, 23, 0, true},
		{`{"name":"a","context_length":null,` + digest + `}`, 23, 0, true},
		{`{"name":"a","size":1,` + digest + `}`, 24, 0, false},
		{`{"name":"a","context_length":4096,"digest":"bad"}`, 8, 0, false},
		{`{"name":"a"}`, 0, 0, false},
		{`{"name":"a:other","context_length":1024}`, 16, 0, false},
		{`{"name":"a","model":"a:other","context_length":1024}`, 16, 0, false},
		{`{"name":"a"},{"name":"a:latest","context_length":1024}`, 16, 0, false},
		{`{"name":"a","context_length":1024,"remote_host":"remote"}`, 16, 0, false},
		{`{"name":"a","context_length":1024,"expires_at":"2020-01-01T00:00:00Z"}`, 16, 0, false},
		{`{"name":"a","context_length":1024,"context_length":9999}`, 16, 0, false},
		{`{"name":"a","context_length":-1,` + digest + `}`, 8, 0, false},
		{`{"name":"a","context_length":1.5}`, 8, 0, false},
		{`{"name":"a","context_length":999999999999999999999}`, 8, 0, false},
		{"", 8, 0, false},
	} {
		got := loadedWindow([]byte(`{"models":[`+tc.row+`]}`), "a", tc.ram<<30, time.Now())
		if got.Window != tc.window || got.Clue4K != tc.clue || (got.Reason == "") != (tc.window > 0) {
			t.Errorf("%s RAM=%d: %+v", tc.row, tc.ram, got)
		}
	}
}

func TestOllamaWireBudget(t *testing.T) {
	raw := []byte(`{"model":"a","max_tokens":1024,"messages":[{"role":"user","content":"中🌊\n\""},{"role":"assistant","content":"","tool_calls":[{}]},{"role":"tool","content":"ok"}],"tools":[{}],"tool_choice":"auto"}`)
	tools := int64(len(`[{}]{"role":"tool","content":"ok"}[{}]"auto"`))
	original := bytes.Clone(raw)
	for _, delta := range []int64{-1, 0, 1} {
		total := int64(len(raw)) + 1024 + 256 + 16*3
		f := psFixture(t, loadedPS(int(total+delta), strings.Repeat("a", 64)))
		b, err := CheckOllamaRound(t.Context(), f, "a", raw, nil)
		if b.CountMode != "byte_estimate" || b.InputEstimate+b.ToolEstimate != int64(len(raw)) || b.ToolEstimate != tools ||
			b.Total != total || (err != nil) != (delta < 0) || (b.Code == OllamaOver) != (delta < 0) || !bytes.Equal(raw, original) {
			t.Fatalf("delta %d: %+v, %v", delta, b, err)
		}
	}
	for _, bad := range []string{"{}", string(raw) + "{}", strings.Replace(string(raw), "1024", "1025", 1)} {
		if b, err := CheckOllamaRound(t.Context(), nil, "a", []byte(bad), nil); err == nil || b.Code != OllamaInvalid {
			t.Fatal(b)
		}
	}
}

func TestOllamaNullToolContent(t *testing.T) {
	const calls = `[{"id":"call_1","type":"function","function":{"name":"sample","arguments":"{}"}}]`
	for _, tc := range []struct {
		role, calls string
		valid       bool
	}{
		{"assistant", calls, true}, {"assistant", "null", false}, {"assistant", "[]", false},
		{"assistant", "[null]", false}, {"assistant", "{}", false}, {"assistant", "", false},
		{"tool", calls, false}, {"user", calls, false}, {"system", calls, false},
	} {
		msg := `{"role":"` + tc.role + `","content":null`
		if tc.calls != "" {
			msg += `,"tool_calls":` + tc.calls
		}
		raw := []byte(`{"model":"a","max_tokens":1024,"messages":[` + msg + `}]}`)
		b, ok := wireBudget("a", raw)
		if ok != tc.valid || ok && (b.ToolEstimate != int64(len(calls)) || b.InputEstimate+b.ToolEstimate != int64(len(raw))) {
			t.Errorf("%s: valid=%v budget=%+v", msg, ok, b)
		}
	}
}

func TestOllamaPreflightRequiresDigest(t *testing.T) {
	a, err := NewOpenAICompatFromPreset("ollama", "a", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvelope("envelope-1")
	for _, ps := range []string{`{"models":[{"name":"a","context_length":32768}]}`, loadedPS(32768, ""), loadedPS(32768, " \t ")} {
		for _, ram := range []uint64{0, 8 << 30, 24 << 30} {
			w := loadedWindow([]byte(ps), "a", ram, time.Now())
			if w.Window != 0 || w.Reason != "digest_missing" || w.Clue4K != (ram == 8<<30) {
				t.Fatalf("unexpected missing digest sample: %+v", w)
			}
		}
		a.client = psFixture(t, ps)
		_, err = a.preflightLocal(t.Context(), env)
		if gate, ok := errors.AsType[*OllamaError](err); !ok || gate.Budget.Code != OllamaUnknown || gate.Budget.Reason != "digest_missing" {
			t.Fatal("automatic preflight accepted missing digest", err)
		}
	}
	a.client = psFixture(t, loadedPS(32768, strings.Repeat("a", 64)))
	ctx, err := a.preflightLocal(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	a.client = psFixture(t, loadedPS(32768, strings.Repeat("b", 64)))
	_, err = a.localBody(ctx, env)
	if gate, ok := errors.AsType[*OllamaError](err); !ok || gate.Budget.Code != OllamaChanged {
		t.Fatal("same model and window with changed digest", err)
	}
}

func TestOllamaUnknown(t *testing.T) {
	raw, _ := OllamaEnvelope("a", testEnvelope("envelope-1"))
	for _, f := range []ollamaDoer{
		psFixture(t, `{"models":[]}`), psFixture(t, `{"models":[{"model":"a"}]}`),
		psFixture(t, `{"models":[]}{}`), psFixture(t, strings.Repeat(" ", 1<<20)+`{}`),
		func(*http.Request) (*http.Response, error) { return nil, errors.New("secret upstream error") },
		func(*http.Request) (*http.Response, error) { r := psResponse("{}"); r.StatusCode = 302; return r, nil },
	} {
		b, err := CheckOllamaRound(t.Context(), f, "a", raw, nil)
		if err == nil || b.Code != OllamaUnknown || !strings.Contains(err.Error(), "ollama ps") || strings.Contains(err.Error(), "secret") {
			t.Fatal(b, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckOllamaRound(ctx, nil, "a", raw, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestOllamaConfirmDrift(t *testing.T) {
	for _, kind := range []string{"window", "payload", "digest", "refused", "remote"} {
		raw, _ := OllamaEnvelope("a", testEnvelope("envelope-1"))
		calls := 0
		f := ollamaDoer(func(r *http.Request) (*http.Response, error) {
			calls++
			n, d := 1024, "a"
			if calls > 1 && kind == "window" {
				n++
			}
			if calls > 1 && kind == "digest" {
				d = "b"
			}
			if kind == "remote" {
				return psResponse(`{"models":[{"name":"a","remote_model":"a"}]}`), nil
			}
			return psResponse(fmt.Sprintf(`{"models":[{"name":"a","context_length":%d,"digest":"%s"}]}`, n, strings.Repeat(d, 64))), nil
		})
		b, err := CheckOllamaRound(t.Context(), f, "a", raw, func(ctx context.Context, b WindowBudget) bool {
			if kind == "remote" || b.Code != OllamaOver {
				t.Fatal(kind, b)
			}
			if kind == "payload" {
				raw[0] = ' '
			}
			return kind != "refused"
		})
		if err == nil || (kind == "remote" && b.Code != OllamaRemote) || (kind == "refused" && calls != 1) || (kind == "digest" && b.Code != OllamaChanged) {
			t.Fatal(kind, b)
		}
	}
	// Healthy window (b.Code == "") must proceed without prompting confirmation.
	raw, _ := OllamaEnvelope("a", testEnvelope("envelope-healthy"))
	prompted := false
	healthy := psFixture(t, loadedPS(32768, strings.Repeat("a", 64)))
	if b, err := CheckOllamaRound(t.Context(), healthy, "a", raw, func(context.Context, WindowBudget) bool {
		prompted = true
		return false
	}); err != nil || b.Code != "" || prompted {
		t.Fatalf("healthy window should not prompt: prompted=%v b=%+v err=%v", prompted, b, err)
	}
}

func TestOllamaDispatchFrozenOnce(t *testing.T) {
	a, err := NewOpenAICompatFromPreset("ollama", "a", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.client.(*http.Client).Transport.(*gatewayTransport); !ok {
		t.Fatal("unprotected client")
	}
	env := testEnvelope("ollama-envelope")
	want, _ := OllamaEnvelope("a", env)
	posts := 0
	a.client = ollamaDoer(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" {
			return psFixture(t, loadedPS(32768, strings.Repeat("a", 64)))(r)
		}
		posts++
		raw, _ := io.ReadAll(r.Body)
		if !bytes.Equal(raw, want) || r.Header.Get("Authorization") != "" || r.URL.String() != a.endpoint {
			t.Fatal("wire changed")
		}
		return psResponse(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`), nil
	})
	ctx, err := a.preflightLocal(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Dispatch(authorizedContext(ctx), env); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Dispatch(authorizedContext(ctx), env); err == nil || posts != 1 {
		t.Fatal("replay")
	}
	var reply openAIResponse
	if json.Unmarshal([]byte(`{"choices":[{"finish_reason":"length","message":{"content":"partial"}}]}`), &reply) != nil ||
		completeLocalReply(reply) {
		t.Fatal("partial reply accepted")
	}
}

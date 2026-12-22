package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

func ollamaFixture(t *testing.T, w http.ResponseWriter, r *http.Request, model string, n int) {
	t.Helper()
	if r.Method != "GET" || r.URL.String() != "http://127.0.0.1:11434/api/ps" ||
		r.Header.Get("Authorization") != "" || r.Body != nil {
		t.Error("unexpected probe target, method, credentials or body")
		w.WriteHeader(400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"models":[{"name":%q,"context_length":%d,"digest":%q}]}`, model, n, strings.Repeat("a", 64))
}

func TestOllamaRetryNeedsNewConsent(t *testing.T) {
	a := runApp(t, false)
	posts, confirms := 0, 0
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			ollamaFixture(t, w, r, "a", 1024)
			return
		}
		posts++
		http.Error(w, "unsupported tools", 400)
	}))
	spec := seatExecSpec{Route: "local:ollama", Model: "a", Prompt: "hello",
		PeerTool: func(context.Context, string, string, bool) (string, error) { t.Fatal("tool executed"); return "", nil },
		confirmOllama: func(_ context.Context, b adapter.WindowBudget) bool {
			confirms++
			if (confirms == 1) != (b.ToolEstimate > 0) {
				t.Fatal("tool cost not recalculated")
			}
			return confirms == 1
		}}
	err := a.runStreamHTTP(t.Context(), "ollama", spec, func(string, bool) {})
	if ollamaCode(err) != adapter.OllamaDeclined || confirms != 2 || posts != 1 {
		t.Fatal(err, confirms, posts)
	}
}

func TestOllamaPartialStream(t *testing.T) {
	for _, data := range []string{
		"[DONE]",
		`{"choices":[{"finish_reason":"length"}]}`,
		`{"choices":[{"finish_reason":"stop"}],"usage":{"completion_tokens":1024}}`,
		`{"choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"function":{"name":"tool","arguments":"{"}}]}}]}`,
	} {
		if err := parseOpenAISSEStream(strings.NewReader("data: "+data+"\n\n"), "ollama", func(string, bool) {}); err == nil {
			t.Fatal("partial response accepted", data)
		}
	}
}

func TestOllamaBatchFailClosed(t *testing.T) {
	for _, n := range []int{0, 512} {
		a := runApp(t, false)
		meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if n == 0 {
				w.WriteHeader(503)
				return
			}
			ollamaFixture(t, w, r, "qwen2.5-coder:14b", n)
		}))
		in := runInput{Prompt: "review", Seats: []runSeat{{Route: "sim:offline"}, {Route: "local:ollama"}, {Route: "sim:offline"}}}
		card := runCard(t, a, in)
		var result runResult
		raw := runPost(t, a, "commit", commitRequest{in, card.ID, true}, 200)
		want := adapter.OllamaOver
		if n == 0 {
			want = adapter.OllamaUnknown
		}
		if json.Unmarshal([]byte(raw), &result) != nil || result.Complete || result.OfficialPass || len(result.Seats) != 3 ||
			result.Seats[1].ErrorCode != want || !strings.Contains(result.Warning, "ollama ps") {
			t.Fatal(raw)
		}
		for _, s := range result.Seats {
			if s.Phase != "rejected" || s.Output != "" {
				t.Fatal("sibling dispatched", s)
			}
		}
	}
}

func TestOllamaNoSilentFallback(t *testing.T) {
	a := runApp(t, false)
	t.Setenv("OLLAMA_CONTEXT_LENGTH", "7777")
	prompt := strings.Repeat("中🌊", 1000) + " END"
	attempts := 0
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		ollamaFixture(t, w, r, "a:latest", 4096)
	}))
	spec := seatExecSpec{Route: "local:ollama", Model: "a", Prompt: prompt}
	err := a.runStreamHTTP(t.Context(), "ollama", spec, func(string, bool) { t.Fatal("unexpected output") })
	if ollamaCode(err) != adapter.OllamaOver || attempts != 1 || spec.Prompt != prompt || os.Getenv("OLLAMA_CONTEXT_LENGTH") != "7777" {
		t.Fatal(err, attempts)
	}
	if err = a.checkStreamBatch(t.Context(), []seatExecSpec{{Route: "api:openai"}, spec}); ollamaCode(err) != adapter.OllamaOver {
		t.Fatal(err)
	}
	req := briefSeatDispatch{briefSeat: briefSeat{Route: "local:ollama", Model: "a"}, Prompt: prompt, System: "review"}
	if code := a.checkBriefBatch(t.Context(), []briefSeatDispatch{req}); code != adapter.OllamaOver {
		t.Fatal(code)
	}
	a.listenAddr = "127.0.0.1:11434"
	if err = a.runStreamHTTP(t.Context(), "ollama", spec, func(string, bool) {}); err == nil || attempts != 3 {
		t.Fatal("self connection allowed")
	}
}

func ollamaRequest(t *testing.T, a *webApp, path string, body any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.listenOrigin+"/api/v1/"+path, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	pairedFor(a).sign(req)
	req.Header.Set("Origin", a.listenOrigin)
	req.Header.Set("Content-Type", "application/json")
	// Keep the test server connection separate from the provider fixture.
	c := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func ollamaAnswer(t *testing.T, a *webApp, id, page string, accept bool, want int) {
	t.Helper()
	r := ollamaRequest(t, a, "ollama/confirm", map[string]any{"challenge_id": id, "page": page, "accept": accept})
	defer r.Body.Close()
	if r.StatusCode != want {
		t.Fatalf("confirm status %d want %d", r.StatusCode, want)
	}
}

func TestOllamaInteractiveOnce(t *testing.T) {
	for _, accept := range []bool{false, true} {
		t.Run(fmt.Sprint(accept), func(t *testing.T) {
			a := runApp(t, false)
			var posts atomic.Int32
			prompt := strings.Repeat("本地测试", 500) + " END"
			meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					ollamaFixture(t, w, r, "a:latest", 4096)
					return
				}
				posts.Add(1)
				raw, _ := io.ReadAll(r.Body)
				if r.URL.String() != "http://127.0.0.1:11434/v1/chat/completions" || r.Method != "POST" ||
					r.Header.Get("Authorization") != "" || !strings.Contains(string(raw), prompt) || !strings.Contains(string(raw), `"max_tokens":1024`) {
					t.Error("unexpected model request or truncated prompt")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
			}))
			server := httptest.NewUnstartedServer(a.handler())
			if err := a.bindWeb(server.Listener.Addr().String(), false); err != nil {
				t.Fatal(err)
			}
			server.Start()
			defer server.Close()
			exerciseOllamaStream(t, a, prompt, accept, &posts)
		})
	}
}

func exerciseOllamaStream(t *testing.T, a *webApp, prompt string, accept bool, posts *atomic.Int32) {
	t.Helper()
	page := "01234567-1234-4567-8910-123456789abc"
	in := streamRequest{Mode: "solo", Pipeline: "blind", Prompt: prompt, OllamaPage: page,
		Seats: []streamSeatReq{{Role: "lead", Route: "local:ollama", Model: "a"}}}
	resp := ollamaRequest(t, a, "stream", in)
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	challenged, done := false, false
	for scanner.Scan() {
		if scanner.Text() == "event: window_budget" && scanner.Scan() {
			var ev struct {
				ID      string               `json:"challenge_id"`
				Budget  adapter.WindowBudget `json:"budget"`
				Warning string               `json:"warning"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &ev) != nil || ev.ID == "" ||
				ev.Budget.Total <= 4096 || !strings.Contains(ev.Warning, "4096") || posts.Load() != 0 || challenged {
				t.Fatal(scanner.Text())
			}
			challenged = true
			ollamaAnswer(t, a, ev.ID, "wrong", true, 409)
			ollamaAnswer(t, a, ev.ID, page, accept, 200)
			ollamaAnswer(t, a, ev.ID, page, true, 409)
		}
		if scanner.Text() == "event: done" && scanner.Scan() {
			done = strings.Contains(scanner.Text(), fmt.Sprintf(`"complete":%t`, accept))
		}
	}
	if scanner.Err() != nil || !challenged || !done || posts.Load() > 1 || (posts.Load() == 1) != accept {
		t.Fatalf("challenge=%v done=%v posts=%d status=%d err=%v", challenged, done, posts.Load(), resp.StatusCode, scanner.Err())
	}
}

func TestOllamaUnknownRequiresNewConfirmation(t *testing.T) {
	a := runApp(t, false)
	var posts, prompts int
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.WriteHeader(503)
			return
		}
		posts++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	spec := seatExecSpec{Route: "local:ollama", Model: "a", Prompt: "hello", confirmOllama: func(_ context.Context, b adapter.WindowBudget) bool {
		prompts++
		if b.Code != adapter.OllamaUnknown || b.Total == 0 {
			t.Fatal(b)
		}
		return prompts == 1
	}}
	if err := a.runStreamHTTP(t.Context(), "ollama", spec, func(string, bool) {}); err != nil {
		t.Fatal(err)
	}
	if err := a.runStreamHTTP(t.Context(), "ollama", spec, func(string, bool) {}); ollamaCode(err) != adapter.OllamaDeclined || posts != 1 || prompts != 2 {
		t.Fatal(err, posts, prompts)
	}
}

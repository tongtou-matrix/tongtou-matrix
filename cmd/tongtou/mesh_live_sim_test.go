package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"net/http"
	"net/http/httptest"
	"testing"
)

func meshHandlerTransport(t *testing.T, h http.Handler) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = briefTransport(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Result(), nil
	})
}

// Round-trip actual HTTP/1.1 bytes between the peer subprocess and the
// recorder. Atomic file handoff allows testing without opening a port.
func meshWire(r *http.Request) (*http.Response, error) {
	var wire bytes.Buffer
	if err := r.Write(&wire); err != nil {
		return nil, err
	}
	if err := writeAtomicFile("mesh-request", wire.Bytes()); err != nil {
		return nil, err
	}
	for range 2000 {
		if b, err := os.ReadFile("mesh-response"); err == nil {
			return http.ReadResponse(bufio.NewReader(bytes.NewReader(b)), r)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil, fmt.Errorf("mesh transport timeout")
}

func meshServeWire(t *testing.T, app *webApp, root string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			path := filepath.Join(root, "mesh-request")
			wire, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if err != nil || os.Remove(path) != nil {
				t.Error("request read failed", err)
				return
			}
			req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(wire)))
			if err != nil || req.Method != "POST" || req.URL.Path != "/api/v1/peer/dispatch" {
				t.Error("bad mesh HTTP request", err)
				return
			}
			rec := httptest.NewRecorder()
			app.servePeerDispatch(rec, req.WithContext(ctx))
			var resp bytes.Buffer
			if err := rec.Result().Write(&resp); err != nil {
				t.Error(err)
				return
			}
			if err := writeAtomicFile(filepath.Join(root, "mesh-response"), resp.Bytes()); err != nil {
				t.Error(err)
				return
			}
		}
	}()
}

func meshBinaries(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	exe, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agy", "grok", "codex", "tongtou"} {
		script := "#!/bin/sh\nexec " + shellSingleQuote(exe) + " -test.run=^TestMeshCLIProcess$ -- " + name + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("TONGTOU_PEER_CAP", "host-cap-must-be-filtered")
	t.Setenv("TONGTOU_SEAT", "lead")
	t.Setenv("TONGTOU_BUS_SESSION", "host-session")
	t.Setenv("TT_WEB_SIM", "on")
}

func meshProof(t *testing.T, key, val string) {
	t.Helper()
	if err := os.WriteFile(key, []byte(val), 0600); err != nil {
		t.Fatal(err)
	}
}

// The exclusive create is a cross-process assertion. A second simultaneous
// writer leaves permanent evidence even when its own process gets cancelled.
func meshWrite(t *testing.T, key, val string) {
	t.Helper()
	f, err := os.OpenFile("writer", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		meshProof(t, "peak", "2")
		t.Fatal("overlapping writer")
	}
	f.Close()
	defer os.Remove("writer")
	if _, err := os.Stat("peak"); os.IsNotExist(err) {
		meshProof(t, "peak", "1")
	}
	meshProof(t, key, val)
}

func meshRootCommand(t *testing.T, cmd ...string) {
	t.Helper()
	_ = os.Remove("mesh-response")
	out, err := exec.Command("tongtou", append([]string{"peer"}, cmd...)...).CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("status=done")) || bytes.Contains(out, []byte("ERROR:")) {
		t.Fatalf("peer failed %v %s", err, out)
	}
}

func TestMeshCLIProcess(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if os.Getenv("TT_WEB_SIM") != "on" || i < 0 {
		return
	}
	name, args := os.Args[i+1], os.Args[i+2:]
	if name == "tongtou" {
		http.DefaultTransport = briefTransport(meshWire)
		os.Exit(run(args))
	}
	raw, err := io.ReadAll(os.Stdin)
	if i := slices.Index(args, "--prompt-file"); i >= 0 {
		raw, err = os.ReadFile(args[i+1])
	}
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(raw)
	if name == "agy" {
		var frame struct{ Message struct{ Content string } }
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatal(err)
		}
		prompt = frame.Message.Content
	}
	if os.Getenv("TONGTOU_SEAT") != "" || os.Getenv("TONGTOU_BUS_SESSION") != "" {
		t.Fatal("terminal env leaked")
	}
	cap := os.Getenv("TONGTOU_PEER_CAP")
	sid := "direct-" + name
	output := "independent " + name
	switch {
	case strings.HasSuffix(prompt, "write-now"):
		if name != "grok" || !slices.Contains(args, sid) || !strings.HasPrefix(prompt, "[Workspace Writable]\n") || !strings.Contains(prompt, "--delegate-write") || len(cap) != 64 {
			t.Fatal("missing hot mesh")
		}
		meshWrite(t, "before", sid)
		meshProof(t, "root.pid", fmt.Sprint(os.Getpid()))
		meshRootCommand(t, "--to", "deputy_b", "--delegate-write", "child-task")
		meshWrite(t, "after", sid)
	case strings.HasSuffix(prompt, "reverse-review") || strings.HasSuffix(prompt, "prebusy-review"):
		if name != "codex" || !slices.Contains(args, sid) || !strings.Contains(prompt, "--converge") || len(cap) != 64 {
			t.Fatal("missing reverse mesh")
		}
		meshRootCommand(t, "--converge", "neutral topic")
	case cap != "" || os.Getenv("TONGTOU_PEER_URL") != "":
		t.Fatal("child/read-only cap leak")
	case strings.HasSuffix(prompt, "child-task") || strings.HasSuffix(prompt, "timeout-task"):
		if name != "codex" || !slices.Contains(args, "workspace-write") || slices.Contains(args, sid) {
			t.Fatal("wrong child scope")
		}
		if strings.HasSuffix(prompt, "timeout-task") {
			meshProof(t, "child.pid", fmt.Sprint(os.Getpid()))
			time.Sleep(20 * time.Second)
			t.Fatal("child was not cancelled")
		}
		pid, err := os.ReadFile("root.pid")
		if err != nil {
			t.Fatal(err)
		}
		stat, err := exec.Command("/bin/ps", "-p", string(pid), "-o", "stat=").Output()
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(stat)), "T") {
			t.Fatalf("writer was not stopped: %q %v", stat, err)
		}
		sid = "isolated-codex"
		meshWrite(t, "source.go", "package example\n\nconst Version = 9\n")
		out, err := exec.Command("tongtou", "peer", "--to", "lead", "nested").CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("ERR_CALLER_SEAT_UNKNOWN")) {
			t.Fatalf("nested dispatch %v %s", err, out)
		}
		meshProof(t, "blocked", "yes")
	case strings.Contains(prompt, "Phase 4"):
		hash := regexp.MustCompile(`sha256_16[:=][ \t]*([0-9a-f]{16})`).FindStringSubmatch(prompt)
		if len(hash) != 2 {
			t.Fatal("missing seal")
		}
		output = withDeclaredVoteDigest(prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: signed")
	case strings.Contains(prompt, "Phase 3"):
		output = "complete synthesis by " + name
	case strings.Contains(prompt, "Phase 2"):
		output = "cross-exam by " + name
	case strings.HasSuffix(prompt, "recover"):
		if slices.Contains(args, "expired-id") {
			fmt.Fprintln(os.Stderr, "session not found")
			os.Exit(1)
		}
		if !strings.Contains(prompt, "[Peer Mesh]\ntrusted-line") {
			t.Fatal("missing fallback line")
		}
	}
	meshJSON(name, sid, output)
	os.Exit(0)
}

func meshJSON(name, sid, out string) {
	enc := json.NewEncoder(os.Stdout)
	switch name {
	case "grok":
		_ = enc.Encode(map[string]any{"type": "text", "sessionId": sid, "data": out})
	case "codex":
		_ = enc.Encode(map[string]any{"type": "item.completed", "thread_id": sid, "item": map[string]string{"type": "agent_message", "text": out}})
	case "agy":
		_ = enc.Encode(map[string]any{"event": "result", "conversation_id": sid, "result": map[string]string{"response": out}})
	}
}

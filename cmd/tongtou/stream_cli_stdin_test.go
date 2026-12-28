package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type cliWireReceipt struct {
	Args []string
	Size int
	SHA  string
}

// Real child: wait for EOF, decode exactly one turn and report what arrived.
func init() {
	if os.Getenv("TT_W2_CHILD") != "wire" {
		return
	}
	if os.Getenv("TT_W2_CLOSE") == "early" {
		os.Exit(0)
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil || bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		os.Exit(31)
	}
	args := os.Args[1:]
	if i := slices.Index(args, "--prompt-file"); i >= 0 {
		if len(raw) != 0 || i+1 >= len(args) {
			os.Exit(32)
		}
		raw, err = os.ReadFile(args[i+1])
		if err != nil {
			os.Exit(33)
		}
	}
	if len(args) > 1 && args[0] == "--input-format" && args[1] == "stream-json" {
		var frame struct {
			Event   string
			Message struct{ Content string }
		}
		if bytes.Count(raw, []byte("\n")) != 1 || !bytes.HasSuffix(raw, []byte("\n")) ||
			json.Unmarshal(raw, &frame) != nil || frame.Event != "user" {
			os.Exit(34)
		}
		raw = []byte(frame.Message.Content)
	}
	if err := json.NewEncoder(os.Stdout).Encode(cliWireReceipt{args, len(raw), digestHex(raw)}); err != nil {
		os.Exit(35)
	}
	os.Exit(0)
}

func installWireCLI(t *testing.T, name string) adapter.CLIExecutable {
	t.Helper()
	return resolveWireCLI(t, installWireBinary(t, name))
}

func installWireBinary(t *testing.T, name string) string {
	t.Helper()
	dir := wireInstallDir(t)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	// Windows fingerprints only single-link files.
	if runtime.GOOS == "windows" || os.Link(exe, path) != nil {
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func wireBody(n int) string {
	const first = " \t\r\n\r\n中文 \" & | ^ %PATH% \\ 中间\n"
	const last = "\r\nEND-末行哨兵\r\n"
	return first + strings.Repeat("x ", (n-len(first)-len(last))/2) + strings.Repeat("x", (n-len(first)-len(last))%2) + last
}

func checkCLIWire(t *testing.T, cli adapter.CLIExecutable, spec seatExecSpec, wantArgs []string) {
	t.Helper()
	plan, err := prepareCLIInput(cli, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e := plan.settle(nil); e != nil {
			t.Error(e)
		}
	}()
	args, _ := buildCLIInvocationArgs(cli.Name, spec, plan.file, spec.SessionID, spec.Model, spec.Effort)
	if plan.file != "" {
		if wantArgs[0] != "--prompt-file" {
			t.Fatal("unexpected attachment")
		}
		wantArgs = slices.Clone(wantArgs)
		wantArgs[1] = plan.file
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	env := filteredCLIEnv(cli.Name, "TT_W2_CHILD=wire", "GORACE=atexit_sleep_ms=0")
	raw, err := plan.command(ctx, cli, args, env, spec.WorkDir).Output()
	if err != nil {
		t.Fatalf("wire %s: %v", cli.Name, err)
	}
	var receipt cliWireReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	full := buildCLIFullPrompt(spec)
	if receipt.Size != len(full) || receipt.SHA != digestHex([]byte(full)) || !slices.Equal(receipt.Args, wantArgs) {
		t.Fatalf("wire mismatch %s (%d bytes): %+v", cli.Name, len(full), receipt)
	}
}

func TestWinExecWireBoundaries(t *testing.T) {
	cli := installWireCLI(t, "codex")
	want := []string{"exec", "--skip-git-repo-check", "--color", "never", "--sandbox", "read-only", "--json",
		"-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`, "--", "-"}
	spec := seatExecSpec{Permission: "read_only"}
	overhead := len(buildCLIFullPrompt(spec))
	for _, n := range []int{256, 8191, 8192, 8193, 12287, 12288, 12289, 32767, 32768, 32769, 65537, maxLosslessTransportBytes + overhead} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := spec
			s.Prompt = wireBody(n - overhead)
			if len(buildCLIFullPrompt(s)) != n {
				t.Fatal("fixture size")
			}
			checkCLIWire(t, cli, s, want)
		})
	}
}

func TestWinExecWireFlags(t *testing.T) {
	state, dir := testStateDir(t), t.TempDir()
	const id = "session-123"
	const model = "test-model"
	grok := []string{"--output-format", "streaming-json", "--no-subagents", "--permission-mode", "dontAsk",
		"--disallowed-tools", "search_replace,write,run_terminal_command", "--allow", "Read", "--allow", "Grep", "--allow", "Glob", "--allow", "LS",
		"-r", id, "-m", model, "--reasoning-effort", "high", "--cwd", dir}
	for _, tc := range []struct {
		name, version string
		flags         []string
	}{
		{"grok", "1.0.13", append([]string{"--prompt-file", ""}, grok...)},
		{"grok", "1.0.91", append([]string{"-p"}, grok...)},
		{"agy", "", []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands",
			"--settings", agySettingsJSON(false), "--sandbox", "-r", id, "--model", model, "--effort", "high"}},
		{"claude", "", []string{"-p", "--input-format", "text", "--output-format", "stream-json", "--verbose",
			"--include-partial-messages", "--disable-slash-commands", "--autocompact", "auto", "--permission-mode", "dontAsk",
			"--allowedTools", "Read,Grep,Glob,LS", "--disallowedTools", "Bash,Edit,Write,MultiEdit,NotebookEdit", "--resume", id, "--model", model, "--effort", "high"}},
		{"codex", "", []string{"exec", "resume", "--skip-git-repo-check", "--json", "-c", `sandbox_mode="read-only"`,
			"-c", `approval_policy="never"`, "-c", `shell_environment_policy.inherit="all"`, "-m", model, "-c", `model_reasoning_effort="high"`, "--", id, "-"}},
		{"gemini", "", []string{"-m", model}},
		{"qwen", "", []string{"--input-format", "text", "-m", model}},
	} {
		t.Run(tc.name+tc.version, func(t *testing.T) {
			cli := installWireCLI(t, tc.name)
			cli.Version = tc.version
			for _, n := range []int{128, 70 << 10} {
				spec := seatExecSpec{stateDir: state, Role: "deputy_a", WorkDir: dir, Prompt: wireBody(n), Model: model, Effort: "high", SessionID: id}
				if noReadOnlyCLI(tc.name) {
					spec.Permission = "workspace"
				}
				checkCLIWire(t, cli, spec, tc.flags)
			}
		})
	}
}

func TestWinExecInputFailsClosed(t *testing.T) {
	for _, name := range []string{"kimi", "unknown"} {
		if _, err := prepareCLIInput(adapter.CLIExecutable{Name: name}, seatExecSpec{Prompt: "hi"}); !errors.Is(err, errEvidenceGap) {
			t.Fatal(name, err)
		}
	}
	cli := installWireCLI(t, "codex")
	for _, body := range []string{"\xff", "x\x00y", "core_p3 secret"} {
		if _, err := prepareCLIInput(cli, seatExecSpec{Prompt: body}); !errors.Is(err, errEvidenceGap) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	plan := cliInputPlan{stdin: bytes.Repeat([]byte("a"), 4<<20)}
	env := filteredCLIEnv(cli.Name, "TT_W2_CHILD=wire", "TT_W2_CLOSE=early", "GORACE=atexit_sleep_ms=0")
	if err := plan.command(ctx, cli, nil, env, "").Run(); err == nil || ctx.Err() != nil {
		t.Fatalf("early close: %v", err)
	}
}

func TestStreamCLIWebOriginal(t *testing.T) {
	app := parityApp(t, testStateDir(t))
	const prompt = " \t\r\n原件 & | ^ %\r\nEND\r\n"
	received := make(chan string, 1)
	app.execSeatHook = func(ctx context.Context, s seatExecSpec, out deltaFunc) error {
		received <- s.Prompt
		out("done", false)
		return nil
	}
	in := streamRequest{ThreadID: "th-web-w2", Prompt: prompt, Permission: "read_only", Mode: "solo", Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}}}
	_, body := meshStream(t, app, in)
	select {
	case got := <-received:
		if got != prompt {
			t.Fatalf("changed web input: %q", got)
		}
	default:
		t.Fatal("no child", body)
	}
}

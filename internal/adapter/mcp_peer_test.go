package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPeerCLIArgsPerInvocation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(PeerBindingEnv, "opaque-ephemeral-value")
	dirs := []string{".claude", ".grok", ".codex", ".gemini"}
	for _, dir := range dirs {
		if err := os.Mkdir(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(home, "程序 Files", "tongtou.exe")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"claude", []string{"-p", "--permission-mode", "dontAsk", "--allowedTools", "Read,Grep,Glob,LS",
			"--disallowedTools", "Bash,Edit,Write,MultiEdit,NotebookEdit"}},
		{"claude", []string{"-p", "--permission-mode", "acceptEdits"}},
		{"codex", []string{"exec", "--sandbox", "read-only", "-c", `approval_policy="never"`, "--", "-"}},
		{"codex", []string{"exec", "resume", "-c", `sandbox_mode="workspace-write"`, "--", "resumeid", "-"}},
	} {
		before := slices.Clone(tc.args)
		got, err := PeerCLIArgs(tc.name, bin, tc.args)
		if err != nil || !slices.Equal(before, tc.args) || strings.Contains(strings.Join(got, " "), os.Getenv(PeerBindingEnv)) {
			t.Fatalf("%s: error, modified input or exposed binding: %v", tc.name, err)
		}
		if tc.name == "claude" {
			checkClaudePeerConfig(t, bin, before, got)
		} else {
			checkCodexPeerConfig(t, bin, before, got)
		}
	}
	for _, dir := range dirs {
		if entries, err := os.ReadDir(filepath.Join(home, dir)); err != nil || len(entries) != 0 {
			t.Fatalf("modified %s: %v %v", dir, entries, err)
		}
	}
}

func checkClaudePeerConfig(t *testing.T, bin string, before, got []string) {
	t.Helper()
	const tools = "mcp__tongtou__peer_send,mcp__tongtou__peer_read,mcp__tongtou__peer_roster"
	if i := slices.Index(before, "--allowedTools"); i != -1 {
		before[i+1] += "," + tools
	} else {
		before = append(before, "--allowedTools", tools)
	}
	if !slices.Equal(got[:len(got)-1], append(before, "--strict-mcp-config", "--mcp-config")) {
		t.Fatalf("unexpected permissions: %q", got)
	}
	var config struct {
		MCPServers map[string]struct {
			Type, Command string
			Args          []string
			Env           map[string]string
		}
	}
	dec := json.NewDecoder(strings.NewReader(got[len(got)-1]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&config); err != nil {
		t.Fatal(err)
	}
	server := config.MCPServers["tongtou"]
	if len(config.MCPServers) != 1 || server.Type != "stdio" || server.Command != bin ||
		!slices.Equal(server.Args, []string{"mcp", "--peer-mode"}) || len(server.Env) != 1 ||
		server.Env[PeerBindingEnv] != "${TONGTOU_PEER_BINDING}" {
		t.Fatal("invalid Claude peer configuration")
	}
}

func checkCodexPeerConfig(t *testing.T, bin string, before, got []string) {
	t.Helper()
	command, _ := json.Marshal(bin)
	want := []string{"--ignore-user-config", "-c",
		`mcp_servers={tongtou={command=` + string(command) + `,args=["mcp","--peer-mode"],` +
			`env_vars=["TONGTOU_PEER_BINDING"],enabled_tools=["peer_send","peer_read","peer_roster"],required=true}}`,
		"-c", `shell_environment_policy.exclude=["TONGTOU_PEER_BINDING"]`,
	}
	i := slices.Index(before, "--")
	if !slices.Equal(got, slices.Concat(before[:i], want, before[i:])) {
		t.Fatalf("unexpected codex flags: %q", got)
	}
}

func TestPeerCLIArgsFailClosed(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "tongtou.exe")
	for _, tc := range []struct {
		name, path string
		args       []string
	}{
		{"agy", bin, []string{"-p"}},
		{"claude", "tongtou", nil},
		{"claude", bin + "${HOME}", nil},
		{"claude", bin + "\x00", nil},
		{"claude", bin, []string{"--allowedTools", "Read,Grep,Glob,LS", "Bash"}},
		{"claude", bin, []string{"--mcp-config", "{}"}},
		{"codex", bin + "\n", []string{"exec"}},
		{"codex", bin, []string{"exec", "--trust"}},
		{"codex", bin, []string{"exec", "--sandbox", "danger-full-access"}},
		{"codex", bin, []string{"exec", "-c", "mcp_servers.other={}", "--", "-"}},
		{"codex", bin, []string{"exec", "-c"}},
	} {
		if args, err := PeerCLIArgs(tc.name, tc.path, tc.args); err == nil || args != nil {
			t.Errorf("accepted unsafe arguments for %s", tc.name)
		}
	}
}

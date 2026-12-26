package adapter

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PeerBindingEnv is only a reference. The host supplies a single-use value
// in the child environment, never in argv, a prompt or a configuration file.
const PeerBindingEnv = "TONGTOU_PEER_BINDING"

// PeerCLIArgs augments the host's fixed headless invocation. executable must
// come from the running host, never a model argument or PATH lookup.
func PeerCLIArgs(name, executable string, args []string) ([]string, error) {
	if !filepath.IsAbs(executable) || filepath.Clean(executable) != executable ||
		filepath.Dir(executable) == executable || strings.HasPrefix(filepath.VolumeName(executable), `\\`) ||
		strings.ContainsAny(executable, "$`\";|<>") || !validPeerArg(executable) {
		return nil, ErrAdapterUnavailable
	}
	for _, arg := range args {
		if !validPeerArg(arg) {
			return nil, ErrAdapterUnavailable
		}
	}
	switch name {
	case "claude":
		return claudePeerArgs(executable, slices.Clone(args))
	case "codex":
		return codexPeerArgs(executable, args)
	default:
		return nil, ErrAdapterUnavailable
	}
}

func validPeerArg(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func claudePeerArgs(executable string, args []string) ([]string, error) {
	const tools = "mcp__tongtou__peer_send,mcp__tongtou__peer_read,mcp__tongtou__peer_roster"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-p", "--print", "--verbose", "--include-partial-messages", "--disable-slash-commands":
			continue
		case "--allowedTools", "--input-format", "--output-format", "--autocompact", "--permission-mode",
			"--disallowedTools", "--resume", "--model", "--effort":
		default:
			return nil, ErrAdapterUnavailable
		}
		i++
		if i == len(args) || strings.HasPrefix(args[i], "-") || args[i] == "bypassPermissions" {
			return nil, ErrAdapterUnavailable
		}
		if args[i-1] == "--allowedTools" {
			if args[i] != "Read,Grep,Glob,LS" {
				return nil, ErrAdapterUnavailable
			}
			args[i] += "," + tools
		}
	}
	if !slices.Contains(args, "--allowedTools") {
		args = append(args, "--allowedTools", tools)
	}
	server := map[string]any{
		"type": "stdio", "command": executable, "args": []string{"mcp", "--peer-mode"},
		"env": map[string]string{PeerBindingEnv: "${" + PeerBindingEnv + "}"},
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"tongtou": server}})
	if err != nil {
		return nil, err
	}
	return append(args, "--strict-mcp-config", "--mcp-config", string(cfg)), nil
}

func codexPeerArgs(executable string, args []string) ([]string, error) {
	if len(args) == 0 || args[0] != "exec" {
		return nil, ErrAdapterUnavailable
	}
	end := slices.Index(args, "--")
	if end < 0 {
		end = len(args)
	}
	if !validCodexPeerFlags(args[1:end]) {
		return nil, ErrAdapterUnavailable
	}
	// JSON string escaping is valid TOML for these control-free paths,
	// including Windows backslashes. Keep the stdin/resume operands last.
	path, err := json.Marshal(executable)
	if err != nil {
		return nil, err
	}
	server := `mcp_servers={tongtou={command=` + string(path) + `,args=["mcp","--peer-mode"],` +
		`env_vars=["` + PeerBindingEnv + `"],enabled_tools=["peer_send","peer_read","peer_roster"],required=true}}`
	config := []string{"--ignore-user-config", "-c", server,
		"-c", `shell_environment_policy.exclude=["` + PeerBindingEnv + `"]`}
	return slices.Concat(args[:end], config, args[end:]), nil
}

func validCodexPeerFlags(args []string) bool {
	if len(args) > 0 && args[0] == "resume" {
		args = args[1:]
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--skip-git-repo-check", "--json":
			continue
		case "--color", "--sandbox", "-m", "-c":
		default:
			return false
		}
		i++
		if i == len(args) || strings.HasPrefix(args[i], "-") || args[i] == "danger-full-access" {
			return false
		}
		if args[i-1] == "-c" && !validPeerOverride(args[i]) {
			return false
		}
	}
	return true
}

func validPeerOverride(s string) bool {
	switch s {
	case `approval_policy="never"`, `shell_environment_policy.inherit="all"`, `sandbox_workspace_write.network_access=true`,
		`sandbox_mode="workspace-write"`, `sandbox_mode="read-only"`, `model_reasoning_effort="low"`,
		`model_reasoning_effort="medium"`, `model_reasoning_effort="high"`, `model_reasoning_effort="xhigh"`:
		return true
	}
	return false
}

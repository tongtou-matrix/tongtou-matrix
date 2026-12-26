package adapter

import (
	"slices"
	"strings"
	"testing"
)

func TestPureCollabModes(t *testing.T) {
	const prompt = "\t任务\r\n\n"
	const fallback = "prompt_preamble_only"
	cases := map[string]string{
		"claude": "native_session", "claude-peer": fallback,
		"codex": fallback, "grok": fallback, "gemini": fallback,
		"agy": fallback, "agy-claude": fallback, "qwen": fallback,
		"kimi": fallback, "kimi-code": fallback,
		"unknown": "", "api:claude": "", "local:ollama": "", "": "",
	}
	for cli, expected := range cases {
		for _, name := range []string{cli, "cli:" + cli} {
			if PureCollabMode(name, false) != "" || PureCollabArgs(name, false) != nil ||
				PureCollabPrompt(name, false, prompt) != prompt {
				t.Fatalf("%q changed the default request", name)
			}
			if got := PureCollabMode(name, true); got != expected || SupportsPureCollab(name) != (cli == "claude") {
				t.Fatalf("%q mode = %q, want %q", name, got, expected)
			}
			var args []string
			if cli == "claude" {
				args = []string{"--safe-mode"}
			}
			if got := PureCollabArgs(name, true); !slices.Equal(got, args) {
				t.Fatalf("%q unexpected CLI options: %q", name, got)
			}
			got := PureCollabPrompt(name, true, prompt)
			if expected == "" {
				if got != prompt {
					t.Fatalf("%q changed an unsupported route", name)
				}
			} else if !strings.HasPrefix(got, "Use a neutral") || strings.TrimPrefix(got, collabHeader) != prompt {
				t.Fatalf("%q invalid turn: %q", name, got)
			}
		}
	}
}

func TestPureCollabCatalog(t *testing.T) {
	for _, route := range DefaultCatalog() {
		if route.CLIName != "" && PureCollabMode(route.CLIName, true) == "" {
			t.Errorf("missing isolation policy for %s", route.CLIName)
		}
	}
}

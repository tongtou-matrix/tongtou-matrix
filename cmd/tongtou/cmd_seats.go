package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

// SeatReadiness describes local binary discovery; identity and quota are unknown.
type SeatReadiness struct {
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version"`
	AuthStatus     string `json:"auth_status"`
	QuotaStatus    string `json:"quota_status"`
	UpstreamStatus string `json:"upstream_status"`
	InstallURL     string `json:"install_url"`
	InstallCommand string `json:"install_command"`
}

type seatSpec struct {
	name, provider, url, command string
}

var officialSeatSpecs = []seatSpec{
	{"claude", "anthropic", "https://code.claude.com/docs/en/overview", "curl -fsSL https://claude.ai/install.sh | bash"},
	{"codex", "openai", "https://developers.openai.com/codex/cli", "npm install -g @openai/codex"},
	{"grok", "xai", "https://x.ai/build", "curl -fsSL https://x.ai/cli/install.sh | bash"},
	{"gemini", "google", "https://github.com/google-gemini/gemini-cli", "npm install -g @google/gemini-cli"},
	{"agy", "google", "https://antigravity.google/docs/getting-started/?app=antigravity&tab=cli", "curl -fsSL https://antigravity.google/cli/install.sh | bash"},
}

type presetReadiness struct {
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	APIKeyEnv    string `json:"api_key_env"`
	EnvSet       bool   `json:"env_set"`
	LocalZeroKey bool   `json:"local_zero_key"`
}

func collectPresets() []presetReadiness {
	presets := adapter.OpenAICompatPresets()
	rows := make([]presetReadiness, 0, len(presets))
	for _, p := range presets {
		row := presetReadiness{
			Name: p.Name, Provider: p.Provider, Model: p.DefaultModel, APIKeyEnv: p.APIKeyEnv,
			LocalZeroKey: p.LocalLoopback && !p.RequiresAPIKey,
		}
		if p.APIKeyEnv != "" {
			_, row.EnvSet = os.LookupEnv(p.APIKeyEnv)
		}
		rows = append(rows, row)
	}
	return rows
}

// collectSeats never starts an external executable.
func collectSeats() []SeatReadiness {
	seats := make([]SeatReadiness, 0, len(officialSeatSpecs))
	for _, spec := range officialSeatSpecs {
		seat := SeatReadiness{
			Name: spec.name, Provider: spec.provider, Version: "unverified", AuthStatus: "unverified",
			QuotaStatus: "unverified", UpstreamStatus: "unverified",
			InstallURL: spec.url, InstallCommand: spec.command,
		}
		candidate, err := adapter.ResolveCLI(spec.name)
		if err == nil {
			info, statErr := os.Lstat(candidate.Path)
			if statErr == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
				seat.Installed = true
				seat.Version = candidateVersion(candidate.Path)
			}
		}
		seats = append(seats, seat)
	}
	return seats
}

// PATH discovery provides no trustworthy version, even for a private binary.
func candidateVersion(_ string) string { return "unverified" }

func runSeats(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, "usage: tongtou seats [--check-version] [--json]\nRead-only discovery of 5 official local CLIs (agy, claude, codex, grok, gemini) and 10 API/local presets without executing binaries.")
		return nil
	}
	fs := flag.NewFlagSet("seats", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	checkVersion := fs.Bool("check-version", false, "disabled; discovery only")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || len(fs.Args()) != 0 {
		return errors.New("usage: tongtou seats [--check-version] [--json]")
	}
	if *checkVersion {
		return errors.New("--check-version disabled: CLI discovery does not execute binaries")
	}
	seats := collectSeats()
	presets := collectPresets()
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"routes": buildCatalog(seats, nil), "seats": seats, "presets": presets,
		})
	}
	var report strings.Builder
	fmt.Fprintln(&report, "Official CLI candidates")
	for _, seat := range seats {
		state := "not found"
		if seat.Installed {
			state = "binary found"
		}
		fmt.Fprintf(&report, "%s: %s; provider=%s; version=%s; auth=unverified; quota=unverified; upstream=unverified\n",
			"cli:"+seat.Name, state, seat.Provider, seat.Version)
		if !seat.Installed && seat.InstallURL != "" {
			fmt.Fprintf(&report, "  official information: %s\n", seat.InstallURL)
		}
	}
	fmt.Fprintln(&report, "\nBuilt-in presets (environment presence only, credentials unverified)")
	for _, p := range presets {
		prefix := "api:"
		if p.LocalZeroKey {
			prefix = "local:"
		}
		fmt.Fprintf(&report, "%s: provider=%s; model=%s; ", prefix+p.Name, p.Provider, p.Model)
		if p.LocalZeroKey {
			fmt.Fprintln(&report, "local, no API key required")
		} else {
			fmt.Fprintf(&report, "api_key_env=%s; env_set=%t\n", p.APIKeyEnv, p.EnvSet)
		}
	}
	fmt.Fprintln(&report, "sim:offline: simulated, no network, zero cost")
	if _, err := io.WriteString(os.Stdout, report.String()); err != nil {
		return errors.New("cannot write seat report")
	}
	return nil
}

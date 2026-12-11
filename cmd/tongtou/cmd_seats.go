package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

// SeatReadiness describes local binary discovery; identity and quota are unknown.
type SeatReadiness struct {
	Name           string `json:"name"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version"`
	AuthStatus     string `json:"auth_status"`
	QuotaStatus    string `json:"quota_status"`
	UpstreamStatus string `json:"upstream_status"`
	InstallURL     string `json:"install_url"`
	InstallCommand string `json:"install_command"`
}

type seatSpec struct {
	name, url, command string
}

var officialSeatSpecs = []seatSpec{
	{"claude", "https://code.claude.com/docs/en/overview", "curl -fsSL https://claude.ai/install.sh | bash"},
	{"codex", "https://developers.openai.com/codex/cli", "npm install -g @openai/codex"},
	{"grok", "https://x.ai/build", "curl -fsSL https://x.ai/cli/install.sh | bash"},
	{"gemini", "https://github.com/google-gemini/gemini-cli", "npm install -g @google/gemini-cli"},
	{"agy", "https://antigravity.google/docs/getting-started/?app=antigravity&tab=cli", "curl -fsSL https://antigravity.google/cli/install.sh | bash"},
}

// collectSeats never starts an external executable.
func collectSeats() []SeatReadiness {
	return collectSeatsWithVersions(false)
}

func collectSeatsWithVersions(checkVersion bool) []SeatReadiness {
	seats := make([]SeatReadiness, 0, len(officialSeatSpecs))
	for _, spec := range officialSeatSpecs {
		seat := SeatReadiness{
			Name: spec.name, Version: "unverified", AuthStatus: "unverified",
			QuotaStatus: "unverified", UpstreamStatus: "unverified",
			InstallURL: spec.url, InstallCommand: spec.command,
		}
		candidate, err := exec.LookPath(spec.name)
		if err == nil {
			info, statErr := os.Lstat(candidate)
			if statErr == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
				seat.Installed = true
				if checkVersion {
					seat.Version = candidateVersion(candidate)
				}
			}
		}
		seats = append(seats, seat)
	}
	return seats
}

func candidateVersion(candidate string) string {
	absolute, err := filepath.Abs(candidate)
	if err != nil {
		return "unverified"
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "unverified"
	}
	if !safeVersionCandidate(absolute) || !safeVersionCandidate(resolved) {
		return "unverified"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, resolved, "--version").CombinedOutput()
	if err != nil || ctx.Err() != nil {
		return "unverified"
	}
	version := strings.TrimSpace(redact.RedactCrashText(string(output)))
	if version == "" {
		return "unverified"
	}
	if len(version) > 120 {
		version = version[:120]
	}
	return "candidate-reported: " + strings.ReplaceAll(version, "\n", " ")
}

// A PATH hit is still not proof of vendor identity. Refuse unsafe writable
// files or ancestors before an explicit --check-version executes the target.
func safeVersionCandidate(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
		return false
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return false
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return true
}

func runSeats(args []string) error {
	fs := flag.NewFlagSet("seats", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	checkVersion := fs.Bool("check-version", false, "run --version on found binaries")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || len(fs.Args()) != 0 {
		return errors.New("usage: tongtou seats [--check-version] [--json]")
	}
	seats := collectSeatsWithVersions(*checkVersion)
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(seats)
	}
	for _, seat := range seats {
		state := "not found"
		if seat.Installed {
			state = "binary found"
		}
		if _, err := fmt.Fprintf(os.Stdout, "%s: %s; version=%s; auth=unverified; quota=unverified; upstream=unverified\n", seat.Name, state, seat.Version); err != nil {
			return errors.New("cannot write seat report")
		}
		if !seat.Installed && seat.InstallURL != "" {
			_, _ = fmt.Fprintf(os.Stdout, "  official information: %s\n", seat.InstallURL)
		}
	}
	return nil
}

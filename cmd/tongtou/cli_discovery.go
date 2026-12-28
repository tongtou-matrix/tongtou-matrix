package main

import (
	"runtime"
	"strings"
	"sync"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type installation struct {
	DiscoveryState string `json:"discovery_state,omitempty"`
	Eligible       bool   `json:"eligible"`
	InstallationID string `json:"installation_id,omitempty"`
	Source         string `json:"install_source,omitempty"`
	Location       string `json:"install_location,omitempty"`
	CandidateID    string `json:"candidate_id,omitempty"`
	Generation     string `json:"discovery_generation,omitempty"`
	Evidence       string `json:"fingerprint,omitempty"`
	detail         adapter.Discovery
}

func projectInstallation(d adapter.Discovery) installation {
	row := installation{DiscoveryState: d.Reason, Eligible: d.Eligible(), Location: d.Location, Source: d.Source, detail: d}
	if len(d.Fingerprint) >= 16 {
		row.Evidence = d.Fingerprint[:16]
		row.InstallationID = digestHex([]byte(d.Fingerprint + ":" + d.Revision))[:24]
	}
	return row
}
func platformInstall(name, platform, command string) string {
	if platform != "windows" {
		return command
	}
	switch name {
	case "grok":
		return "irm https://x.ai/cli/install.ps1 | iex"
	case "agy":
		return "irm https://antigravity.google/cli/install.ps1 | iex"
	case "claude":
		return "irm https://claude.ai/install.ps1 | iex"
	case "kimi":
		return "irm https://code.kimi.com/kimi-code/install.ps1 | iex"
	}
	return command
}
func hostInstall(name, command string) string { return platformInstall(name, runtime.GOOS, command) }

func discoverSeats(dir string, domestic bool) []SeatReadiness {
	specs := append([]seatSpec(nil), officialSeatSpecs...)
	if domestic {
		for _, d := range domesticCLISpecs {
			specs = append(specs, seatSpec{d.name, d.provider, d.url, d.command})
		}
	}
	seats := make([]SeatReadiness, len(specs))
	var wg sync.WaitGroup
	for i, spec := range specs {
		wg.Go(func() {
			d := adapter.DiscoverCLI(spec.name, dir)
			seats[i] = SeatReadiness{installation: projectInstallation(d), Name: spec.name, DisplayName: cliCatalog[spec.name].label, Provider: spec.provider,
				Installed: d.Fingerprint != "", Version: "unverified", AuthStatus: "unverified", QuotaStatus: "unverified", UpstreamStatus: "unverified",
				InstallURL: spec.url, InstallCommand: hostInstall(spec.name, spec.command)}
		})
	}
	wg.Wait()
	return seats
}

func executableName(route string) string {
	name := strings.TrimPrefix(route, "cli:")
	if name == "agy-claude" {
		return "agy"
	}
	return name
}
func cliIdentity(name, dir string) string {
	return projectInstallation(adapter.DiscoverCLI(executableName(name), dir)).InstallationID
}
func (m studioModel) dispatchable(permission string) bool {
	if m.Group == "cli" {
		return m.Installed && (m.DiscoveryState == "" || m.Eligible) && (permission == "workspace" || !noReadOnlyCLI(executableName(m.Route))) && m.Name != "kimi"
	}
	return m.Ready || m.Group == "local"
}

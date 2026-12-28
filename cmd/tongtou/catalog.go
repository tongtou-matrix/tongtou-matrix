package main

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type routeRate struct {
	Prompt     int64 `json:"prompt_micro_usd_per_1m"`
	Completion int64 `json:"completion_micro_usd_per_1m"`
}

type catalogRoute struct {
	installation
	DisplayName    string     `json:"display_name,omitempty"`
	Route          string     `json:"route"`
	Name           string     `json:"name"`
	Provider       string     `json:"provider"`
	Model          string     `json:"model"`
	Transport      string     `json:"transport"`
	Host           string     `json:"host,omitempty"`
	Cost           string     `json:"cost_class"`
	Env            string     `json:"api_key_env,omitempty"`
	EnvSet         bool       `json:"env_set"`
	Armed          bool       `json:"armed"`
	Runnable       bool       `json:"runnable"`
	Installed      bool       `json:"installed"`
	InstallCommand string     `json:"install_command,omitempty"`
	InstallURL     string     `json:"install_url,omitempty"`
	Rate           *routeRate `json:"rate,omitempty"`
}

// A malformed, oversize or writable-by-others rates file arms no provider.
// Explicit zero prices are distinct from absent or null prices.
func readRates(dir string) map[string]*routeRate {
	path := filepath.Join(dir, "rates.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 64<<10 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	var rates map[string]map[string]*int64
	if err != nil || len(data) > 64<<10 || !decodePayload([]byte(strings.TrimSpace(string(data))), &rates) {
		return nil
	}
	out := make(map[string]*routeRate)
	for k, r := range rates {
		p, c := r["prompt_micro_usd_per_1m"], r["completion_micro_usd_per_1m"]
		// Keep all intermediate products and the sum for four seats in int64.
		if len(r) != 2 || p == nil || c == nil || *p < 0 || *c < 0 || *p > 1_000_000_000_000 || *c > 1_000_000_000_000 {
			continue
		}
		out[k] = &routeRate{*p, *c}
	}
	return out
}

func (s *runSession) catalog() []catalogRoute {
	var rates map[string]*routeRate
	if s.allowMetered {
		rates = readRates(s.state.dir)
	}
	return buildCatalog(collectSeats(), rates)
}

func buildCatalog(seats []SeatReadiness, rates map[string]*routeRate) []catalogRoute {
	rows := []catalogRoute{{
		Route: "sim:offline", Name: "offline", Provider: "simulated", Model: "offline", Transport: "offline", Cost: "simulated", Runnable: true,
	}}
	for _, p := range adapter.OpenAICompatPresets() {
		u, _ := url.Parse(p.BaseURL)
		r := catalogRoute{Name: p.Name, Provider: p.Provider, Model: p.DefaultModel,
			Transport: adapter.TransportCompatHTTP, Host: u.Host, Env: p.APIKeyEnv}
		if p.LocalLoopback {
			r.Route, r.Cost, r.Runnable = "local:"+p.Name, "zero_local", true
		} else {
			r.Route, r.Cost = "api:"+p.Name, "metered"
			r.Rate = rates[r.Route]
			value, set := os.LookupEnv(p.APIKeyEnv)
			r.EnvSet = set
			r.Armed = r.Rate != nil
			r.Runnable = r.Armed && strings.TrimSpace(value) != "" && !strings.ContainsAny(value, " \t\n\r")
		}
		rows = append(rows, r)
	}
	for _, seat := range seats {
		rows = append(rows, catalogRoute{
			installation: seat.installation, DisplayName: seat.DisplayName, Route: "cli:" + seat.Name, Name: seat.Name, Provider: seat.Provider,
			Transport: adapter.TransportOfficialCLI, Cost: "discovery_only", Installed: seat.Installed,
			InstallCommand: seat.InstallCommand, InstallURL: seat.InstallURL,
		})
	}
	return rows
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

const preflightUsage = `usage:
  tongtou preflight | doctor [--json]
  tongtou preflight | doctor --check-route ID --user-confirm [--json]
  tongtou preflight | doctor --check-route=ID --user-confirm [--json]
  tongtou preflight | doctor --help
`

var (
	preflightOut      io.Writer           = os.Stdout
	preflightProbe    adapter.RouteProber = adapter.LiveRouteProber{}
	preflightFacts                        = adapter.LiveLocalFacts
	runConfirmedProbe                     = adapter.RunUserTriggeredConnectivityCheck
)

// runPreflightCmd serves a zero-egress inventory, and a single-route check only after --user-confirm.
// main.go is wired later at I23.
func runPreflightCmd(args []string) error {
	for _, a := range args {
		if a == "--help" || a == "-h" || a == "help" {
			fmt.Fprint(preflightOut, preflightUsage)
			return nil
		}
	}
	jsonOut := false
	confirm := false
	checkID := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			jsonOut = true
		case a == "--user-confirm":
			confirm = true
		case a == "--check-route":
			if i+1 >= len(args) {
				return errors.New("preflight: --check-route requires a route id")
			}
			i++
			checkID = args[i]
		case strings.HasPrefix(a, "--check-route="):
			checkID = strings.TrimPrefix(a, "--check-route=")
			if checkID == "" {
				return errors.New("preflight: --check-route requires a route id")
			}
		default:
			return fmt.Errorf("preflight: unknown argument %q", a)
		}
	}
	if checkID == "" {
		if confirm {
			return errors.New("preflight: --user-confirm requires --check-route")
		}
		return writePreflightInventory(jsonOut)
	}
	if !confirm {
		return errors.New("preflight: --check-route requires --user-confirm")
	}
	return writePreflightCheck(checkID, jsonOut)
}

func writePreflightInventory(jsonOut bool) error {
	routes := adapter.ProjectLocalReadiness(adapter.DefaultCatalog(), preflightFacts())
	for _, r := range routes {
		if err := r.Entry.Validate(); err != nil {
			return err
		}
	}
	view := adapter.BuildFirstScreen(routes)
	report := struct {
		adapter.FirstScreenView
		LocalTransport localTransportReport `json:"local_transport"`
	}{FirstScreenView: view, LocalTransport: currentLocalTransport()}
	if jsonOut {
		enc := json.NewEncoder(preflightOut)
		enc.SetEscapeHTML(false)
		return enc.Encode(report)
	}
	if _, err := fmt.Fprintln(preflightOut, view.HeadlineZH); err != nil {
		return err
	}
	for _, r := range routes {
		if _, err := fmt.Fprintf(preflightOut, "%s %s %s\n", r.Entry.ID, r.Entry.LabelZH, adapter.DisclosureTextZH(r.Entry.Disclosure)); err != nil {
			return err
		}
	}
	if err := writeLocalTransportText(report.LocalTransport); err != nil {
		return err
	}
	if view.ShowDirectConfigEntry {
		if _, err := fmt.Fprintln(preflightOut, view.ConfigEntryLabelZH); err != nil {
			return err
		}
		_, err := fmt.Fprintln(preflightOut, view.ConfigEntryTarget)
		return err
	}
	return nil
}

type localTransportReport struct {
	HTTPProxy       string   `json:"http_proxy"`
	HTTPSProxy      string   `json:"https_proxy"`
	AllProxy        string   `json:"all_proxy"`
	NOProxy         string   `json:"NO_PROXY"`
	NoProxy         string   `json:"no_proxy"`
	DesktopLoopback string   `json:"desktop_loopback"`
	LoopbackIPv4    string   `json:"loopback_ipv4"`
	LoopbackIPv6    string   `json:"loopback_ipv6"`
	EnvAloneIsFault bool     `json:"env_alone_is_fault"`
	Guidance        []string `json:"guidance"`
}

func currentLocalTransport() localTransportReport {
	noProxy := proxyBypassState("NO_PROXY")
	lower := proxyBypassState("no_proxy")
	desktop := "not_managed"
	if os.Getenv("NO_PROXY") == desktopNoProxyValue && os.Getenv("no_proxy") == desktopNoProxyValue {
		desktop = "managed_by_app"
	}
	return localTransportReport{
		HTTPProxy:       proxyPresence("HTTP_PROXY", "http_proxy"),
		HTTPSProxy:      proxyPresence("HTTPS_PROXY", "https_proxy"),
		AllProxy:        proxyPresence("ALL_PROXY", "all_proxy"),
		NOProxy:         noProxy,
		NoProxy:         lower,
		DesktopLoopback: desktop,
		LoopbackIPv4:    "not_checked",
		LoopbackIPv6:    "not_applicable",
		EnvAloneIsFault: false,
		Guidance: []string{
			adapter.GuidanceLocalBlankZH,
			adapter.GuidanceAdvancedCheckZH,
			adapter.GuidanceNoAutoChangeZH,
		},
	}
}

func proxyPresence(keys ...string) string {
	for _, key := range keys {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return "present"
		}
	}
	return "absent"
}

func proxyBypassState(key string) string {
	value := os.Getenv(key)
	if value == "" {
		return "absent"
	}
	if value == desktopNoProxyValue {
		return "match"
	}
	return "present"
}

func writeLocalTransportText(rep localTransportReport) error {
	lines := []string{
		"proxy http=" + rep.HTTPProxy + " https=" + rep.HTTPSProxy + " all=" + rep.AllProxy,
		"bypass NO_PROXY=" + rep.NOProxy + " no_proxy=" + rep.NoProxy + " desktop_loopback=" + rep.DesktopLoopback,
		"loopback ipv4=" + rep.LoopbackIPv4 + " ipv6=" + rep.LoopbackIPv6,
	}
	lines = append(lines, rep.Guidance...)
	for _, line := range lines {
		if _, err := fmt.Fprintln(preflightOut, line); err != nil {
			return err
		}
	}
	return nil
}

func writePreflightCheck(id string, jsonOut bool) error {
	route, ok := adapter.FindRoute(id)
	if !ok {
		return adapter.ErrUnknownPreflightRoute
	}
	extra := ""
	if route.ProbeGstatic {
		extra = "gstatic.com"
	}
	disclosure := map[string]string{
		"destination":          route.ProbeHost,
		"method":               "GET",
		"egress_ip_visibility": "not_recorded",
		"cost":                 "zero",
		"notice":               adapter.ProbeDisclosureNoticeZH,
		"extra_host":           extra,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	rep, err := runConfirmedProbe(ctx, adapter.CheckRequest{
		RouteID:       id,
		UserInitiated: true,
		Seq:           1,
	}, preflightProbe)
	if err != nil {
		if errors.Is(err, adapter.ErrUnknownPreflightRoute) || errors.Is(err, adapter.ErrUserConfirmationRequired) || errors.Is(err, adapter.ErrPreflightProberMissing) {
			return err
		}
		return errors.New("preflight: probe failed")
	}
	if err := rep.Event.Validate(); err != nil {
		return err
	}
	if jsonOut {
		enc := json.NewEncoder(preflightOut)
		enc.SetEscapeHTML(false)
		return enc.Encode(struct {
			adapter.DiagReport
			Disclosure map[string]string `json:"disclosure"`
		}{DiagReport: rep, Disclosure: disclosure})
	}
	if _, err := fmt.Fprintf(preflightOut, "disclosure destination=%s method=%s egress_ip=not_recorded cost=zero extra=%s\n%s\n", disclosure["destination"], disclosure["method"], disclosure["extra_host"], disclosure["notice"]); err != nil {
		return err
	}
	for _, seg := range rep.Segments {
		if _, err := fmt.Fprintf(preflightOut, "%s %s %s\n", seg.Name, seg.Code, seg.DetailZH); err != nil {
			return err
		}
	}
	if rep.AdvancedDetailZH != "" {
		_, err := fmt.Fprintln(preflightOut, rep.AdvancedDetailZH)
		return err
	}
	return nil
}

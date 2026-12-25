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
	preflightOut       io.Writer           = os.Stdout
	preflightNoticeOut io.Writer           = os.Stderr
	preflightProbe     adapter.RouteProber = adapter.LiveRouteProber{}
	preflightFacts                         = adapter.LiveLocalFacts
	runConfirmedProbe                      = adapter.RunUserTriggeredConnectivityCheck
	preflightBaseCtx                       = func() context.Context { return context.Background() }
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
	seenRoute := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			jsonOut = true
		case a == "--user-confirm":
			confirm = true
		case a == "--check-route" || strings.HasPrefix(a, "--check-route="):
			if seenRoute {
				return errors.New("preflight: repeated --check-route")
			}
			seenRoute = true
			id := ""
			if a == "--check-route" {
				if i+1 >= len(args) {
					return errors.New("preflight: --check-route requires a route id")
				}
				i++
				id = args[i]
			} else {
				id = strings.TrimPrefix(a, "--check-route=")
			}
			if id == "" {
				return errors.New("preflight: --check-route requires a route id")
			}
			checkID = id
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
	return writePreflightCheck(checkID, jsonOut, confirm)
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
	}{FirstScreenView: view, LocalTransport: buildLocalTransportReport(os.Getenv, nil, nil)}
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

func buildLocalTransportReport(getenv func(string) string, activeIPv4, activeIPv6 *bool) localTransportReport {
	if getenv == nil {
		getenv = os.Getenv
	}
	desktop := "not_managed"
	if getenv(desktopManagedLoopbackKey) == "1" && getenv("NO_PROXY") == desktopNoProxyValue && getenv("no_proxy") == desktopNoProxyValue {
		desktop = "managed_by_app"
	}
	return localTransportReport{
		HTTPProxy:       proxyPresence(getenv, "HTTP_PROXY", "http_proxy"),
		HTTPSProxy:      proxyPresence(getenv, "HTTPS_PROXY", "https_proxy"),
		AllProxy:        proxyPresence(getenv, "ALL_PROXY", "all_proxy"),
		NOProxy:         proxyBypassState(getenv("NO_PROXY")),
		NoProxy:         proxyBypassState(getenv("no_proxy")),
		DesktopLoopback: desktop,
		LoopbackIPv4:    loopbackFamily(activeIPv4),
		LoopbackIPv6:    loopbackFamily(activeIPv6),
		EnvAloneIsFault: false,
		Guidance:        sharedGuidanceLines(),
	}
}

func sharedGuidanceLines() []string {
	return []string{adapter.GuidanceLocalBlankZH, adapter.GuidanceAdvancedCheckZH, adapter.GuidanceNoAutoChangeZH}
}

func loopbackFamily(active *bool) string {
	if active == nil {
		return "not_checked"
	}
	if *active {
		return "listening"
	}
	return "not_applicable"
}

func proxyPresence(getenv func(string) string, keys ...string) string {
	for _, key := range keys {
		if strings.TrimSpace(getenv(key)) != "" {
			return "present"
		}
	}
	return "absent"
}

func proxyBypassState(value string) string {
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

func buildProbeDisclosure(route adapter.CatalogRoute) map[string]string {
	dest := route.ProbeHost
	egress := "destination_sees_egress_ip_not_recorded_by_app"
	extra := ""
	if route.LoopbackURL != "" {
		dest = route.LoopbackURL
		egress = "loopback_only_no_egress"
	} else if route.ProbeGstatic {
		extra = "gstatic.com"
	}
	return map[string]string{
		"destination":          dest,
		"method":               "GET",
		"egress_ip_visibility": egress,
		"cost":                 "zero",
		"notice":               adapter.ProbeDisclosureNoticeZH,
		"extra_host":           extra,
	}
}

func exposePreflightSentinel(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, adapter.ErrUnknownPreflightRoute):
		return adapter.ErrUnknownPreflightRoute
	case errors.Is(err, adapter.ErrUserConfirmationRequired):
		return adapter.ErrUserConfirmationRequired
	case errors.Is(err, adapter.ErrPreflightProberMissing):
		return adapter.ErrPreflightProberMissing
	default:
		return errors.New("preflight: probe failed")
	}
}

func writeDisclosureText(d map[string]string) error {
	return writeDisclosureTo(preflightOut, d)
}

func writeDisclosureNotice(d map[string]string) error {
	if preflightNoticeOut == nil {
		return errors.New("preflight: notice stream missing")
	}
	return writeDisclosureTo(preflightNoticeOut, d)
}

func writeDisclosureTo(w io.Writer, d map[string]string) error {
	if w == nil {
		return errors.New("preflight: disclosure stream missing")
	}
	_, err := fmt.Fprintf(w, "disclosure destination=%s method=%s egress_ip=%s cost=%s extra=%s\n%s\n", d["destination"], d["method"], d["egress_ip_visibility"], d["cost"], d["extra_host"], d["notice"])
	return err
}

func writeDisclosureJSON(d map[string]string, rep *adapter.DiagReport, errText string) error {
	payload := struct {
		adapter.DiagReport
		Disclosure map[string]string `json:"disclosure"`
		Error      string            `json:"error,omitempty"`
	}{Disclosure: d, Error: errText}
	if rep != nil {
		payload.DiagReport = *rep
	}
	enc := json.NewEncoder(preflightOut)
	enc.SetEscapeHTML(false)
	return enc.Encode(payload)
}

func writePreflightCheck(id string, jsonOut, confirmed bool) error {
	route, ok := adapter.FindRoute(id)
	if !ok {
		return adapter.ErrUnknownPreflightRoute
	}
	disclosure := buildProbeDisclosure(route)
	if !confirmed {
		disclosure["confirmation"] = "--user-confirm required"
		var err error
		if jsonOut {
			err = writeDisclosureJSON(disclosure, nil, adapter.ErrUserConfirmationRequired.Error())
		} else {
			if err = writeDisclosureText(disclosure); err == nil {
				_, err = fmt.Fprintln(preflightOut, "confirmation=--user-confirm required")
			}
		}
		if err != nil {
			return err
		}
		return adapter.ErrUserConfirmationRequired
	}
	disclosure["confirmation"] = "accepted"
	if jsonOut {
		if err := writeDisclosureNotice(disclosure); err != nil {
			return err
		}
	} else if err := writeDisclosureText(disclosure); err != nil {
		return err
	}
	parent := preflightBaseCtx()
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		err := errors.New("preflight: probe canceled")
		if jsonOut {
			_ = writeDisclosureJSON(disclosure, nil, err.Error())
		}
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	rep, err := runConfirmedProbe(ctx, adapter.CheckRequest{RouteID: id, UserInitiated: true, Seq: 1}, preflightProbe)
	if err != nil {
		err = exposePreflightSentinel(err)
		if jsonOut {
			_ = writeDisclosureJSON(disclosure, nil, err.Error())
		}
		return err
	}
	if err = rep.Event.Validate(); err != nil {
		err = errors.New("preflight: probe failed")
		if jsonOut {
			_ = writeDisclosureJSON(disclosure, nil, err.Error())
		}
		return err
	}
	if jsonOut {
		return writeDisclosureJSON(disclosure, &rep, "")
	}
	for _, seg := range rep.Segments {
		if _, err = fmt.Fprintf(preflightOut, "%s %s %s\n", seg.Name, seg.Code, seg.DetailZH); err != nil {
			return err
		}
	}
	if rep.AdvancedDetailZH != "" {
		_, err = fmt.Fprintln(preflightOut, rep.AdvancedDetailZH)
	}
	return err
}

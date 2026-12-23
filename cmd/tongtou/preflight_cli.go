package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

const preflightUsage = `usage:
  tongtou preflight [--json]
  tongtou preflight --check-route ID --user-confirm [--json]
  tongtou preflight --check-route=ID --user-confirm [--json]
  tongtou preflight --help
`

var (
	preflightOut   io.Writer           = os.Stdout
	preflightProbe adapter.RouteProber = adapter.LiveRouteProber{}
	preflightFacts                     = adapter.LiveLocalFacts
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
	if jsonOut {
		enc := json.NewEncoder(preflightOut)
		enc.SetEscapeHTML(false)
		return enc.Encode(view)
	}
	if _, err := fmt.Fprintln(preflightOut, view.HeadlineZH); err != nil {
		return err
	}
	for _, r := range routes {
		if _, err := fmt.Fprintf(preflightOut, "%s %s %s\n", r.Entry.ID, r.Entry.LabelZH, adapter.DisclosureTextZH(r.Entry.Disclosure)); err != nil {
			return err
		}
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

func writePreflightCheck(id string, jsonOut bool) error {
	rep, err := adapter.RunUserTriggeredConnectivityCheck(context.Background(), adapter.CheckRequest{
		RouteID:       id,
		UserInitiated: true,
		Seq:           1,
	}, preflightProbe)
	if err != nil {
		return err
	}
	if err := rep.Event.Validate(); err != nil {
		return err
	}
	if jsonOut {
		enc := json.NewEncoder(preflightOut)
		enc.SetEscapeHTML(false)
		return enc.Encode(rep)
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

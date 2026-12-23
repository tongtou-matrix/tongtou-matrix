package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

var (
	preflightOut   io.Writer           = os.Stdout
	preflightProbe adapter.RouteProber = adapter.LiveRouteProber{}
)

// runPreflightCmd serves inventory with no network, and a single-route check only after --user-confirm.
// main.go is wired later at I23.
func runPreflightCmd(args []string) error {
	jsonOut := false
	confirm := false
	checkID := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			jsonOut = true
		case "--user-confirm":
			confirm = true
		case "--check-route":
			if i+1 >= len(args) {
				return errors.New("preflight: --check-route requires a route id")
			}
			i++
			checkID = args[i]
		default:
			return fmt.Errorf("preflight: unknown argument %q", args[i])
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
	routes := adapter.DefaultCatalog()
	if err := adapter.ValidateCatalog(routes); err != nil {
		return err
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
	if _, err := fmt.Fprintf(preflightOut, "当前可用 %d\n", len(view.AvailableRoutes)); err != nil {
		return err
	}
	if view.ShowDirectConfigEntry {
		_, err := fmt.Fprintln(preflightOut, view.ConfigEntryLabelZH)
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

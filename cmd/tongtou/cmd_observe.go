package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
)

// collectObservation builds an in-memory, SHA-256 chained local demonstration.
func collectObservation() (observe.Snapshot, observe.AuditReport, error) {
	store := observe.NewMemoryObserveStore()
	store.PutTask(observe.TaskRecord{
		TaskID: "offline-demo", State: "observing", StageID: "verify",
		LeadSeat: "local", SpentMicroUSD: 0, BudgetCapMicroUSD: 0,
	})
	for _, step := range []struct{ kind, payload string }{
		{"snapshot_created", `{"source":"local-synthetic"}`},
		{"audit_verified", `{"network":false,"billing":false}`},
	} {
		if _, err := store.AppendEventAndAudit("offline-demo", step.kind, "tongtou", step.payload, "", ""); err != nil {
			return observe.Snapshot{}, observe.AuditReport{}, err
		}
	}
	collector := observe.NewCollector(store)
	ctx := context.Background()
	snapshot, err := collector.Collect(ctx, "offline-demo", nil)
	if err != nil {
		return snapshot, observe.AuditReport{}, err
	}
	report, err := collector.QueryAuditChain(ctx, 100)
	if err != nil {
		return snapshot, report, err
	}
	if !snapshot.AuditChainValid || !report.Valid || report.Count != 2 {
		return snapshot, report, errors.New("audit chain did not verify")
	}
	if snapshot.RemoteTelemetryEnabled {
		return snapshot, report, errors.New("unexpected remote telemetry")
	}
	return snapshot, report, nil
}

func stateObservation(s *localState, seats ...observe.SeatObserveInput) (observe.Snapshot, observe.AuditReport, error) {
	view, err := s.audit.Snapshot()
	if err != nil {
		return observe.Snapshot{}, observe.AuditReport{}, err
	}
	events := view.EventLog()
	if len(events) == 0 {
		snap := observe.Snapshot{SnapshotID: "snap-empty", State: "idle", AuditChainValid: true}
		for _, seat := range seats {
			if seat.Lifecycle != nil {
				if snap.SeatLifecycles == nil {
					snap.SeatLifecycles = make(map[string]observe.SeatLifecycle)
				}
				snap.SeatLifecycles[seat.Seat] = *seat.Lifecycle
			}
		}
		return snap, observe.AuditReport{Valid: true}, nil
	}
	collector := observe.NewCollector(view)
	ctx := context.Background()
	snap, err := collector.Collect(ctx, events[len(events)-1].TaskID, seats)
	if err != nil {
		return snap, observe.AuditReport{}, err
	}
	report, err := collector.QueryAuditChain(ctx, 100)
	return snap, report, err
}

func runObserve(args []string) error {
	if err := RejectInsecurePassphraseFlags(args); err != nil {
		return err
	}
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, "usage: tongtou observe [--state-dir DIR] [--passphrase-fd N] [--demo] [--json]\nVerify the persistent SHA-256 hash-chained audit ledger or run an isolated synthetic check (--demo).")
		return nil
	}
	fs := flag.NewFlagSet("observe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("state-dir", "", "private state directory")
	passFD := fs.Int("passphrase-fd", -1, "inherited FD carrying Vault passphrase for protected leaf state")
	demo := fs.Bool("demo", false, "isolated synthetic example")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || len(fs.Args()) != 0 {
		return errors.New("usage: tongtou observe [--state-dir DIR] [--passphrase-fd N] [--demo] [--json]")
	}
	var snapshot observe.Snapshot
	var report observe.AuditReport
	var err error
	if *demo {
		snapshot, report, err = collectObservation()
	} else {
		cleanup, uErr := unlockProcessVaultForStartup(*passFD)
		if uErr != nil {
			return uErr
		}
		defer cleanup()
		state, e := openAuditState(*dir)
		if e != nil {
			return e
		}
		snapshot, report, err = stateObservation(state)
	}
	if err != nil {
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]bool{"audit_chain_valid": false})
		}
		return errors.New("local audit chain could not be verified")
	}
	output := struct {
		SnapshotID             string `json:"snapshot_id"`
		TaskID                 string `json:"task_id"`
		State                  string `json:"state"`
		AuditChainValid        bool   `json:"audit_chain_valid"`
		AuditChainCount        int    `json:"audit_chain_count"`
		LatestAuditHash        string `json:"latest_audit_hash"`
		RemoteTelemetryEnabled bool   `json:"remote_telemetry_enabled"`
	}{
		SnapshotID: snapshot.SnapshotID, TaskID: snapshot.TaskID, State: snapshot.State,
		AuditChainValid: report.Valid, AuditChainCount: report.Count,
		LatestAuditHash: report.LatestAuditHash, RemoteTelemetryEnabled: snapshot.RemoteTelemetryEnabled,
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(output)
	}
	_, err = fmt.Fprintf(os.Stdout, "Local observation: %s\nAudit chain: valid=%t, entries=%d\nRemote telemetry: disabled\n", output.State, output.AuditChainValid, output.AuditChainCount)
	if err != nil {
		return errors.New("cannot write observation")
	}
	return nil
}

package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

// runMCP exposes bounded, read-only local tools through stdio JSON-RPC.
// The transport writes protocol frames only to stdout.
func runMCP(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: tongtou mcp")
	}
	providers := ipc.ToolProviders{
		Status: func(context.Context) (any, error) {
			return map[string]any{
				"product": "Tongtou Matrix", "mode": "offline-local",
				"network_egress": false, "external_approval": "unverified",
			}, nil
		},
		Seats: func(context.Context) (any, error) {
			return collectSeats(), nil
		},
		Redact: func(_ context.Context, input string) (any, error) {
			clean := redact.RedactCrashText(input)
			if err := redact.VerifyCleanPlainText(clean); err != nil {
				return nil, errors.New("redaction verification failed")
			}
			return map[string]string{"text": clean}, nil
		},
		Verify: func(_ context.Context, packPath string) (any, error) {
			if !filepath.IsAbs(packPath) || filepath.Clean(packPath) != packPath {
				return nil, errors.New("clean absolute pack path required")
			}
			verified, err := evidence.VerifyPack(packPath)
			if err != nil || !verified.IntegrityOK {
				return map[string]any{"status": "REJECT", "integrity_ok": false}, nil
			}
			status := "REJECT"
			if verified.OfficialPass && verified.ReviewSatisfied {
				status = "PASS"
			}
			return map[string]any{
				"status": status, "schema_ver": verified.SchemaVer,
				"integrity_ok":  verified.IntegrityOK,
				"official_pass": verified.OfficialPass,
			}, nil
		},
		Observe: func(context.Context) (any, error) {
			snapshot, report, err := collectObservation()
			if err != nil {
				return nil, errors.New("audit chain verification failed")
			}
			return map[string]any{
				"snapshot_id":              snapshot.SnapshotID,
				"audit_chain_valid":        report.Valid,
				"audit_chain_count":        report.Count,
				"remote_telemetry_enabled": false,
			}, nil
		},
	}
	server, err := ipc.NewServer(providers)
	if err != nil {
		return errors.New("cannot start local MCP server")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := server.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		return errors.New("local MCP stream ended with an error")
	}
	return nil
}

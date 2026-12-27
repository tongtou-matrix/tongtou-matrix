package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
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
	if len(args) == 1 && args[0] == "--peer-mode" {
		return relayPeerStdio(os.Stdin, os.Stdout)
	}
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, "usage: tongtou mcp [--state-dir DIR] [--worktree DIR]\nStart the directory-confined read-only stdio JSON-RPC MCP server (status, seats, redact, verify, observe).")
		return nil
	}
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("state-dir", "", "private state directory")
	tree := fs.String("worktree", "", "optional read-only root")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New("usage: tongtou mcp [--state-dir DIR] [--worktree DIR]")
	}
	root, err := cleanWorktree(*tree)
	if err != nil {
		return err
	}
	state, err := openAuditState(*dir)
	if err != nil {
		return err
	}
	server, err := newMCPServer(state, root)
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

func newMCPServer(state *localState, worktree string) (*ipc.Server, error) {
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
			return mcpVerify(state, worktree, packPath)
		},
		Observe: func(context.Context) (any, error) {
			snapshot, report, err := stateObservation(state)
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
	return ipc.NewServer(providers)
}

// Lexical containment comes before any filesystem operation on packPath.
// Both the directory check and evidence verifier reject links at every step.
func mcpVerify(s *localState, worktree, path string) (any, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || evidence.ValidPackID(filepath.Base(path)) != nil {
		return nil, ipc.ErrInvalidParams
	}
	root := filepath.Join(s.dir, "evidence")
	local := withinEvidenceRoot(root, path)
	if !local && !withinEvidenceRoot(worktree, path) {
		return nil, ipc.ErrInvalidParams
	}
	blocked := s.dir
	if local {
		blocked = ""
	}
	fd, err := openEvidenceInput(path, blocked, true)
	if err != nil {
		return nil, ipc.ErrInvalidParams
	}
	defer fd.Close()
	if filepath.Dir(path) == root {
		report, err := verifyStoredEvidence(s, filepath.Base(path), "", nil)
		if err == nil {
			return report, nil
		}
	}
	// External paths have no independently registered pin.
	v, err := evidence.VerifyPackWithTrustAnchor(path, nil)
	report := rejectedEvidence()
	if err == nil {
		report.SchemaVer = v.SchemaVer
		report.IntegrityOK = v.IntegrityOK
	}
	return report, nil
}

func withinEvidenceRoot(root, path string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	checked, err := worktreeInput(root, rel)
	return err == nil && checked == path
}

func (a *webApp) serveMCPSelfcheck(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 && !readJSON(w, r, &struct{}{}) {
		return
	}
	workbenchResult(w, func() (any, error) {
		server, err := newMCPServer(a.state, a.worktree)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"network_egress": false}
		for i, method := range []string{"initialize", "tools/list"} {
			frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": method, "params": struct{}{}})
			reply, ok := server.HandleLine(r.Context(), frame)
			var rpc struct {
				ID     int
				Result map[string]any
			}
			if !ok || json.Unmarshal(reply, &rpc) != nil || rpc.ID != i+1 || rpc.Result == nil {
				return nil, errors.New("MCP selfcheck failed")
			}
			if method == "initialize" {
				result["initialize"] = rpc.Result
			} else {
				result["tools"] = rpc.Result["tools"]
			}
		}
		if result["tools"] == nil {
			return nil, errors.New("MCP tools unavailable")
		}
		result["ok"] = true
		return result, nil
	})
}

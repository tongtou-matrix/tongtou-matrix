package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const demoBoundary = "This is a local offline synthetic exercise. Exit 0 means the published offline checks completed; it does not grant external human approval or real business authorization. Run tongtou web for the local zero-telemetry workbench."

type demoCheck struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Result string `json:"result"`
	Detail string `json:"detail"`
}

type demoOutput struct {
	Title    string      `json:"title"`
	Checks   []demoCheck `json:"checks"`
	Boundary string      `json:"boundary"`
}

func runDemo(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, "usage: tongtou demo [--json]\nRun the 4-check offline proof (redaction, cross-provider provenance, 1-byte tamper rejection, and fresh Ed25519 VerifyPack).")
		return nil
	}
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("demo takes no positional arguments")
	}
	result, err := runDemoChecks()
	if err != nil {
		return err
	}
	out := demoOutput{
		Title:    "Tongtou Matrix — offline proof in four checks",
		Checks:   result.Checks,
		Boundary: demoBoundary,
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	fmt.Fprintln(os.Stdout, out.Title)
	for i, c := range out.Checks {
		fmt.Fprintf(os.Stdout, "%d. %-38s %s — %s\n", i+1, c.Name, c.Result, c.Detail)
	}
	fmt.Fprintln(os.Stdout, "\n"+out.Boundary)
	return nil
}

func runDemoChecks() (demoResult, error) {
	if err := checkDemoRedaction(); err != nil {
		return demoResult{}, err
	}
	if err := checkDemoReviewers(); err != nil {
		return demoResult{}, err
	}
	trial, err := runDemoExperiment(true)
	if err != nil {
		return demoResult{}, err
	}
	return demoResult{
		PackID: trial.PackID,
		SHA256: trial.OriginalSHA256,
		Checks: []demoCheck{
			{"redaction", "Secret and path redaction", "PASS",
				"Synthetic key material and host path removed"},
			{"provenance", "Cross-provider independent review", "PASS",
				"Same-provider three-seat review REJECT; three distinct providers eligible"},
			{"tamper", "One-byte evidence tamper", "REJECT", trial.Diagnostic},
			{"signature", "Fresh signed evidence", "PASS",
				"Original pack passed VerifyPack with an ephemeral pinned trust anchor"},
		},
	}, nil
}

func checkDemoRedaction() error {
	// 1. The input is deliberately fake; the result must pass the real redactor.
	sample := "sk-demo-SYNTHETIC123456789 private key -----BEGIN " +
		"PRIVATE KEY----- fake -----END PRIVATE KEY----- /Users/example/private/plan.txt"
	clean := redact.RedactCrashText(sample)
	if !strings.Contains(clean, "[REDACTED]") || !strings.Contains(clean, "[PATH]") ||
		strings.Contains(clean, "SYNTHETIC123456789") || strings.Contains(clean, "/Users/example/") {
		return errors.New("redaction did not remove synthetic sensitive data")
	}
	if err := redact.VerifyCleanPlainText(clean); err != nil {
		return fmt.Errorf("redaction check: %w", err)
	}
	return nil
}

func checkDemoReviewers() error {
	// 2. Test the published self-review rule with same-provider and distinct-provider seats.
	rec := provenance.Record{ArtifactID: "synthetic-artifact", OriginSeat: "author",
		AuthorProviders: []string{"google"}, AuthorAccounts: []string{"demo-author"},
		NestedStatus: provenance.NestedNone, ProviderTrust: provenance.ProviderTrustOfficial,
		RemoteAccountOwnership: "official_direct"}
	sameA := provenance.EvaluateReviewer(rec, provenance.Reviewer{Seat: "review-1", Provider: "google", Account: "demo-r1", ProviderTrust: provenance.ProviderTrustOfficial})
	sameB := provenance.EvaluateReviewer(rec, provenance.Reviewer{Seat: "review-2", Provider: "google", Account: "demo-r2", ProviderTrust: provenance.ProviderTrustOfficial})
	otherA := provenance.EvaluateReviewer(rec, provenance.Reviewer{Seat: "review-1", Provider: "xai", Account: "demo-r1", ProviderTrust: provenance.ProviderTrustOfficial})
	otherB := provenance.EvaluateReviewer(rec, provenance.Reviewer{Seat: "review-2", Provider: "openai", Account: "demo-r2", ProviderTrust: provenance.ProviderTrustOfficial})
	if sameA.CanStampIndependent || sameB.CanStampIndependent || !otherA.CanStampIndependent || !otherB.CanStampIndependent {
		return errors.New("cross-provider self-review rule failed")
	}
	return nil
}

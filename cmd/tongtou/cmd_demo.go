package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const demoBoundary = "This is a local offline synthetic exercise. Exit 0 means the published offline checks completed; it does not grant external human approval or real business authorization. Run tongtou web for the local zero-telemetry dashboard."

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
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("demo takes no positional arguments")
	}
	root, err := os.MkdirTemp("", "tongtou-demo-*")
	if err != nil {
		return fmt.Errorf("create temporary demo: %w", err)
	}
	defer os.RemoveAll(root)
	secureRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve temporary demo directory: %w", err)
	}
	out := demoOutput{Title: "Tongtou Matrix — offline proof in four checks", Boundary: demoBoundary}
	add := func(id, name, result, detail string) {
		out.Checks = append(out.Checks, demoCheck{id, name, result, detail})
	}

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
	add("redaction", "Secret and path redaction", "PASS", "Synthetic key material and host path removed")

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

	// 3 and 4. Generate an ephemeral Ed25519 identity, pin it, sign a V2 pack,
	// verify the original, then flip one byte in a separate copy of the manifest.
	packDir, restorePin, err := makeDemoPack(secureRoot)
	if err != nil {
		return fmt.Errorf("sign synthetic pack: %w", err)
	}
	defer restorePin()
	good, err := evidence.VerifyPack(packDir)
	if err != nil || !good.IntegrityOK || !good.OfficialPass || !good.CanStampIndependent {
		return fmt.Errorf("signed synthetic pack failed verification: %v", err)
	}
	manifestPath := filepath.Join(packDir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	if err := checkDemoQuorum(raw); err != nil {
		return fmt.Errorf("provenance quorum: %w", err)
	}
	add("provenance", "Cross-provider independent review", "PASS", "Same-provider three-seat review REJECT; three distinct providers eligible")
	if len(raw) < 16 {
		return errors.New("synthetic manifest too short")
	}
	raw[len(raw)/2] ^= 1
	if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
		return err
	}
	if _, err := evidence.VerifyPack(packDir); err == nil {
		return errors.New("tampered pack was accepted")
	}
	add("tamper", "One-byte evidence tamper", "REJECT", "VerifyPack rejected a modified signed manifest")
	add("signature", "Fresh signed evidence", "PASS", "Original pack passed VerifyPack with an ephemeral pinned trust anchor")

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

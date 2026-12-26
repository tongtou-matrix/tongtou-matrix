package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
)

var hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// runVerify reports the public verification outcome without exposing local paths.
// An intact pack alone does not imply that independent review passed.
func runVerify(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, "usage: tongtou verify --dir <abs-pack-dir> [--anchor <abs-path> --anchor-sha256 <64-hex>] [--json]\nVerify an Ed25519 V2 evidence pack offline (PASS, LOCAL_PASS, or REJECT).")
		return nil
	}
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("dir", "", "evidence pack directory")
	anchor := fs.String("anchor", "", "pinned trust anchor")
	anchorSHA := fs.String("anchor-sha256", "", "anchor SHA-256")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || len(fs.Args()) != 0 {
		return errors.New("usage: tongtou verify --dir <pack-dir> [--anchor <path> --anchor-sha256 <hex>] [--json]")
	}
	if *dir == "" || !filepath.IsAbs(*dir) || filepath.Clean(*dir) != *dir {
		return errors.New("verify requires a clean absolute --dir")
	}
	if (*anchor == "") != (*anchorSHA == "") {
		return errors.New("--anchor and --anchor-sha256 must be supplied together")
	}
	if *anchor != "" && (!filepath.IsAbs(*anchor) || filepath.Clean(*anchor) != *anchor || !hexDigest.MatchString(*anchorSHA)) {
		return errors.New("invalid trust anchor pin")
	}
	if *anchor != "" {
		info, err := os.Lstat(*anchor)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 64*1024 {
			return errors.New("invalid trust anchor file")
		}
	}
	defer useEvidencePin(*anchor, *anchorSHA)()
	verified, err := evidence.VerifyPack(*dir)
	if err != nil || !verified.IntegrityOK {
		printVerifyResult(*asJSON, "REJECT", "integrity or signature check failed", "", false)
		return errors.New("evidence verification failed")
	}
	inspected, err := evidence.InspectPack(*dir)
	if err != nil || !inspected.IntegrityOK {
		printVerifyResult(*asJSON, "REJECT", "inspection failed", "", false)
		return errors.New("evidence inspection failed")
	}
	if !verified.OfficialPass || !verified.ReviewSatisfied {
		if isLocalPack(verified, *anchor, *anchorSHA) {
			printVerifyResult(*asJSON, "LOCAL_PASS", localPackTier+" local signature verified, no review approval", verified.SchemaVer, false)
			return nil
		}
		printVerifyResult(*asJSON, "REJECT", "public review rule not satisfied", verified.SchemaVer, false)
		return errors.New("public verification rule not satisfied")
	}
	printVerifyResult(*asJSON, "PASS", "signed evidence and public review rules verified", verified.SchemaVer, true)
	return nil
}

// pack and verify are synchronous CLI commands. Restore the process pin even on failure.
func useEvidencePin(path, sha string) func() {
	oldPath, oldSHA := evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256
	evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256 = path, sha
	return func() {
		evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256 = oldPath, oldSHA
	}
}

// Only call after VerifyPack. Unsigned V2 packs can have integrity without
// authentication, so require a verified signature and an explicit local profile.
func isLocalPack(v evidence.VerifyResult, path, pin string) bool {
	m := v.ManifestV2
	if !v.IntegrityOK || v.OfficialPass || v.ReviewSatisfied || v.CanStampIndependent || m == nil || m.Signature == "" {
		return false
	}
	if m.WorkflowContext != provenance.WorkflowQAConsultation || m.PolicyMode != provenance.PolicyFast ||
		m.RouteMode != "fast" || len(m.ReviewTickets) != 0 || len(m.Artifacts) != 1 ||
		m.Fingerprint.CriteriaVersion != localPackTier || m.ObjectID != "local-pack-"+pin {
		return false
	}
	// VerifyPack validated both public keys. Recheck the digest before relying
	// on the tier and task metadata from this separate, bounded read.
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
	var a evidence.TrustAnchor
	return err == nil && digestHex(raw) == pin && json.Unmarshal(raw, &a) == nil &&
		a.KeyTier == localPackTier && a.OSIsolationStatus == "ephemeral_test" && a.TaskID == m.PackID
}

func printVerifyResult(asJSON bool, status, detail, schema string, official bool) {
	if asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(struct {
			Status       string `json:"status"`
			Detail       string `json:"detail"`
			SchemaVer    string `json:"schema_ver,omitempty"`
			OfficialPass bool   `json:"official_pass"`
		}{status, detail, schema, official})
		return
	}
	_, _ = fmt.Fprintf(os.Stdout, "%s: %s\n", status, detail)
}

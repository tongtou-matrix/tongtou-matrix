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
)

var hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// runVerify reports the public verification outcome without exposing local paths.
// An intact pack alone does not imply that independent review passed.
func runVerify(args []string) error {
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
	// This command runs synchronously. The configured pin is restored before return.
	previousPath, previousSHA := evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256
	evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256 = *anchor, *anchorSHA
	defer func() {
		evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256 = previousPath, previousSHA
	}()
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
		printVerifyResult(*asJSON, "REJECT", "public review rule not satisfied", verified.SchemaVer, false)
		return errors.New("public verification rule not satisfied")
	}
	printVerifyResult(*asJSON, "PASS", "signed evidence and public review rules verified", verified.SchemaVer, true)
	return nil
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

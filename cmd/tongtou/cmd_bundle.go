package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

const (
	bundleUsage       = "usage: tongtou bundle <export|verify> [options]"
	bundleExportUsage = "usage: tongtou bundle export --in <file|-> --out <request-bundle.json> [--title <title>] [--json]"
	bundleVerifyUsage = "usage: tongtou bundle verify --report <report.json> --sig <report.sig> --pubkey <hex-or-file> [--request <request-bundle.json>] [--json]"
	maxSigFileBytes   = 4096
)

func runBundle(args []string) error {
	if isHelpArg(args) {
		printBundleUsage()
		return nil
	}
	if len(args) == 0 {
		return errors.New(bundleUsage)
	}
	switch args[0] {
	case "export":
		return runBundleExport(args[1:])
	case "verify":
		return runBundleVerify(args[1:])
	case "help", "--help", "-h":
		printBundleUsage()
		return nil
	default:
		return fmt.Errorf("unknown bundle subcommand %q; %s", args[0], bundleUsage)
	}
}

func printBundleUsage() {
	fmt.Fprintln(os.Stdout, bundleUsage)
	fmt.Fprintln(os.Stdout, "  export  Export a P0-redacted <=8 KiB UTF-8 offline request bundle (0600 atomic write)")
	fmt.Fprintln(os.Stdout, "  verify  Verify an Ed25519-signed offline report projection (zero network calls)")
}

func runBundleExport(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, bundleExportUsage)
		return nil
	}
	fs := flag.NewFlagSet("bundle export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	inPath := fs.String("in", "", "input UTF-8 file or - for stdin")
	outPath := fs.String("out", "", "output request bundle JSON path")
	title := fs.String("title", "", "optional bundle title")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *inPath == "" || *outPath == "" {
		return errors.New(bundleExportUsage)
	}

	raw, err := readBundleInput(*inPath)
	if err != nil {
		return reportBundleExportErr(*asJSON, err)
	}
	wire, bundle, err := evidence.ExportOfflineRequest(raw, *title, time.Now().UTC())
	if err != nil {
		return reportBundleExportErr(*asJSON, err)
	}
	if err := writeBundleFileAtomic0600(*outPath, wire); err != nil {
		return reportBundleExportErr(*asJSON, err)
	}

	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(struct {
			Status           string `json:"status"`
			Schema           string `json:"schema"`
			DataClass        string `json:"data_class"`
			Out              string `json:"out"`
			PayloadBytes     int    `json:"payload_bytes"`
			PayloadSHA256    string `json:"payload_sha256"`
			PayloadSHA256_16 string `json:"payload_sha256_16"`
			Redacted         bool   `json:"redacted"`
			CreatedAtUTC     string `json:"created_at_utc"`
		}{
			Status:           "OK",
			Schema:           bundle.Schema,
			DataClass:        bundle.DataClass,
			Out:              *outPath,
			PayloadBytes:     bundle.PayloadBytes,
			PayloadSHA256:    bundle.PayloadSHA256,
			PayloadSHA256_16: bundle.PayloadSHA256_16,
			Redacted:         bundle.Redacted,
			CreatedAtUTC:     bundle.CreatedAtUTC,
		})
	}
	_, err = fmt.Fprintf(os.Stdout, "OK: exported %s (%d bytes, sha256_16=%s) -> %s\n",
		bundle.Schema, bundle.PayloadBytes, bundle.PayloadSHA256_16, *outPath)
	return err
}

func runBundleVerify(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, bundleVerifyUsage)
		fmt.Fprintln(os.Stdout, "Exit 0 confirms signature, schema, verdict format and any requested binding.")
		fmt.Fprintln(os.Stdout, "A verified report can still say REJECT. Exit 1 means input or verification failed.")
		return nil
	}
	fs := flag.NewFlagSet("bundle verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reportPath := fs.String("report", "", "signed report JSON file")
	sigPath := fs.String("sig", "", "Ed25519 hex signature file")
	pubKeyArg := fs.String("pubkey", "", "Ed25519 public key (64-hex or file path)")
	var reqPath *string
	fs.Func("request", "optional request-bundle.json for request_sha256 binding", func(path string) error {
		reqPath = &path
		return nil
	})
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *reportPath == "" || *sigPath == "" || *pubKeyArg == "" {
		return reportBundleVerifyErr(*asJSON, errors.New(bundleVerifyUsage))
	}

	reportBytes, err := readBoundedRegularFile(*reportPath, evidence.MaxOfflineReportBytes)
	if err != nil {
		return reportBundleVerifyErr(*asJSON, fmt.Errorf("read --report: %w", err))
	}
	sigBytes, err := readBoundedRegularFile(*sigPath, maxSigFileBytes)
	if err != nil {
		return reportBundleVerifyErr(*asJSON, fmt.Errorf("read --sig: %w", err))
	}
	pubKeyBytes, err := resolveBundlePubKey(*pubKeyArg)
	if err != nil {
		return reportBundleVerifyErr(*asJSON, fmt.Errorf("read --pubkey: %w", err))
	}
	var reqBytes []byte
	if reqPath != nil {
		reqBytes, err = readBoundedRegularFile(*reqPath, evidence.MaxOfflineReportBytes)
		if err != nil {
			return reportBundleVerifyErr(*asJSON, fmt.Errorf("read --request: %w", err))
		}
		if len(reqBytes) == 0 {
			return reportBundleVerifyErr(*asJSON, fmt.Errorf("%w: empty --request file", evidence.ErrOfflineBundleInvalid))
		}
	}

	result, err := evidence.VerifyOfflineReportProjection(reportBytes, sigBytes, pubKeyBytes, reqBytes)
	if err != nil {
		return reportBundleVerifyErr(*asJSON, err)
	}
	return printBundleVerification(*asJSON, result)
}

func printBundleVerification(asJSON bool, result evidence.OfflineReportVerifyResult) error {
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(struct {
			Status string `json:"status"`
			evidence.OfflineReportVerifyResult
		}{Status: "VERIFIED", OfflineReportVerifyResult: result})
	}
	digest := result.RequestSHA256
	if digest == "" {
		digest = "-"
	}
	_, err := fmt.Fprintf(os.Stdout,
		"VERIFIED: signature_valid=%t request_match=%s verdict=%s report_sha256_16=%s request_sha256=%s\n",
		result.SignatureValid, result.RequestMatch, result.Verdict, result.ReportSHA256_16, digest)
	return err
}

func readBundleInput(inPath string) ([]byte, error) {
	if inPath == "-" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, evidence.MaxOfflineRequestBytes+1))
		if err != nil {
			return nil, errors.New("failed to read stdin")
		}
		if len(raw) > evidence.MaxOfflineRequestBytes {
			return nil, evidence.ErrOfflineRequestTooBig
		}
		return raw, nil
	}
	return readBoundedRegularFile(inPath, evidence.MaxOfflineRequestBytes)
}

func resolveBundlePubKey(arg string) ([]byte, error) {
	trimmed := strings.TrimSpace(arg)
	if len(trimmed) == 64 {
		if _, err := hex.DecodeString(trimmed); err == nil {
			return []byte(trimmed), nil
		}
	}
	return readBoundedRegularFile(arg, maxSigFileBytes)
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errors.New("file is unavailable")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("input must be a regular non-symlink file")
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file exceeds %d-byte limit", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("file cannot be opened")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("file changed during open")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, errors.New("file read failed")
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d-byte limit", maxBytes)
	}
	return raw, nil
}

func writeBundleFileAtomic0600(outPath string, data []byte) error {
	clean := filepath.Clean(outPath)
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return errors.New("invalid --out path")
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return errors.New("--out must not be a symlink or directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot inspect --out path")
	}
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("cannot prepare output directory")
	}
	tmp, err := os.CreateTemp(dir, ".tongtou-bundle-*.tmp")
	if err != nil {
		return errors.New("cannot create temporary output file")
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return errors.New("cannot set 0600 permissions on temporary output file")
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errors.New("cannot write temporary output file")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errors.New("cannot sync temporary output file")
	}
	if err := tmp.Close(); err != nil {
		return errors.New("cannot close temporary output file")
	}
	if info, err := os.Lstat(clean); err == nil && (info.Mode()&os.ModeSymlink != 0 || info.IsDir()) {
		return errors.New("--out changed to symlink or directory")
	}
	if err := os.Rename(tmpPath, clean); err != nil {
		return errors.New("cannot atomically replace output file")
	}
	cleanup = false
	return nil
}

func reportBundleExportErr(asJSON bool, err error) error {
	if asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(struct {
			Status string `json:"status"`
			Detail string `json:"detail"`
		}{Status: "REJECT", Detail: err.Error()})
	}
	return err
}

func reportBundleVerifyErr(asJSON bool, err error) error {
	if asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(struct {
			Status         string `json:"status"`
			SignatureValid bool   `json:"signature_valid"`
			Detail         string `json:"detail"`
		}{Status: "REJECT", SignatureValid: false, Detail: err.Error()})
	} else {
		_, _ = fmt.Fprintf(os.Stdout, "REJECT: %s\n", err)
	}
	return err
}

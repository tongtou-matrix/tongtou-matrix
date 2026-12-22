package evidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOfflineExportRequestHappyPathAndRedaction(t *testing.T) {
	ts := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	raw := []byte("Audit auth token sk-demo-SYNTHETIC123456789 at /Users/example/project/app.go")
	wire, bundle, err := ExportOfflineRequest(raw, "Audit /Users/example/doc.md", ts)
	if err != nil {
		t.Fatalf("ExportOfflineRequest failed: %v", err)
	}
	if bundle.Schema != OfflineRequestSchema {
		t.Fatalf("schema = %q, want %q", bundle.Schema, OfflineRequestSchema)
	}
	if bundle.DataClass != "P0" || !bundle.Redacted {
		t.Fatalf("unexpected metadata: data_class=%q redacted=%v", bundle.DataClass, bundle.Redacted)
	}
	if strings.Contains(string(wire), "sk-demo-SYNTHETIC123456789") || strings.Contains(string(wire), "/Users/example") {
		t.Fatalf("sensitive text leaked in wire JSON: %s", string(wire))
	}
	if !strings.Contains(bundle.PayloadUTF8, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in payload: %q", bundle.PayloadUTF8)
	}
	if bundle.PayloadBytes != len(bundle.PayloadUTF8) {
		t.Fatalf("payload_bytes = %d, want %d", bundle.PayloadBytes, len(bundle.PayloadUTF8))
	}
	if len(bundle.PayloadSHA256) != 64 || bundle.PayloadSHA256_16 != bundle.PayloadSHA256[:16] {
		t.Fatalf("invalid digest fields: %q / %q", bundle.PayloadSHA256, bundle.PayloadSHA256_16)
	}
	if bundle.CreatedAtUTC != "2026-12-22T12:00:00Z" {
		t.Fatalf("created_at_utc = %q", bundle.CreatedAtUTC)
	}

	// Deterministic output on repeated calls with same timestamp.
	wire2, _, err := ExportOfflineRequest(raw, "Audit /Users/example/doc.md", ts)
	if err != nil {
		t.Fatalf("second ExportOfflineRequest failed: %v", err)
	}
	if !bytes.Equal(wire, wire2) {
		t.Fatal("ExportOfflineRequest output is not deterministic")
	}
}

func TestOfflineExportRequestSizeBounds(t *testing.T) {
	ts := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	exact := bytes.Repeat([]byte("a"), MaxOfflineRequestBytes)
	_, bundle, err := ExportOfflineRequest(exact, "exact", ts)
	if err != nil {
		t.Fatalf("exact 8192-byte payload should pass: %v", err)
	}
	if bundle.PayloadBytes != MaxOfflineRequestBytes {
		t.Fatalf("payload_bytes = %d, want %d", bundle.PayloadBytes, MaxOfflineRequestBytes)
	}

	over := bytes.Repeat([]byte("a"), MaxOfflineRequestBytes+1)
	if _, _, err := ExportOfflineRequest(over, "over", ts); !errors.Is(err, ErrOfflineRequestTooBig) {
		t.Fatalf("expected ErrOfflineRequestTooBig for 8193 bytes, got %v", err)
	}

	// Expansion during redaction ("kb/a" -> "[REDACTED]") must also fail closed when > 8192 bytes.
	expanded := append(bytes.Repeat([]byte("a"), MaxOfflineRequestBytes-5), []byte(" kb/a")...)
	if _, _, err := ExportOfflineRequest(expanded, "expanded", ts); !errors.Is(err, ErrOfflineRequestTooBig) {
		t.Fatalf("expected ErrOfflineRequestTooBig after redaction expansion, got %v", err)
	}

	if _, _, err := ExportOfflineRequest([]byte("   \n\t "), "empty", ts); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("expected ErrOfflineBundleInvalid for blank payload, got %v", err)
	}
	if _, _, err := ExportOfflineRequest([]byte{0xff, 0xfe, 'a'}, "utf8", ts); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("expected ErrOfflineBundleInvalid for invalid UTF-8, got %v", err)
	}
	if _, _, err := ExportOfflineRequest([]byte("hello\x00world"), "nul", ts); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("expected ErrOfflineBundleInvalid for NUL byte, got %v", err)
	}
}

func TestOfflineExportRequestRejectsP3AndPrivateKeys(t *testing.T) {
	ts := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		raw   []byte
		title string
	}{
		{"core_p3 marker", []byte("contains core_p3 marker"), "t"},
		{"P3 marker", []byte("classification P3 confidential"), "t"},
		{"PEM private key", []byte("-----BEGIN PRIVATE KEY-----\nMIIE...\n-----END PRIVATE KEY-----"), "t"},
		{"keychain path", []byte("open login.keychain-db now"), "t"},
		{"JSON embedded secret", []byte(`{"note":"sk-demo-SYNTHETIC123456789"}`), "t"},
		{"core_p3 in title", []byte("benign payload"), "core_p3 title"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ExportOfflineRequest(tc.raw, tc.title, ts); !errors.Is(err, ErrOfflineP3Rejected) {
				t.Fatalf("%s: got %v, want ErrOfflineP3Rejected", tc.name, err)
			}
		})
	}
}

func TestOfflineVerifyReportProjectionHappyPathAndTamper(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := []byte(hex.EncodeToString(pub) + "\n")

	reqWire, reqBundle, err := ExportOfflineRequest(
		[]byte("Review concurrency invariants for worker shutdown."),
		"Worker Shutdown Audit",
		time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatal(err)
	}

	reportMap := map[string]any{
		"schema":         "tongtou.offline_report.v1",
		"request_sha256": reqBundle.PayloadSHA256,
		"verdict":        "PASS",
		"attribution":    "Independent Offline Review",
		"summary":        "No blockers found.",
	}
	reportBytes, err := json.MarshalIndent(reportMap, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	sigHex, err := SignOfflineReportProjection(reportBytes, priv)
	if err != nil {
		t.Fatalf("SignOfflineReportProjection: %v", err)
	}

	// Happy path with whitespace around sig/pubkey and bound request bundle.
	sigWithWS := append(append([]byte("  "), sigHex...), '\n')
	res, err := VerifyOfflineReportProjection(reportBytes, sigWithWS, pubHex, reqWire)
	if err != nil {
		t.Fatalf("VerifyOfflineReportProjection failed: %v", err)
	}
	if !res.SignatureValid || res.RequestMatch != OfflineRequestMatchMatched ||
		res.Verdict != "PASS" || res.Schema != "tongtou.offline_report.v1" ||
		res.RequestSHA256 != reqBundle.PayloadSHA256 || res.Attribution != "Independent Offline Review" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(res.ReportSHA256) != 64 || res.ReportSHA256_16 != res.ReportSHA256[:16] {
		t.Fatalf("unexpected report digest: %+v", res)
	}

	// Happy path without optional request bundle.
	resNoReq, err := VerifyOfflineReportProjection(reportBytes, sigHex, pubHex, nil)
	if err != nil || !resNoReq.SignatureValid || resNoReq.RequestMatch != OfflineRequestMatchSkipped {
		t.Fatalf("verify without request bundle failed: %+v %v", resNoReq, err)
	}

	// 1-byte tamper on report.
	tamperedReport := bytes.Clone(reportBytes)
	idx := bytes.Index(tamperedReport, []byte("PASS"))
	tamperedReport[idx] = 'F'
	if _, err := VerifyOfflineReportProjection(tamperedReport, sigHex, pubHex, reqWire); !errors.Is(err, ErrOfflineSigInvalid) {
		t.Fatalf("report 1-byte tamper: got %v, want ErrOfflineSigInvalid", err)
	}

	// 1-byte tamper on signature.
	tamperedSig := bytes.Clone(sigHex)
	if tamperedSig[0] == 'a' {
		tamperedSig[0] = 'b'
	} else {
		tamperedSig[0] = 'a'
	}
	if _, err := VerifyOfflineReportProjection(reportBytes, tamperedSig, pubHex, reqWire); !errors.Is(err, ErrOfflineSigInvalid) {
		t.Fatalf("sig 1-byte tamper: got %v, want ErrOfflineSigInvalid", err)
	}

	// 1-byte tamper on public key.
	tamperedPub := bytes.Clone(pubHex)
	if tamperedPub[0] == '0' {
		tamperedPub[0] = '1'
	} else {
		tamperedPub[0] = '0'
	}
	if _, err := VerifyOfflineReportProjection(reportBytes, sigHex, tamperedPub, reqWire); !errors.Is(err, ErrOfflineSigInvalid) {
		t.Fatalf("pubkey 1-byte tamper: got %v, want ErrOfflineSigInvalid", err)
	}

	// Request digest mismatch.
	otherReqWire, _, err := ExportOfflineRequest([]byte("Different request body."), "Other", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOfflineReportProjection(reportBytes, sigHex, pubHex, otherReqWire); !errors.Is(err, ErrOfflineDigestMismatch) {
		t.Fatalf("request digest mismatch: got %v, want ErrOfflineDigestMismatch", err)
	}

	// Report missing request_sha256 when --request is provided must fail closed.
	noReqReport := []byte(`{"schema":"tongtou.offline_report.v1","verdict":"PASS"}`)
	noReqSig, err := SignOfflineReportProjection(noReqReport, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOfflineReportProjection(noReqReport, noReqSig, pubHex, reqWire); !errors.Is(err, ErrOfflineDigestMismatch) {
		t.Fatalf("missing request_sha256: got %v, want ErrOfflineDigestMismatch", err)
	}
}

func TestOfflineVerifyRejectsDuplicateJSONKeysAndOversizedReport(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := []byte(hex.EncodeToString(pub))

	// Duplicate JSON key signed directly with Ed25519 must still be rejected fail-closed.
	dupReport := []byte(`{"schema":"tongtou.offline_report.v1","verdict":"PASS","verdict":"REJECT"}`)
	dupSig := []byte(hex.EncodeToString(ed25519.Sign(priv, offlineReportSigningMessage(dupReport))))
	if _, err := VerifyOfflineReportProjection(dupReport, dupSig, pubHex, nil); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("duplicate JSON key: got %v, want ErrOfflineBundleInvalid", err)
	}
	if _, err := SignOfflineReportProjection(dupReport, priv); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("signing duplicate JSON key should fail: %v", err)
	}

	// Case-folded duplicate JSON key must also be rejected.
	caseDupReport := []byte(`{"schema":"tongtou.offline_report.v1","Verdict":"PASS","verdict":"REJECT"}`)
	caseDupSig := []byte(hex.EncodeToString(ed25519.Sign(priv, offlineReportSigningMessage(caseDupReport))))
	if _, err := VerifyOfflineReportProjection(caseDupReport, caseDupSig, pubHex, nil); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("case-folded duplicate JSON key: got %v, want ErrOfflineBundleInvalid", err)
	}

	// Oversized report (> 1 MiB) must fail closed.
	oversized := append([]byte(`{"data":"`), bytes.Repeat([]byte("x"), MaxOfflineReportBytes)...)
	oversized = append(oversized, []byte(`"}`)...)
	if _, err := VerifyOfflineReportProjection(oversized, dupSig, pubHex, nil); !errors.Is(err, ErrOfflineBundleInvalid) {
		t.Fatalf("oversized report: got %v, want ErrOfflineBundleInvalid", err)
	}
}

func TestOfflineSignedVerdictsAndRequestPresence(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := []byte(hex.EncodeToString(pub))
	wire, request, err := ExportOfflineRequest([]byte("Review this change."), "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, verdict := range []string{"PASS", "ACCEPT", "CONDITIONAL_APPROVE", "REJECT", "BLOCKED", "EVIDENCE_GAP"} {
		t.Run(verdict, func(t *testing.T) {
			report := []byte(`{"schema":"tongtou.offline_report.v1","verdict":"` + verdict +
				`","request_sha256":"` + request.PayloadSHA256 + `"}`)
			sig, err := SignOfflineReportProjection(report, priv)
			if err != nil {
				t.Fatal(err)
			}
			got, err := VerifyOfflineReportProjection(report, sig, pubHex, wire)
			if err != nil || !got.SignatureValid || got.RequestMatch != "matched" || got.Verdict != verdict ||
				got.Schema != OfflineReportSchema || got.RequestSHA256 != request.PayloadSHA256 {
				t.Fatalf("bound report: %+v, %v", got, err)
			}
			got, err = VerifyOfflineReportProjection(report, sig, pubHex, nil)
			if err != nil || !got.SignatureValid || got.RequestMatch != "skipped" || got.Verdict != verdict {
				t.Fatalf("unbound report: %+v, %v", got, err)
			}
			for _, raw := range [][]byte{{}, []byte(" \n\t"), []byte("{"), []byte(`{"a":0,"a":1}`)} {
				got, err = VerifyOfflineReportProjection(report, sig, pubHex, raw)
				if !errors.Is(err, ErrOfflineBundleInvalid) || got != (OfflineReportVerifyResult{}) {
					t.Fatalf("invalid request %q: %+v, %v", raw, got, err)
				}
			}
		})
	}
}

func TestOfflineReportMetadataRequiredForSigningAndVerification(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := []byte(hex.EncodeToString(pub))
	for _, tc := range []struct {
		name, field string
		value       any
	}{
		{"missing schema", "schema", nil},
		{"empty schema", "schema", ""},
		{"unknown schema", "schema", "tongtou.offline_report.v2"},
		{"missing verdict", "verdict", nil},
		{"empty verdict", "verdict", ""},
		{"unknown verdict", "verdict", "APPROVED"},
		{"lowercase verdict", "verdict", "pass"},
		{"padded verdict", "verdict", "REJECT "},
		{"short digest", "request_sha256", strings.Repeat("a", 63)},
		{"long digest", "request_sha256", strings.Repeat("a", 65)},
		{"uppercase digest", "request_sha256", strings.Repeat("A", 64)},
		{"nonhex digest", "request_sha256", strings.Repeat("x", 64)},
		{"null digest", "request_sha256", json.RawMessage("null")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]any{"schema": OfflineReportSchema, "verdict": "REJECT"}
			if tc.value == nil {
				delete(fields, tc.field)
			} else {
				fields[tc.field] = tc.value
			}
			report, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := SignOfflineReportProjection(report, priv); !errors.Is(err, ErrOfflineBundleInvalid) {
				t.Fatalf("signing invalid metadata: %v", err)
			}
			sig := ed25519.Sign(priv, offlineReportSigningMessage(report))
			got, err := VerifyOfflineReportProjection(report, []byte(hex.EncodeToString(sig)), pubHex, nil)
			if !errors.Is(err, ErrOfflineBundleInvalid) || got != (OfflineReportVerifyResult{}) {
				t.Fatalf("signed invalid metadata: %+v, %v", got, err)
			}
		})
	}
}

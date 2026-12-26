package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func buildExactBytesReport(targetLen int) string {
	var b strings.Builder
	b.WriteString("# Architectural Audit Report (V1 Lossless Verification)\n\n")
	for sec := 1; b.Len() < targetLen-128; sec++ {
		fmt.Fprintf(&b, "## Section %03d — Boundary & Digest Verification\n", sec)
		b.WriteString("- Primary immutable evidence keeps exact byte count and whole-file SHA-256.\n")
		b.WriteString("- Cross-seat delivery preserves full multi-directional context without chopping.\n\n")
	}
	tailSentinel := "\n[TAIL-SENTINEL-END-41322]\n"
	rem := targetLen - len(tailSentinel) - b.Len()
	if rem < 0 {
		s := b.String()[:targetLen-len(tailSentinel)]
		return s + tailSentinel
	}
	return b.String() + strings.Repeat("X", rem) + tailSentinel
}

func setupV1ConvergeApp(t *testing.T, tid, runID string, leadOut, depAOut string) (*webApp, []threadSeatTurn, map[string]studioModel) {
	t.Helper()
	app, err := newConfiguredWebApp("zh-CN", testStateDir(t), "", false)
	if err != nil {
		t.Fatal(err)
	}
	app.execSeatHook = func(context.Context, seatExecSpec, deltaFunc) error { return nil }
	seats := []threadSeatTurn{
		{Role: "lead", Route: "cli:agy", Label: "AGY", Provider: "google", Status: "done", Output: leadOut},
		{Role: "deputy_a", Route: "cli:grok", Label: "Grok", Provider: "xai", Status: "done", Output: depAOut},
	}
	app.studio.upsertTurn(tid, "trio", threadTurn{
		ID: "turn-" + runID, RunID: runID, Prompt: "Verify V1 lossless convergence",
		Mode: "trio", Pipeline: "converge", CreatedAt: time.Now().UTC(), Seats: seats,
	})
	byRoute := map[string]studioModel{
		"cli:agy":  {Route: "cli:agy", Label: "AGY", Provider: "google"},
		"cli:grok": {Route: "cli:grok", Label: "Grok", Provider: "xai"},
	}
	return app, seats, byRoute
}

func TestV1Case1Realistic41322ByteLosslessRoundTrip(t *testing.T) {
	report := buildExactBytesReport(41322)
	if len(report) != 41322 {
		t.Fatalf("expected exact 41322-byte payload, got %d", len(report))
	}
	wantSHA := digestHex([]byte(report))

	// 1A. Terminal bus (tongtou bus post -> bus-blobs/ -> readBusRecords & trioReplyCursor.await)
	dir := testStateDir(t)
	const sid = "tt-v1-41322"
	const dspID = "dsp-41322-ok"
	var cursor trioReplyCursor
	if err := cursor.pin(dir, sid, "lead", "deputy_a", dspID); err != nil {
		t.Fatal(err)
	}
	if err := runBus([]string{
		"post", "--state-dir", dir, "--session", sid,
		"--from", "deputy_a", "--to", "lead", "--kind", "critique",
		"--reply-to", dspID, "--body", report,
	}); err != nil {
		t.Fatalf("bus post 41322 bytes failed: %v", err)
	}
	blobsDir := filepath.Join(dir, "bus-blobs")
	if info, err := os.Lstat(blobsDir); err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Fatalf("expected 0700 bus-blobs directory, got info=%v err=%v", info, err)
	}
	busPath, err := resolveBusFile(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	rawLedger, err := os.ReadFile(busPath)
	if err != nil || bytes.Contains(rawLedger, []byte("[TAIL-SENTINEL-END-41322]")) {
		t.Fatalf("expected compact JSONL ledger referencing bus-blobs without inline 41KB tail, err=%v", err)
	}
	var diskWire map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(rawLedger), &diskWire); err != nil {
		t.Fatal(err)
	}
	refsAny, _ := diskWire["payload_blob_refs"].([]any)
	if len(refsAny) != 3 || diskWire["payload_sha256"] != wantSHA || int(diskWire["payload_bytes"].(float64)) != 41322 {
		t.Fatalf("unexpected busRecord overflow metadata: refs=%d sha=%v bytes=%v", len(refsAny), diskWire["payload_sha256"], diskWire["payload_bytes"])
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Lstat(filepath.Join(blobsDir, refsAny[0].(string))); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 chunk file, got %v err=%v", fi, err)
		}
	}
	recs, _, err := readBusRecords(busPath, "lead", 0)
	if err != nil || len(recs) != 1 {
		t.Fatalf("readBusRecords failed: recs=%d err=%v", len(recs), err)
	}
	if err := recs[0].Envelope.Validate(); err != nil || len(recs[0].Envelope.Summary) > 4096 || busReplyTo(recs[0]) != dspID {
		t.Fatalf("envelope v1 compatibility or reply_to broken: err=%v len=%d ref=%q", err, len(recs[0].Envelope.Summary), recs[0].Envelope.ArtifactRef)
	}
	if got := busRecordBody(recs[0]); got != report || digestHex([]byte(got)) != wantSHA {
		t.Fatalf("busRecordBody mismatch: len=%d want=41322", len(got))
	}
	if awaited, err := cursor.await(time.Second); err != nil || awaited != report {
		t.Fatalf("cursor.await mismatch: len=%d err=%v", len(awaited), err)
	}

	// 1B. Web convergence (Round-1 proposal -> Round-2 critique -> Renegotiation -> Phase-4 vote) + Handoff
	app, seats, byRoute := setupV1ConvergeApp(t, "th-v1-41322", "run-v1-41322", report, report)
	longBlocker := "blocker-detail-" + strings.Repeat("B", 1200) + "-END-BLOCKER"
	app.execSeatHook = func(_ context.Context, spec seatExecSpec, emit deltaFunc) error {
		switch {
		case strings.Contains(spec.Prompt, "第二阶"):
			if strings.Count(spec.Prompt, "[TAIL-SENTINEL-END-41322]") != 2 {
				return errors.New("crossExamPrompt chopped 41322-byte Round-1 proposals")
			}
			emit(report, false)
		case strings.Contains(spec.Prompt, "同轮续商归零修正"):
			if !strings.Contains(spec.Prompt, "[TAIL-SENTINEL-END-41322]") || !strings.Contains(spec.Prompt, "-END-BLOCKER") {
				return errors.New("renegotiatePromptWithHistory chopped 41322-byte synthesis or blocker note")
			}
			emit(report, false)
		case strings.Contains(spec.Prompt, "第三阶"):
			if strings.Count(spec.Prompt, "[TAIL-SENTINEL-END-41322]") != 4 {
				return errors.New("verdictPrompt chopped 41322-byte proposals or critiques")
			}
			emit(report, false)
		case strings.Contains(spec.Prompt, "第四阶"):
			if spec.Role == "lead" {
				emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: adopted"), false)
			} else if strings.Contains(spec.Prompt, "\nversion: v1\n") {
				emit("VERDICT: CONTEST\nBLOCKERS: 1\nNOTE: "+longBlocker, false)
			} else {
				emit(withDeclaredVoteDigest(spec.Prompt, "VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: ISSUE VOTE-deputy_a-R0 code_review closed verified full 41322 bytes and tail sentinel"), false)
			}
		}
		return nil
	}
	rec := httptest.NewRecorder()
	ok, cerr := app.runCrossExamAndVerdict(context.Background(), &sseWriter{w: rec, flush: rec}, "th-v1-41322", "run-v1-41322", "zh-CN", "", seats, byRoute)
	if cerr != nil || !ok {
		t.Fatalf("expected 41322-byte Web convergence to pass, got ok=%v err=%v body=%s", ok, cerr, rec.Body.String())
	}
	th := app.studio.getThread("th-v1-41322")
	if th == nil || len(th.Turns) == 0 || th.Turns[0].Synthesis != report {
		t.Fatalf("persisted synthesis mismatch: got len=%d", len(th.Turns[0].Synthesis))
	}

	// Oversized (> 128 KiB) seat draft must fail closed as ERR_EVIDENCE_GAP and refuse convergence
	overDraft := strings.Repeat("Z", maxLosslessReviewItemBytes+10)
	app2, overSeats, byRoute2 := setupV1ConvergeApp(t, "th-v1-over", "run-v1-over", overDraft, "ok peer draft")
	app2.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		emit("VERDICT: ACCEPT\nBLOCKERS: 0\nNOTE: ok", false)
		return nil
	}
	rec2 := httptest.NewRecorder()
	ok2, _ := app2.runCrossExamAndVerdict(context.Background(), &sseWriter{w: rec2, flush: rec2}, "th-v1-over", "run-v1-over", "zh-CN", "", overSeats, byRoute2)
	if ok2 || !strings.Contains(rec2.Body.String(), "ERR_EVIDENCE_GAP") {
		t.Fatalf("expected >128KiB draft to fail closed with ERR_EVIDENCE_GAP, got ok=%v sse=%s", ok2, rec2.Body.String())
	}
}

func TestV1Case2CRLFAndTrailingWhitespaceExactPreservation(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-crlf"
	exact := "  header-line  \r\ncol_a\tcol_b   \r\nsecond-line\nfinal-trailing-spaces     \r\n   "
	var cur trioReplyCursor
	if err := cur.pin(dir, sid, "lead", "deputy_b", "dsp-crlf"); err != nil {
		t.Fatal(err)
	}
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "deputy_b", "--to", "lead",
		"--reply-to", "dsp-crlf", "--body", exact,
	}); err != nil {
		t.Fatal(err)
	}
	busPath, _ := resolveBusFile(dir, sid)
	recs, _, err := readBusRecords(busPath, "lead", 0)
	if err != nil || len(recs) != 1 {
		t.Fatalf("readBusRecords failed: %v", err)
	}
	if err := recs[0].Envelope.Validate(); err != nil {
		t.Fatalf("envelope must strip control chars from Summary while preserving blob: %v", err)
	}
	if got := busRecordBody(recs[0]); got != exact {
		t.Fatalf("CRLF/whitespace altered: got %q want %q", got, exact)
	}
	if awaited, err := cur.await(time.Second); err != nil || awaited != exact {
		t.Fatalf("await altered CRLF/whitespace: got %q err=%v", awaited, err)
	}
}

func TestV1Case3MultiByteCJKStraddling4032And4096AndChunkBoundaries(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-cjk"
	// Place 3-byte CJK runes ('审' = 3 bytes) straddling the summary boundary at 4032 and a custom chunk boundary at 4096.
	var b strings.Builder
	b.WriteString(strings.Repeat("a", 4030)) // 4030..4033 straddles 4032!
	b.WriteString("审")
	b.WriteString(strings.Repeat("b", 4094-b.Len())) // 4094..4097 straddles 4096!
	b.WriteString("计")
	b.WriteString(strings.Repeat("中", 300))
	payload := b.String()
	if !utf8.ValidString(payload) {
		t.Fatal("constructed payload must be valid UTF-8")
	}
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "deputy_a", "--to", "lead",
		"--chunk-size", "4096", "--body", payload,
	}); err != nil {
		t.Fatalf("CJK chunked bus send failed: %v", err)
	}
	busPath, _ := resolveBusFile(dir, sid)
	recs, _, err := readBusRecords(busPath, "lead", 0)
	if err != nil || len(recs) != 1 {
		t.Fatalf("readBusRecords failed: %v", err)
	}
	if !utf8.ValidString(recs[0].Envelope.Summary) || len(recs[0].Envelope.Summary) > 4032 || recs[0].Envelope.Validate() != nil {
		t.Fatalf("summary split UTF-8 rune at 4032 boundary: valid=%v len=%d", utf8.ValidString(recs[0].Envelope.Summary), len(recs[0].Envelope.Summary))
	}
	if got := busRecordBody(recs[0]); got != payload || !utf8.ValidString(got) {
		t.Fatalf("reconstructed CJK payload corrupted across chunk boundaries: got len=%d want=%d", len(got), len(payload))
	}
}

func TestV1Case4Threshold4031To4097BoundaryTransitions(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-bounds"
	busPath, err := resolveBusFile(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		size     int
		wantBlob bool
	}{
		{4031, false},
		{4032, false},
		{4096, true},
		{4097, true},
	} {
		msg := strings.Repeat("m", tc.size-8) + fmt.Sprintf("-%07d", tc.size)
		if len(msg) != tc.size {
			t.Fatalf("bad fixture len %d != %d", len(msg), tc.size)
		}
		if err := runBusSend([]string{
			"--state-dir", dir, "--session", sid, "--from", "lead", "--to", "deputy_a", "--body", msg,
		}); err != nil {
			t.Fatalf("size %d send failed: %v", tc.size, err)
		}
		recs, maxSeq, err := readBusRecords(busPath, "deputy_a", 0)
		if err != nil {
			t.Fatalf("size %d read failed: %v", tc.size, err)
		}
		last := recs[len(recs)-1]
		if last.Seq != maxSeq || last.Envelope.Validate() != nil || len(last.Envelope.Summary) > 4096 {
			t.Fatalf("size %d envelope invalid: len(summary)=%d", tc.size, len(last.Envelope.Summary))
		}
		meta, hasMeta := last.payloadMeta()
		if tc.wantBlob != (hasMeta && len(meta.PayloadBlobRefs) > 0) {
			t.Fatalf("size %d wantBlob=%v got meta=%+v", tc.size, tc.wantBlob, meta)
		}
		if got := busRecordBody(last); got != msg {
			t.Fatalf("size %d round-trip mismatch: got=%d want=%d", tc.size, len(got), len(msg))
		}
	}
}

func TestV1Case5MissingAndOutOfOrderChunkRejection(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-chunks"
	msg := strings.Repeat("chunk-order-check-", 600)
	refs, prov, err := storeBusPayloadChunks(dir, []byte(msg), busBlobWriteOpts{
		Session: sid, FromSeat: "deputy_a", ToSeat: "lead", ChunkSize: 4096, RequireClean: true,
	})
	if err != nil || len(refs) < 3 {
		t.Fatalf("expected >=3 chunks, got %d err=%v", len(refs), err)
	}
	// Out-of-order chunk list
	swapped := []string{refs[1], refs[0], refs[2]}
	if len(refs) > 3 {
		swapped = append(swapped, refs[3:]...)
	}
	if _, err := reconstructBusPayloadChunks(dir, swapped, prov.EffectiveSHA256(), len(msg), "lead", sid, time.Now()); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP on out-of-order chunks, got %v", err)
	}
	// Missing chunk on disk (also exercise readBusRecords & cursor.await fail-closed)
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "deputy_a", "--to", "lead",
		"--reply-to", "dsp-miss", "--chunk-size", "4096", "--body", msg,
	}); err != nil {
		t.Fatal(err)
	}
	busPath, _ := resolveBusFile(dir, sid)
	recs, _, err := readBusRecords(busPath, "lead", 0)
	if err != nil || len(recs) != 1 {
		t.Fatal(err)
	}
	meta, _ := recs[0].payloadMeta()
	if err := os.Remove(filepath.Join(dir, "bus-blobs", meta.PayloadBlobRefs[1])); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBusRecords(busPath, "lead", 0); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP on missing chunk in readBusRecords, got %v", err)
	}
	cur := trioReplyCursor{path: busPath, session: sid, from: "lead", to: "deputy_a", dispatchID: "dsp-miss"}
	if _, err := cur.await(50 * time.Millisecond); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP in cursor.await on missing chunk, got %v", err)
	}
}

func TestV1Case6SHA256TamperAndSymlinkRejection(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-tamper"
	msg := strings.Repeat("integrity-verified-", 400)
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "deputy_b", "--to", "lead", "--chunk-size", "4096", "--body", msg,
	}); err != nil {
		t.Fatal(err)
	}
	busPath, _ := resolveBusFile(dir, sid)
	recs, _, err := readBusRecords(busPath, "lead", 0)
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := recs[0].payloadMeta()
	chunkPath := filepath.Join(dir, "bus-blobs", meta.PayloadBlobRefs[0])
	origChunkRaw, err := os.ReadFile(chunkPath)
	if err != nil {
		t.Fatal(err)
	}
	var ch busBlobChunk
	if err := json.Unmarshal(origChunkRaw, &ch); err != nil {
		t.Fatal(err)
	}
	// Recompute both local hashes. The reference and whole payload are still pinned by the ledger.
	ch.Data[0] ^= 0x01
	ch.ChunkSHA256 = digestHex(ch.Data)
	ch.MetaSHA256 = ch.metadataDigest()
	forgedRaw, _ := json.Marshal(ch)
	if err := os.WriteFile(chunkPath, forgedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBusRecords(busPath, "lead", 0); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP on tampered chunk payload, got %v", err)
	}
	// Replace chunk file with symlink -> must also reject with ERR_EVIDENCE_GAP.
	if runtime.GOOS != "windows" {
		decoy := filepath.Join(dir, "decoy.json")
		_ = os.WriteFile(decoy, origChunkRaw, 0o600)
		_ = os.Remove(chunkPath)
		if os.Symlink(decoy, chunkPath) == nil {
			if _, _, err := readBusRecords(busPath, "lead", 0); !errors.Is(err, errEvidenceGap) {
				t.Fatalf("expected ERR_EVIDENCE_GAP on symlink blob, got %v", err)
			}
		}
	}
}

func TestV1Case7ExpiredAttachmentTTLAndGCRejection(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-ttl"
	msg := strings.Repeat("ephemeral-attachment-", 300)
	busPath, _ := resolveBusFile(dir, sid)
	env, ok := mintBusEnvelope(sid, "collab", "deputy_a", "lead", "proposal", msg)
	if !ok {
		t.Fatal("mintBusEnvelope failed")
	}
	past := time.Now().UTC().Add(-2 * time.Hour)
	refs, prov, err := storeBusPayloadChunks(dir, []byte(msg), busBlobWriteOpts{
		Session: sid, FromSeat: "deputy_a", ToSeat: "lead", TTL: time.Hour, Now: past,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.ArtifactSHA256 = prov.EffectiveSHA256()
	rec := busRecord{
		Envelope: env,
		payload: busPayloadMeta{
			PayloadBlobRefs: refs, PayloadSHA256: prov.EffectiveSHA256(), PayloadBytes: len(msg),
		},
	}
	if _, err := appendBusRecord(busPath, rec); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBusRecords(busPath, "lead", 0); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP on expired attachment TTL, got %v", err)
	}
	if removed := gcExpiredBusBlobs(dir, time.Now().UTC()); removed < 1 {
		t.Fatalf("expected gcExpiredBusBlobs to remove >=1 expired blob, removed=%d", removed)
	}
}

func TestV1Case8RestrictedAndUnauthorizedSeatRejection(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-acl"
	msg := strings.Repeat("restricted-tier-evidence-", 300)
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "lead", "--to", "*",
		"--allow-seats", "lead,deputy_a", "--body", msg,
	}); err != nil {
		t.Fatal(err)
	}
	busPath, _ := resolveBusFile(dir, sid)
	recs, _, err := readBusRecords(busPath, "deputy_a", 0)
	if err != nil || len(recs) != 1 || busRecordBody(recs[0]) != msg {
		t.Fatalf("authorized seat deputy_a should read attachment, got err=%v", err)
	}
	for _, unauth := range []string{"deputy_b", "*", "all", "", "outsider"} {
		if _, _, err := readBusRecords(busPath, unauth, 0); !errors.Is(err, errEvidenceGap) {
			t.Fatalf("expected ERR_EVIDENCE_GAP for unauthorized seat %q, got %v", unauth, err)
		}
	}
}

func TestV1Case9SensitiveTokenBlockedAndDerivativeDigestSeparated(t *testing.T) {
	dir := testStateDir(t)
	const sid = "tt-v1-redact"
	rawSecret := "Audit log line\r\nAuthorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig\r\napi_key=sk-live-abcdef1234567890\r\n"

	// 9A. Unredacted secret on bus send is blocked fail-closed with 0 records written.
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "lead", "--to", "deputy_a", "--body", rawSecret,
	}); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP blocking raw secret token, got %v", err)
	}
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "lead", "--to", "deputy_a", "--redact", "--body", "core_p3 material",
	}); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected ERR_EVIDENCE_GAP blocking P3 marker even with --redact, got %v", err)
	}
	// Faulty transform that leaves secret unredacted must fail VerifyCleanFinalBytes!
	if _, _, err := deriveRedactedPayload([]byte(rawSecret), func(in []byte) ([]byte, error) { return in, nil }); !errors.Is(err, errEvidenceGap) {
		t.Fatalf("expected faulty transform leaking token to fail VerifyCleanFinalBytes, got %v", err)
	}
	busPath, _ := resolveBusFile(dir, sid)
	if recs, _, err := readBusLedger(busPath, "", 0); err != nil || len(recs) != 0 {
		t.Fatalf("expected 0 records after blocked secret sends, got %d", len(recs))
	}

	// 9B. Redacted derivative separates DerivativeSHA256 from OriginalSHA256 and passes VerifyCleanFinalBytes.
	cleanBytes, prov, err := deriveRedactedPayload([]byte(rawSecret), nil)
	if err != nil {
		t.Fatalf("deriveRedactedPayload failed: %v", err)
	}
	if !prov.IsRedactedDerivative || prov.OriginalSHA256 == "" || prov.DerivativeSHA256 == "" || prov.OriginalSHA256 == prov.DerivativeSHA256 {
		t.Fatalf("expected separated original vs derivative digests, got %+v", prov)
	}
	if strings.Contains(string(cleanBytes), "sk-live-") || strings.Contains(string(cleanBytes), "eyJhbGci") {
		t.Fatalf("secret survived redaction: %q", string(cleanBytes))
	}
	if err := runBusSend([]string{
		"--state-dir", dir, "--session", sid, "--from", "lead", "--to", "deputy_a", "--redact", "--body", rawSecret,
	}); err != nil {
		t.Fatalf("bus send --redact failed: %v", err)
	}
	recs, _, err := readBusRecords(busPath, "deputy_a", 0)
	if err != nil || len(recs) != 1 {
		t.Fatalf("read redacted derivative failed: %v", err)
	}
	meta, _ := recs[0].payloadMeta()
	if !meta.IsRedactedDerivative || recs[0].Envelope.ArtifactSHA256 != prov.DerivativeSHA256 || recs[0].Envelope.ArtifactSHA256 == prov.OriginalSHA256 {
		t.Fatalf("envelope shared original digest or missed derivative flag: envSHA=%s origSHA=%s derivSHA=%s", recs[0].Envelope.ArtifactSHA256, prov.OriginalSHA256, prov.DerivativeSHA256)
	}

	// 9C. Web handoff >128KiB -> 413 ERR_EVIDENCE_GAP, non-vote preview marker, and Linux shell/tmux helpers.
	app, _, _ := setupV1ConvergeApp(t, "th-v1-ho", "run-v1-ho", "a", "b")
	overBody, _ := json.Marshal(map[string]string{
		"thread_id": "th-v1-ho", "from_role": "lead", "to_role": "deputy_a",
		"to_route": "cli:grok", "content": strings.Repeat("H", maxLosslessReviewItemBytes+1),
	})
	hReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/handoff", bytes.NewReader(overBody))
	signTestRequest(app, hReq)
	hRec := httptest.NewRecorder()
	app.handler().ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), "spill-") || strings.Contains(hRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected live spill handoff, got %d %s", hRec.Code, hRec.Body.String())
	}
	if exc := truncatePreviewWithMarker(strings.Repeat("P", 70000), maxLosslessPreviewBytes); !strings.Contains(exc, "[TRUNCATED bytes=65536/70000 full_sha256_16=") {
		t.Fatalf("missing non-vote [TRUNCATED bytes=... full_sha256_16=...] marker: %q", exc[len(exc)-80:])
	}
	if got := resolveFallbackShell("linux", "/nonexistent/shell"); got != "/bin/sh" {
		t.Fatalf("expected /bin/sh Linux fallback for invalid $SHELL, got %q", got)
	}
	if msg := missingTmuxErrorMessage("linux"); !strings.Contains(msg, "apt install tmux") || strings.Contains(msg, "brew install") {
		t.Fatalf("expected Linux distro package manager hint, got %q", msg)
	}
}

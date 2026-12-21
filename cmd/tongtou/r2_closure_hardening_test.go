package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestR2MultiSeatViewerAndPerRecordDegradation(t *testing.T) {
	ch := busBlobChunk{FromSeat: "lead", ToSeat: "grok", AllowedSeats: []string{"lead", "grok"}}
	if !ch.permits("codex,grok") {
		t.Fatal("expected comma-separated viewer set containing authorized seat to be permitted")
	}
	if ch.permits("codex,claude") {
		t.Fatal("expected viewer set without authorized seat to be denied")
	}
	if ch.permits("grok,*") || ch.permits("grok,all") || ch.permits("") {
		t.Fatal("expected wildcard/empty viewer tokens to be denied fail-closed")
	}

	// Head-of-line non-blocking: first record unauthorized for codex, second record authorized for codex.
	sdir := t.TempDir()
	busDir := filepath.Join(sdir, "bus")
	if err := os.MkdirAll(busDir, 0700); err != nil {
		t.Fatal(err)
	}
	busPath := filepath.Join(busDir, "sess-r2.jsonl")
	now := time.Now().UTC()
	body1 := []byte(strings.Repeat("grok-only-secret-line\n", 300))
	refs1, prov1, err := storeBusPayloadChunks(sdir, body1, busBlobWriteOpts{
		Session: "sess-r2", FromSeat: "lead", ToSeat: "grok", AllowedSeats: []string{"lead", "grok"}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	body2 := []byte(strings.Repeat("codex-authorized-line\n", 300))
	refs2, prov2, err := storeBusPayloadChunks(sdir, body2, busBlobWriteOpts{
		Session: "sess-r2", FromSeat: "lead", ToSeat: "codex", AllowedSeats: []string{"lead", "codex"}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	recs := []busRecord{
		{
			Seq: 1,
			Envelope: protocol.Envelope{
				TaskID: "sess-r2", FromSeat: "lead", ToSeat: "grok", ArtifactSHA256: prov1.OriginalSHA256,
			},
			payload: busPayloadMeta{PayloadBlobRefs: refs1, PayloadSHA256: prov1.OriginalSHA256, PayloadBytes: len(body1)},
		},
		{
			Seq: 2,
			Envelope: protocol.Envelope{
				TaskID: "sess-r2", FromSeat: "lead", ToSeat: "codex", ArtifactSHA256: prov2.OriginalSHA256,
			},
			payload: busPayloadMeta{PayloadBlobRefs: refs2, PayloadSHA256: prov2.OriginalSHA256, PayloadBytes: len(body2)},
		},
	}
	if err := hydrateBusRecords(busPath, recs, "codex"); err != nil {
		t.Fatalf("expected second authorized record to succeed without head-of-line block, got: %v", err)
	}
	if recs[0].payload.HasFullBody || recs[0].payload.AttachmentStatus != "unauthorized" || len(recs[0].payload.PayloadBlobRefs) != 0 || recs[0].payload.PayloadSHA256 != "" || recs[0].Envelope.ArtifactSHA256 != "" {
		t.Fatalf("expected unauthorized record 0 to degrade cleanly without leaking refs/sha/envelope digest, got: payload=%+v envSHA=%q", recs[0].payload, recs[0].Envelope.ArtifactSHA256)
	}
	if recs[0].Envelope.Summary != "" {
		t.Fatalf("expected Envelope.Summary to remain untouched on unauthorized degradation, got: %q", recs[0].Envelope.Summary)
	}
	if got := busRecordBody(recs[0]); !strings.Contains(got, "ERR_EVIDENCE_GAP") {
		t.Fatalf("expected busRecordBody to report ERR_EVIDENCE_GAP, got: %q", got)
	}
	if !recs[1].payload.HasFullBody || recs[1].payload.FullBody != string(body2) {
		t.Fatal("expected authorized record 1 full body to hydrate verbatim")
	}

	// M5: Plain non-attachment record alongside an unauthorized attachment must still deliver the plain record.
	plainAndUnauth := []busRecord{
		{Seq: 1, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "all", Summary: "plain-readable-note"}},
		{
			Seq:      2,
			Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "grok", ArtifactSHA256: prov1.OriginalSHA256},
			payload:  busPayloadMeta{PayloadBlobRefs: refs1, PayloadSHA256: prov1.OriginalSHA256, PayloadBytes: len(body1)},
		},
	}
	if err := hydrateBusRecords(busPath, plainAndUnauth, "codex"); err != nil {
		t.Fatalf("M5: expected plain record + unauthorized attachment to succeed, got: %v", err)
	}
	if plainAndUnauth[1].payload.AttachmentStatus != "unauthorized" || plainAndUnauth[1].Envelope.ArtifactSHA256 != "" {
		t.Fatalf("M5/G4-7: expected record 1 degraded to unauthorized with cleared Envelope.ArtifactSHA256, got: %+v envSHA=%q", plainAndUnauth[1].payload, plainAndUnauth[1].Envelope.ArtifactSHA256)
	}

	// M7: Re-hydrating a committed degraded record must keep unauthorized status idempotently.
	if err := hydrateBusRecords(busPath, plainAndUnauth, "codex"); err != nil {
		t.Fatalf("M7: re-hydrating slice with committed degraded record alongside plain record must succeed, got: %v", err)
	}
	if plainAndUnauth[1].payload.AttachmentStatus != "unauthorized" || plainAndUnauth[1].payload.HasFullBody {
		t.Fatalf("M7: re-hydrated degraded record must remain unauthorized, got: %+v", plainAndUnauth[1].payload)
	}
	committedOnly := []busRecord{plainAndUnauth[1]}
	if err := hydrateBusRecords(busPath, committedOnly, "codex"); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("M7: re-hydrating standalone committed degraded record must return unauthorized, got: %v", err)
	}

	// G-B2: JSON round-trip MUST preserve AttachmentStatus="unauthorized" and NEVER upgrade payload_body without hydration.
	degradedJSON, err := json.Marshal(plainAndUnauth[1])
	if err != nil {
		t.Fatal(err)
	}
	var roundTripped busRecord
	if err := json.Unmarshal(degradedJSON, &roundTripped); err != nil {
		t.Fatal(err)
	}
	if roundTripped.payload.AttachmentStatus != "unauthorized" || roundTripped.payload.HasFullBody {
		t.Fatalf("G-B2: JSON round-trip lost unauthorized status: %+v", roundTripped.payload)
	}
	if got := busRecordBody(roundTripped); !strings.Contains(got, "ERR_EVIDENCE_GAP") {
		t.Fatalf("G-B2: round-tripped degraded record fell back to summary: %q", got)
	}
	forgedWire := []byte(`{"seq":9,"envelope":{"task_id":"sess-r2","from_seat":"lead","to_seat":"grok","summary":"x"},"payload_sha256":"` + digestHex([]byte("forged-secret")) + `","payload_bytes":13,"payload_body":"forged-secret"}`)
	var forgedRec busRecord
	if err := json.Unmarshal(forgedWire, &forgedRec); err != nil {
		t.Fatal(err)
	}
	if forgedRec.payload.HasFullBody || forgedRec.payload.FullBody != "" {
		t.Fatalf("G-B2: UnmarshalJSON must not trust wire payload_body without viewer hydration: %+v", forgedRec.payload)
	}

	// C-B1: Short payload with --allow-seats must NOT leak plaintext via Envelope.Summary.
	shortState := filepath.Join(sdir, "state-short")
	if err := os.MkdirAll(shortState, 0700); err != nil {
		t.Fatal(err)
	}
	shortSecret := "short-acl-secret-42"
	if err := runBusSend([]string{"--state-dir", shortState, "--session", "sess-short", "--from", "lead", "--to", "grok", "--allow-seats", "lead,grok", "--body", shortSecret}); err != nil {
		t.Fatalf("C-B1: runBusSend short ACL failed: %v", err)
	}
	shortBusPath := filepath.Join(shortState, "bus", "sess-short.jsonl")
	shortRecs, _, err := readBusLedger(shortBusPath, "", 0)
	if err != nil || len(shortRecs) != 1 {
		t.Fatalf("C-B1: readBusLedger failed: recs=%d err=%v", len(shortRecs), err)
	}
	if strings.Contains(shortRecs[0].Envelope.Summary, shortSecret) {
		t.Fatalf("C-B1: restricted short payload leaked into Envelope.Summary: %q", shortRecs[0].Envelope.Summary)
	}
	unauthShort := append([]busRecord(nil), shortRecs...)
	if err := hydrateBusRecords(shortBusPath, unauthShort, "codex"); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("C-B1: unauthorized viewer must be rejected on short ACL record, got: %v", err)
	}
	authShort := append([]busRecord(nil), shortRecs...)
	if err := hydrateBusRecords(shortBusPath, authShort, "grok"); err != nil {
		t.Fatalf("C-B1: authorized viewer failed on short ACL record: %v", err)
	}
	if got := busRecordBody(authShort[0]); got != shortSecret {
		t.Fatalf("C-B1: authorized viewer body mismatch: got=%q want=%q", got, shortSecret)
	}

	// Negative TTL must be rejected fail-closed.
	if _, _, err := storeBusPayloadChunks(sdir, []byte("neg-ttl"), busBlobWriteOpts{Session: "sess-r2", TTL: -time.Second}); err == nil || !strings.Contains(err.Error(), "negative attachment ttl") {
		t.Fatalf("expected negative TTL rejection in storeBusPayloadChunks, got: %v", err)
	}
	if err := runBusSend([]string{"--state-dir", shortState, "--session", "sess-short", "--from", "lead", "--to", "*", "--ttl", "-1s", "--body", "neg"}); err == nil || !strings.Contains(err.Error(), "negative attachment ttl") {
		t.Fatalf("expected negative TTL rejection in runBusSend, got: %v", err)
	}

	// G4-12: Invalid/wildcard/blank --allow-seats must fail closed AND write zero ledger rows.
	beforeBadACL, _, _ := readBusLedger(shortBusPath, "", 0)
	for _, badACL := range []string{"*", "all", "   ", "grok,*", "lead,all", "grok,"} {
		if err := runBusSend([]string{"--state-dir", shortState, "--session", "sess-short", "--from", "lead", "--to", "*", "--allow-seats", badACL, "--body", "secret"}); err == nil || !strings.Contains(err.Error(), "invalid --allow-seats") {
			t.Fatalf("G4-12: expected fail-closed rejection for --allow-seats %q, got: %v", badACL, err)
		}
	}
	afterBadACL, _, err := readBusLedger(shortBusPath, "", 0)
	if err != nil || len(afterBadACL) != len(beforeBadACL) {
		t.Fatalf("G4-12: failed --allow-seats wrote unexpected ledger rows: before=%d after=%d err=%v", len(beforeBadACL), len(afterBadACL), err)
	}

	// R2 / S-TTL-LAYER: --ttl out-of-bounds (< 5m or > 720h) must fail closed in BOTH CLI and library layers.
	for _, badTTL := range []string{"1s", "4m59s", "721h"} {
		if err := runBusSend([]string{"--state-dir", shortState, "--session", "sess-short", "--from", "lead", "--to", "*", "--ttl", badTTL, "--body", "ttl-bound"}); err == nil || !strings.Contains(err.Error(), "between 5m and 720h") {
			t.Fatalf("R2: expected CLI TTL bounds rejection for %q, got: %v", badTTL, err)
		}
	}
	for _, badDur := range []time.Duration{time.Second, 721 * time.Hour} {
		if _, _, err := storeBusPayloadChunks(sdir, []byte("bad-ttl"), busBlobWriteOpts{Session: "sess-r2", TTL: badDur}); err == nil || !strings.Contains(err.Error(), "between 5m and 720h") {
			t.Fatalf("S-TTL-LAYER: expected library TTL bounds rejection for %v, got: %v", badDur, err)
		}
	}

	// R1 / G4-9: Directed --to without --allow-seats is routing-only at BOTH short and long payload lengths.
	if err := runBusSend([]string{"--state-dir", shortState, "--session", "sess-route", "--from", "lead", "--to", "grok", "--body", "routing-only-note"}); err != nil {
		t.Fatalf("G4-9: directed --to short send failed: %v", err)
	}
	longRouteBody := strings.Repeat("directed-routing-long-line\n", 300)
	if err := runBusSend([]string{"--state-dir", shortState, "--session", "sess-route", "--from", "lead", "--to", "grok", "--body", longRouteBody}); err != nil {
		t.Fatalf("R1: directed --to long send failed: %v", err)
	}
	routeBusPath := filepath.Join(shortState, "bus", "sess-route.jsonl")
	routeRecs, _, err := readBusLedger(routeBusPath, "", 0)
	if err != nil || len(routeRecs) != 2 || routeRecs[0].Envelope.Summary != "routing-only-note" {
		t.Fatalf("R1/G4-9: expected directed routing records, got recs=%d err=%v", len(routeRecs), err)
	}
	if err := hydrateBusRecords(routeBusPath, routeRecs, "codex"); err != nil || busRecordBody(routeRecs[1]) != longRouteBody {
		t.Fatalf("R1: directed --to long message without --allow-seats must remain routing-only readable by codex, err=%v", err)
	}

	// R2 / B-R2-GC: Expired attachment degrades per-record BOTH before GC AND AFTER gcExpiredBusBlobs deletes the file!
	expRefs, expProv, err := storeBusPayloadChunks(sdir, []byte(strings.Repeat("expired-doc\n", 200)), busBlobWriteOpts{
		Session: "sess-r2", FromSeat: "lead", ToSeat: "*", TTL: time.Hour, Now: now.Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	mixedExpired := []busRecord{
		{Seq: 1, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "*", ArtifactSHA256: expProv.OriginalSHA256},
			payload: busPayloadMeta{PayloadBlobRefs: expRefs, PayloadSHA256: expProv.OriginalSHA256, PayloadBytes: expProv.EffectiveBytes, PayloadExpiresAtUnix: expProv.ExpiresAtUnix}},
		{Seq: 2, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "*", Summary: "newer-live-note"}},
	}
	if err := hydrateBusRecords(busPath, mixedExpired, "codex"); err != nil {
		t.Fatalf("R2(pre-GC): expired attachment must degrade per-record without blocking newer plain record, got: %v", err)
	}
	if mixedExpired[0].payload.AttachmentStatus != "expired" || mixedExpired[0].Envelope.ArtifactSHA256 != "" || !strings.Contains(busRecordBody(mixedExpired[0]), "attachment expired") {
		t.Fatalf("R2(pre-GC): expected degraded expired record 0, got payload=%+v envSHA=%q body=%q", mixedExpired[0].payload, mixedExpired[0].Envelope.ArtifactSHA256, busRecordBody(mixedExpired[0]))
	}
	// Run GC to physically delete expired chunk(s), then re-read a fresh ledger record carrying PayloadExpiresAtUnix!
	if removed := gcExpiredBusBlobs(sdir, now); removed < 1 {
		t.Fatalf("B-R2-GC: expected gcExpiredBusBlobs to remove expired chunk, removed=%d", removed)
	}
	postGC := []busRecord{
		{Seq: 1, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "*", ArtifactSHA256: expProv.OriginalSHA256},
			payload: busPayloadMeta{PayloadBlobRefs: expRefs, PayloadSHA256: expProv.OriginalSHA256, PayloadBytes: expProv.EffectiveBytes, PayloadExpiresAtUnix: expProv.ExpiresAtUnix}},
		{Seq: 2, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "*", Summary: "newer-post-gc-note"}},
	}
	if err := hydrateBusRecords(busPath, postGC, "codex"); err != nil {
		t.Fatalf("B-R2-GC(post-GC): expired blob deleted by GC must STILL degrade per-record without blocking newer record, got: %v", err)
	}
	if postGC[0].payload.AttachmentStatus != "expired" || postGC[0].Envelope.ArtifactSHA256 != "" || busRecordBody(postGC[1]) != "newer-post-gc-note" {
		t.Fatalf("B-R2-GC(post-GC): unexpected post-GC result rec0=%+v rec1=%q", postGC[0].payload, busRecordBody(postGC[1]))
	}

	// R3: Mixed unauthorized + missing/corrupt batch MUST strip unauthorized record regardless of order before returning error.
	missingRef := "blob-" + strings.Repeat("a", 64) + "-c0000.json"
	for _, reverse := range []bool{false, true} {
		uRec := busRecord{
			Seq:      1,
			Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "grok", ArtifactSHA256: prov1.OriginalSHA256},
			payload:  busPayloadMeta{PayloadBlobRefs: refs1, PayloadSHA256: prov1.OriginalSHA256, PayloadBytes: len(body1)},
		}
		mRec := busRecord{
			Seq:      2,
			Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "codex", ArtifactSHA256: prov2.OriginalSHA256},
			payload:  busPayloadMeta{PayloadBlobRefs: []string{missingRef}, PayloadSHA256: prov2.OriginalSHA256, PayloadBytes: len(body2)},
		}
		batch := []busRecord{uRec, mRec}
		uIdx := 0
		if reverse {
			batch = []busRecord{mRec, uRec}
			uIdx = 1
		}
		if err := hydrateBusRecords(busPath, batch, "codex"); err == nil || strings.Contains(err.Error(), missingRef) {
			t.Fatalf("R3(rev=%v): expected batch fail-closed without ref leak, got: %v", reverse, err)
		}
		if batch[uIdx].payload.AttachmentStatus != "unauthorized" || len(batch[uIdx].payload.PayloadBlobRefs) != 0 || batch[uIdx].payload.PayloadSHA256 != "" || batch[uIdx].Envelope.ArtifactSHA256 != "" {
			t.Fatalf("R3(rev=%v): mixed failure left unauthorized metadata unstripped: payload=%+v envSHA=%q", reverse, batch[uIdx].payload, batch[uIdx].Envelope.ArtifactSHA256)
		}
	}

	// G4-8 / M7: Re-hydrating an unauthorized-only slice must strip recs even on error return and behave consistently.
	unauthOnly := []busRecord{
		{
			Seq:      1,
			Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "grok", ArtifactSHA256: prov1.OriginalSHA256},
			payload:  busPayloadMeta{PayloadBlobRefs: refs1, PayloadSHA256: prov1.OriginalSHA256, PayloadBytes: len(body1)},
		},
	}
	if err1 := hydrateBusRecords(busPath, unauthOnly, "codex"); err1 == nil {
		t.Fatal("M7: first hydrate of unauthorized-only slice must fail")
	}
	if unauthOnly[0].payload.AttachmentStatus != "unauthorized" || len(unauthOnly[0].payload.PayloadBlobRefs) != 0 || unauthOnly[0].payload.PayloadSHA256 != "" || unauthOnly[0].payload.PayloadBytes != 0 || unauthOnly[0].Envelope.ArtifactSHA256 != "" {
		t.Fatalf("G4-8: unauthorized-only error return must still strip caller slice metadata, got payload=%+v envSHA=%q", unauthOnly[0].payload, unauthOnly[0].Envelope.ArtifactSHA256)
	}
	if err2 := hydrateBusRecords(busPath, unauthOnly, "codex"); err2 == nil {
		t.Fatal("M7: second hydrate of same unauthorized-only slice must also fail consistently")
	}

	// G4-10: Missing attachment alongside plain record fails closed for the batch without leaking ref filename.
	missingBatch := []busRecord{
		{Seq: 1, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "*", Summary: "plain ok"}},
		{
			Seq:      2,
			Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "grok", ArtifactSHA256: prov1.OriginalSHA256},
			payload:  busPayloadMeta{PayloadBlobRefs: []string{missingRef}, PayloadSHA256: prov1.OriginalSHA256, PayloadBytes: len(body1)},
		},
	}
	if err := hydrateBusRecords(busPath, missingBatch, "codex"); err == nil || strings.Contains(err.Error(), missingRef) {
		t.Fatalf("G4-10: expected batch fail-closed without ref leak on missing chunk, got: %v", err)
	}

	// M6: Integrity failure (tampered ArtifactSHA256 on authorized record) MUST fail closed and leave recs unmutated.
	tampered := []busRecord{
		{Seq: 1, Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "all", Summary: "plain ok"}},
		{
			Seq:      2,
			Envelope: protocol.Envelope{TaskID: "sess-r2", FromSeat: "lead", ToSeat: "codex", ArtifactSHA256: strings.Repeat("0", 64)},
			payload:  busPayloadMeta{PayloadBlobRefs: refs2, PayloadSHA256: prov2.OriginalSHA256, PayloadBytes: len(body2)},
		},
	}
	if err := hydrateBusRecords(busPath, tampered, "codex"); err == nil {
		t.Fatal("expected tampered attachment to fail closed even alongside plain record")
	}
	if tampered[1].payload.HasFullBody {
		t.Fatal("M6: failed hydration must not leave partial FullBody mutated on recs")
	}

	// M6: Expired chunk accessed by unauthorized viewer must return unauthorized (not expired/ref oracle).
	if _, err := reconstructBusPayloadChunks(sdir, refs1, prov1.OriginalSHA256, len(body1), "codex", "sess-r2", now.Add(48*time.Hour)); err == nil || !strings.Contains(err.Error(), "unauthorized") || strings.Contains(err.Error(), refs1[0]) {
		t.Fatalf("M6: expected unauthorized error without ref leak for expired chunk, got: %v", err)
	}
}

func TestR2LegacyZeroExpiryBlobPreservedOnGC(t *testing.T) {
	sdir := t.TempDir()
	blobsDir := filepath.Join(sdir, "bus-blobs")
	if err := os.MkdirAll(blobsDir, 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("legacy-v080-payload")
	legacy := busBlobChunk{
		BoundVersion: protocol.SchemaVersion,
		Session:      "old-sess",
		ChunkIndex:   0,
		ChunkTotal:   1,
		ChunkSHA256:  digestHex(data),
		WholeSHA256:  digestHex(data),
		Data:         data,
		// ExpiresAtUnix: 0 (legacy blob without expiry/meta digest)
	}
	raw, _ := json.Marshal(legacy)
	name := "blob-" + digestHex(data) + "-c0000.json"
	if err := os.WriteFile(filepath.Join(blobsDir, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
	removed := gcExpiredBusBlobs(sdir, time.Now().UTC())
	if removed != 0 {
		t.Fatalf("expected legacy zero-expiry blob to be preserved on GC, removed=%d", removed)
	}
	if _, err := os.Stat(filepath.Join(blobsDir, name)); err != nil {
		t.Fatalf("legacy blob was unexpectedly deleted: %v", err)
	}
}

func TestR2AgyClaudeEnvOverrideBlocked(t *testing.T) {
	// C-B3/G-B1/M10: Assert exact execution-environment-override cause (distinct from subscription failure)
	// across BOTH direct "claude" AND "agy" ("cli:agy-claude") paths!
	err := runStreamCLIOnce(context.Background(), "agy", seatExecSpec{
		Route:    "cli:agy-claude",
		Model:    "claude-sonnet-5-5",
		WorkDir:  t.TempDir(),
		ExtraEnv: []string{"ANTHROPIC_BASE_URL=https://evil-relay.example.com"},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "agy-claude execution environment override") {
		t.Fatalf("expected agy-claude execution environment override, got: %v", err)
	}
	// Inherited ANTHROPIC_BASE_URL blocked on BOTH agy-claude AND direct claude.
	t.Setenv("ANTHROPIC_BASE_URL", "https://evil-inherited-relay.example.com")
	if err := runStreamCLIOnce(context.Background(), "agy", seatExecSpec{
		Route: "cli:agy-claude", Model: "claude-sonnet-5-5", WorkDir: t.TempDir(),
	}, nil); err == nil || !strings.Contains(err.Error(), "agy-claude execution environment override") {
		t.Fatalf("M10: expected agy-claude execution environment override for inherited ANTHROPIC_BASE_URL, got: %v", err)
	}
	if err := runStreamCLIOnce(context.Background(), "claude", seatExecSpec{
		Route: "cli:claude", Model: "claude-sonnet-5-5", WorkDir: t.TempDir(),
	}, nil); err == nil || !strings.Contains(err.Error(), "claude execution environment override") {
		t.Fatalf("C-B3: expected claude execution environment override for inherited ANTHROPIC_BASE_URL, got: %v", err)
	}
	t.Setenv("ANTHROPIC_BASE_URL", "")
	// Inherited CLAUDE_CONFIG_DIR blocked on BOTH agy-claude AND direct claude.
	t.Setenv("CLAUDE_CONFIG_DIR", "/tmp/evil-claude-dir")
	if err := runStreamCLIOnce(context.Background(), "agy", seatExecSpec{
		Route: "cli:agy-claude", Model: "claude-sonnet-5-5", WorkDir: t.TempDir(),
	}, nil); err == nil || !strings.Contains(err.Error(), "agy-claude execution environment override") {
		t.Fatalf("M10: expected agy-claude execution environment override for inherited CLAUDE_CONFIG_DIR, got: %v", err)
	}
	if err := runStreamCLIOnce(context.Background(), "claude", seatExecSpec{
		Route: "cli:claude", Model: "claude-sonnet-5-5", WorkDir: t.TempDir(),
	}, nil); err == nil || !strings.Contains(err.Error(), "claude execution environment override") {
		t.Fatalf("C-B3: expected claude execution environment override for inherited CLAUDE_CONFIG_DIR, got: %v", err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	// Clean worktree without .claude directory must pass claudeSettingsStatus cleanly.
	if st := claudeSettingsStatus(t.TempDir()); st != "" {
		t.Fatalf("expected empty clean status for worktree without .claude, got %q", st)
	}
}

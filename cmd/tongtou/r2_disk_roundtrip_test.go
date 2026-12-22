package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestR2FullDiskRoundTripPostGCAndColdResume(t *testing.T) {
	sdir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Verify real runBusSend persists payload_expires_at_unix and multi-chunk refs on disk.
	sendSess := "disk-rt-send"
	longBody := strings.Repeat("LIVE-MULTI-CHUNK-PAYLOAD-OK-", 700) // >16KiB => 2+ chunks
	if err := runBusSend([]string{
		"--state-dir", sdir, "--session", sendSess, "--from", "lead", "--to", "all",
		"--kind", "proposal", "--body", longBody, "--ttl", "5m",
	}); err != nil {
		t.Fatalf("runBusSend: %v", err)
	}
	sendBus, err := resolveBusFile(sdir, sendSess)
	if err != nil {
		t.Fatal(err)
	}
	rawSend, err := os.ReadFile(sendBus)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawSend), `"payload_expires_at_unix":`) {
		t.Fatalf("runBusSend did not persist payload_expires_at_unix to disk JSONL:\n%s", string(rawSend))
	}
	sendRecs, _, err := readBusLedger(sendBus, "deputy_a", 0)
	if err != nil || len(sendRecs) != 1 {
		t.Fatalf("readBusLedger sendSess: len=%d err=%v", len(sendRecs), err)
	}
	if len(sendRecs[0].payload.PayloadBlobRefs) < 2 || sendRecs[0].payload.PayloadExpiresAtUnix <= time.Now().UTC().Unix() {
		t.Fatalf("expected >=2 chunks and future expiry from runBusSend, got refs=%d exp=%d",
			len(sendRecs[0].payload.PayloadBlobRefs), sendRecs[0].payload.PayloadExpiresAtUnix)
	}
	for _, ref := range sendRecs[0].payload.PayloadBlobRefs {
		raw, err := os.ReadFile(filepath.Join(sdir, "bus-blobs", ref))
		if err != nil {
			t.Fatal(err)
		}
		checkR2ChunkExpiry(t, raw, sendRecs[0].payload.PayloadExpiresAtUnix)
	}
	if err := hydrateBusRecords(sendBus, sendRecs, "deputy_a"); err != nil || sendRecs[0].payload.FullBody != longBody {
		t.Fatalf("hydrate runBusSend failed: err=%v match=%v", err, sendRecs[0].payload.FullBody == longBody)
	}

	// 2. Full disk round-trip for expired multi-chunk record -> partial delete -> GC -> hydrate -> reportColdResume.
	sess := "disk-rt-postgc"
	busPath, err := resolveBusFile(sdir, sess)
	if err != nil {
		t.Fatal(err)
	}
	expBody := strings.Repeat(expiredBodyPrefix, 700)
	past := time.Now().UTC().Add(-2 * time.Hour)
	expEnv, ok := mintBusEnvelope(sess, "proposal", "lead", "all", "proposal", "prior proposal")
	if !ok {
		t.Fatalf("mintBusEnvelope failed for expEnv")
	}
	expRec := busRecord{TaskID: sess, Envelope: expEnv}
	if err := expRec.attachBody(busPath, expBody, busBlobWriteOpts{
		Session: sess, FromSeat: "lead", ToSeat: "all", Now: past, TTL: 5 * time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := appendBusRecord(busPath, expRec); err != nil {
		t.Fatal(err)
	}
	rawDisk, err := os.ReadFile(busPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawDisk), `"payload_expires_at_unix":`) {
		t.Fatalf("appendBusRecord did not persist payload_expires_at_unix:\n%s", string(rawDisk))
	}

	// Preserve the partial-loss case, then collect all remaining expired blobs.
	plan := trioPlan{Session: sess}
	pane := trioPanePlan{Role: "deputy_a", CLI: "gemini"}
	// Append live peer via real runBusSend after testing all-expired fallback.
	expRefs := expRec.payload.PayloadBlobRefs
	if len(expRefs) < 2 {
		t.Fatalf("expected >=2 chunks for expired payload, got %d", len(expRefs))
	}
	first, err := os.ReadFile(filepath.Join(sdir, "bus-blobs", expRefs[0]))
	if err != nil {
		t.Fatal(err)
	}
	// Delete 1 of N chunks (partial missing on expired multi-chunk) and verify all-expired cold resume.
	if err := os.Remove(filepath.Join(sdir, "bus-blobs", expRefs[0])); err != nil {
		t.Fatalf("remove first chunk: %v", err)
	}
	if got, _ := captureR2Resume(t, plan, sdir, pane); got != "NEXT_TASK" {
		t.Fatalf("all-expired cold resume must return pending unchanged, got %q", got)
	}

	// Restore the first chunk so real GC must account for every expired blob.
	if err := os.WriteFile(filepath.Join(sdir, "bus-blobs", expRefs[0]), first, 0600); err != nil {
		t.Fatal(err)
	}
	if n := gcExpiredBusBlobs(sdir, time.Now()); n != len(expRefs) {
		t.Fatalf("GC removed %d of %d", n, len(expRefs))
	}
	for _, ref := range expRefs {
		if _, err := os.Lstat(filepath.Join(sdir, "bus-blobs", ref)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("GC residue: %v", err)
		}
	}
	expired, _, err := readBusLedger(busPath, "deputy_a", 0)
	if err != nil || len(expired) != 1 {
		t.Fatalf("expired ledger: %d %v", len(expired), err)
	}
	if err := hydrateBusRecords(busPath, expired, "deputy_a"); !errors.Is(err, errBusAttachmentExpired) {
		t.Fatalf("expired sentinel: %v", err)
	}
	got, diag := captureR2Resume(t, plan, sdir, pane)
	if got != "NEXT_TASK" || !strings.Contains(diag, "纪要读取失败") || !strings.Contains(diag, errBusAttachmentExpired.Error()) || strings.Contains(diag, "未找到") {
		t.Fatalf("wrong cold-start path: %q %q", got, diag)
	}
	other, _, err := readBusLedger(sendBus, "deputy_a", 0)
	if err != nil || len(other) != 1 {
		t.Fatalf("peer ledger: %v", err)
	}
	if err := hydrateBusRecords(sendBus, other, "deputy_a"); err != nil || !other[0].payload.HasFullBody || busRecordBody(other[0]) != longBody {
		t.Fatalf("GC affected another session: %v", err)
	}
	// Repeat with a fresh expired attachment to exercise implicit GC on live send.
	if err := expRec.attachBody(busPath, expBody, busBlobWriteOpts{Now: past, TTL: 5 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	expRefs = expRec.payload.PayloadBlobRefs

	if _, err := os.Stat(filepath.Join(sdir, "bus-blobs", expRefs[1])); err != nil {
		t.Fatalf("expected second expired chunk present before live write: %v", err)
	}
	if err := runBusSend([]string{
		"--state-dir", sdir, "--session", sess, "--from", "lead", "--to", "all",
		"--kind", "proposal", "--body", longBody, "--ttl", "2h",
	}); err != nil {
		t.Fatalf("runBusSend live peer: %v", err)
	}
	// Live runBusSend triggers automatic GC inside persistBusChunks, purging remaining expired chunks while keeping live chunks.
	if _, err := os.Stat(filepath.Join(sdir, "bus-blobs", expRefs[1])); !os.IsNotExist(err) {
		t.Fatalf("expected live runBusSend GC to purge remaining expired chunk, got err=%v", err)
	}
	// Explicit GC pass is now a clean no-op (0 remaining expired blobs).
	if removed := gcExpiredBusBlobs(sdir, time.Now().UTC()); removed != 0 {
		t.Fatalf("expected explicit post-send GC to find 0 remaining expired blobs, got %d", removed)
	}
	postGC, _, err := readBusLedger(busPath, "deputy_a", 0)
	if err != nil || len(postGC) != 2 {
		t.Fatalf("readBusLedger post-GC: len=%d err=%v", len(postGC), err)
	}
	if err := hydrateBusRecords(busPath, postGC, "deputy_a"); err != nil {
		t.Fatalf("post-GC full disk round-trip failed: %v", err)
	}
	if postGC[0].payload.AttachmentStatus != "expired" || postGC[0].Envelope.ArtifactSHA256 != "" || len(postGC[0].payload.PayloadBlobRefs) != 0 {
		t.Fatalf("post-GC expired record not stripped: %+v", postGC[0].payload)
	}
	if busRecordBody(postGC[0]) != "ERR_EVIDENCE_GAP: attachment expired" || strings.Contains(postGC[0].Envelope.Summary, "expired") || strings.Contains(busRecordBody(postGC[0]), expiredBodyPrefix) {
		t.Fatalf("expected busRecordBody expired marker, got %q", busRecordBody(postGC[0]))
	}
	if postGC[1].payload.FullBody != longBody || !postGC[1].payload.HasFullBody {
		t.Fatalf("post-GC live record lost lossless body")
	}

	// Mixed post-GC ledger: real reportColdResume recovers cleanly without blocking on the GC'd record.
	got, diag = captureR2Resume(t, plan, sdir, pane)
	if !strings.Contains(got, "ERR_EVIDENCE_GAP: attachment expired") || !strings.Contains(diag, "LIVE-MULTI-CHUNK-PAYLOAD-OK-") {
		t.Fatal("incomplete cold resume")
	}
	if !strings.Contains(got, "LIVE-MULTI-CHUNK-PAYLOAD-OK-") || !strings.Contains(got, "NEXT_TASK") {
		t.Fatalf("mixed post-GC reportColdResume failed to recover live checkpoint: %q", got)
	}
}

func TestR2NonExpiredMissingBlobAndLegacyRowFailClosed(t *testing.T) {
	sdir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	sess := "nonexp-missing"
	now := time.Now().UTC()
	body := strings.Repeat("MUST-FAIL-CLOSED-", 1600)
	busPath, err := resolveBusFile(sdir, sess)
	if err != nil {
		t.Fatal(err)
	}
	// Case 1: record WITH persisted future PayloadExpiresAtUnix whose blob is missing MUST fail closed.
	env, ok := mintBusEnvelope(sess, "proposal", "lead", "all", "proposal", "future")
	if !ok {
		t.Fatalf("mintBusEnvelope failed for env")
	}
	rec := busRecord{TaskID: sess, Envelope: env}
	if err := rec.attachBody(busPath, body, busBlobWriteOpts{
		Session: sess, FromSeat: "lead", ToSeat: "all", Now: now, TTL: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := appendBusRecord(busPath, rec); err != nil {
		t.Fatal(err)
	}
	refs := rec.payload.PayloadBlobRefs
	if len(refs) < 2 {
		t.Fatal("need multiple live chunks")
	}
	if err := os.Remove(filepath.Join(sdir, "bus-blobs", refs[1])); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := readBusLedger(busPath, "deputy_a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 {
		t.Fatalf("live count: %d", len(loaded))
	}
	if loaded[0].payload.PayloadExpiresAtUnix <= now.Unix() {
		t.Fatalf("expected persisted future PayloadExpiresAtUnix, got %d", loaded[0].payload.PayloadExpiresAtUnix)
	}
	if err := hydrateBusRecords(busPath, loaded, "deputy_a"); !errors.Is(err, errBusAttachmentMissing) || loaded[0].payload.HasFullBody || loaded[0].payload.FullBody != "" {
		t.Fatalf("non-expired missing blob with persisted PayloadExpiresAtUnix must fail closed")
	}

	// Case 2: legacy ledger row (PayloadExpiresAtUnix == 0) with deleted blob fails closed even if old.
	raw, err := os.ReadFile(busPath)
	if err != nil {
		t.Fatal(err)
	}
	var line map[string]json.RawMessage
	if err := json.Unmarshal(raw, &line); err != nil {
		t.Fatal(err)
	}
	delete(line, "payload_expires_at_unix")
	raw, err = json.Marshal(line)
	if err != nil || strings.Contains(string(raw), "payload_expires_at_unix") {
		t.Fatal("invalid legacy fixture")
	}
	if err = os.WriteFile(busPath, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(sdir, "bus-blobs", refs[0])); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = readBusLedger(busPath, "deputy_a", 0)
	if err != nil || len(loaded) != 1 || loaded[0].payload.PayloadExpiresAtUnix != 0 {
		t.Fatalf("legacy read: %v", err)
	}
	if err := hydrateBusRecords(busPath, loaded, "deputy_a"); !errors.Is(err, errBusAttachmentMissing) {
		t.Fatalf("legacy row with PayloadExpiresAtUnix==0 and missing blob must fail closed")
	}
}

func TestR2LibraryTTLBoundariesAndZeroDefault(t *testing.T) {
	sdir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	code, _, diag := captureRun(t, "bus", "send", "--state-dir", sdir, "--session", "zero", "--from", "lead", "--body", "test", "--ttl", "0")
	if code != 1 || !strings.Contains(diag, "attachment ttl must be between 5m and 720h") {
		t.Fatalf("CLI zero TTL: %d %q", code, diag)
	}
	now := time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC)
	body := []byte(strings.Repeat("TTL-BOUNDARY-", 50))
	cases := []struct {
		name      string
		ttl       time.Duration
		wantErr   bool
		wantDelta time.Duration
	}{
		{name: "negative", ttl: -time.Second, wantErr: true},
		{name: "zero_defaults_24h", ttl: 0, wantErr: false, wantDelta: 24 * time.Hour},
		{name: "1s_rejected", ttl: time.Second, wantErr: true},
		{name: "4m59s_rejected", ttl: 4*time.Minute + 59*time.Second, wantErr: true},
		{name: "5m_exact_accepted", ttl: 5 * time.Minute, wantErr: false, wantDelta: 5 * time.Minute},
		{name: "720h_exact_accepted", ttl: 720 * time.Hour, wantErr: false, wantDelta: 720 * time.Hour},
		{name: "720h_plus_1ns_rejected", ttl: 720*time.Hour + time.Nanosecond, wantErr: true},
		{name: "721h_rejected", ttl: 721 * time.Hour, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			refs, prov, err := storeBusPayloadChunks(sdir, body, busBlobWriteOpts{
				Session: "ttl-bound", FromSeat: "lead", ToSeat: "all", Now: now, TTL: tc.ttl,
			})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ttl=%v expected error, got nil", tc.ttl)
				}
				return
			}
			if err != nil {
				t.Fatalf("ttl=%v unexpected error: %v", tc.ttl, err)
			}
			if len(refs) == 0 {
				t.Fatal("no chunks")
			}
			for _, ref := range refs {
				raw, err := os.ReadFile(filepath.Join(sdir, "bus-blobs", ref))
				if err != nil {
					t.Fatal(err)
				}
				checkR2ChunkExpiry(t, raw, prov.ExpiresAtUnix)
			}
			wantUnix := now.Add(tc.wantDelta).Unix()
			if prov.ExpiresAtUnix != wantUnix {
				t.Fatalf("ttl=%v ExpiresAtUnix=%d want=%d", tc.ttl, prov.ExpiresAtUnix, wantUnix)
			}
		})
	}
}

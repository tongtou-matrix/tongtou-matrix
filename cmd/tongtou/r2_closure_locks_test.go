package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const expiredBodyPrefix = "EXPIRED-MULTI-CHUNK-PAYLOAD-"

func captureR2Resume(t *testing.T, plan trioPlan, dir string, pane trioPanePlan) (string, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	defer func() { os.Stderr = old }()
	os.Stderr = f
	got := reportColdResume(plan, dir, pane, true, "NEXT_TASK")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	diag, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, expiredBodyPrefix) || strings.Contains(string(diag), expiredBodyPrefix) {
		t.Fatal("expired body in cold resume")
	}
	return got, string(diag)
}

func checkR2ChunkExpiry(t *testing.T, raw []byte, want int64) {
	t.Helper()
	var ch busBlobChunk
	if err := json.Unmarshal(raw, &ch); err != nil {
		t.Fatal(err)
	}
	if ch.ExpiresAtUnix != want {
		t.Fatalf("chunk expiry %d, provenance %d", ch.ExpiresAtUnix, want)
	}
}

func TestR2EncoderUsesProvenanceExpiry(t *testing.T) {
	body := []byte(strings.Repeat("x", minBusChunkBytes+1))
	opts := busBlobWriteOpts{Now: time.Now(), TTL: time.Hour, ChunkSize: minBusChunkBytes}
	prov, err := verifyBusBlobPayload(body, opts)
	if err != nil {
		t.Fatal(err)
	}
	prov.ExpiresAtUnix = opts.Now.Add(2 * opts.TTL).Unix()
	batch, err := encodeBusChunks(body, prov, opts)
	if err != nil || len(batch) != 2 {
		t.Fatalf("encode: %d %v", len(batch), err)
	}
	for _, ch := range batch {
		checkR2ChunkExpiry(t, ch.raw, prov.ExpiresAtUnix)
	}
}

func TestR2StatFailureNeverExpires(t *testing.T) {
	const session = "stat-failure"
	path, err := resolveBusFile(filepath.Join(t.TempDir(), "state"), session)
	if err != nil {
		t.Fatal(err)
	}
	env, ok := mintBusEnvelope(session, "proposal", "lead", "all", "proposal", "prior")
	if !ok {
		t.Fatal("envelope")
	}
	live := busRecord{TaskID: session, Envelope: env}
	stale := live
	if err := live.attachBody(path, "current", busBlobWriteOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := stale.attachBody(path, "prior", busBlobWriteOpts{Now: time.Now().Add(-48 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	live.payload.FullBody, live.payload.HasFullBody = "", false
	stale.payload.FullBody, stale.payload.HasFullBody = "", false
	bad := stale.payload.PayloadBlobRefs[0]
	// The 0700 directory check precedes Lstat. Inject only the lookup, keeping
	// a real pinned root and a regular file as the non-traversable parent.
	for _, denied := range []bool{false, true} {
		for _, batch := range [][]busRecord{{stale}, {live, stale}} {
			var cause error
			stat := busChunkStat(func(root *os.Root, ref string) (os.FileInfo, error) {
				if ref != bad {
					return root.Lstat(ref)
				}
				cause = os.ErrPermission
				if !denied {
					_, cause = root.Lstat(filepath.Join(ref, "child"))
					if runtime.GOOS == "windows" && errors.Is(cause, os.ErrNotExist) {
						// On Windows a regular-file parent may be reported as missing.
						_, cause = root.Lstat("invalid\x00name")
					}
					if cause == nil || errors.Is(cause, os.ErrNotExist) {
						t.Fatalf("expected non-missing stat error: %v", cause)
					}
				}
				return nil, cause
			})
			err := stat.hydrate(path, batch, "deputy_a")
			if cause == nil || !errors.Is(err, errEvidenceGap) || !errors.Is(err, cause) || errors.Is(err, errBusAttachmentExpired) || errors.Is(err, errBusAttachmentMissing) || !strings.Contains(err.Error(), "cannot stat attachment chunk") {
				t.Fatalf("batch=%d stat error lost: %v", len(batch), err)
			}
			for _, r := range batch {
				if r.payload.AttachmentStatus != "" || r.payload.HasFullBody {
					t.Fatal("partially committed batch")
				}
			}
		}
	}
}

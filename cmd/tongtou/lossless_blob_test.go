package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBusBlobSeatAndSessionBinding(t *testing.T) {
	dir := testStateDir(t)
	data := []byte("review document")
	for _, tc := range []struct {
		to  string
		acl []string
	}{{"lead", []string{"lead"}}, {"*", []string{"lead"}}, {"other", []string{"lead"}}} {
		opts := busBlobWriteOpts{Session: "alpha", FromSeat: "reviewer", ToSeat: tc.to, AllowedSeats: tc.acl}
		refs, prov, err := storeBusPayloadChunks(dir, data, opts)
		if err != nil {
			t.Fatal(err)
		}
		read := func(viewer, session string) error {
			_, err := reconstructBusPayloadChunks(dir, refs, prov.EffectiveSHA256(), len(data), viewer, session, time.Now())
			return err
		}
		for _, viewer := range []string{"lead", "reviewer"} {
			if err := read(viewer, "alpha"); err != nil {
				t.Fatalf("%q: %v", viewer, err)
			}
		}
		for _, viewer := range []string{"", " ", "*", "all", " ALL ", "aLl", "outsider"} {
			if err := read(viewer, "alpha"); !errors.Is(err, errEvidenceGap) {
				t.Fatalf("seat=%q err=%v", viewer, err)
			}
		}
		if err := read("lead", "beta"); !errors.Is(err, errEvidenceGap) {
			t.Fatal("cross-session replay", err)
		}
		checkBusBlobMetadataTamper(t, filepath.Join(dir, "bus-blobs", refs[0]), read)
	}
}

func checkBusBlobMetadataTamper(t *testing.T, path string, read func(string, string) error) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ch busBlobChunk
	if json.Unmarshal(raw, &ch) != nil || len(ch.MetaSHA256) != 64 {
		t.Fatal("missing metadata binding")
	}
	ch.ToSeat, ch.AllowedSeats = "*", nil
	for _, digest := range []string{ch.MetaSHA256, ch.metadataDigest()} {
		ch.MetaSHA256 = digest
		raw, err = json.Marshal(ch)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := read("outsider", "alpha"); !errors.Is(err, errEvidenceGap) {
			t.Fatal("cleared ACL accepted", err)
		}
	}
}

func TestBusBlobLedgerSessionReplay(t *testing.T) {
	dir := testStateDir(t)
	if err := runBusSend([]string{"--state-dir", dir, "--session", "alpha", "--from", "lead", "--to", "reviewer", "--body", strings.Repeat("x", 4096)}); err != nil {
		t.Fatal(err)
	}
	original, err := resolveBusFile(dir, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	replay, err := resolveBusFile(dir, "beta")
	if err != nil {
		t.Fatal(err)
	}
	wire, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{wire, bytes.ReplaceAll(wire, []byte(`"alpha"`), []byte(`"beta"`))} {
		if err := os.WriteFile(replay, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readBusRecords(replay, "reviewer", 0); !errors.Is(err, errEvidenceGap) {
			t.Fatalf("cross-session ledger replay accepted or wrong error: %v", err)
		}
	}
}

func TestBusBlobBudgetAndCleanDefaults(t *testing.T) {
	dir := testStateDir(t)
	data := bytes.Repeat([]byte("x"), maxLosslessTransportBytes)
	for _, size := range []int{-1, 1, 4095, 65537} {
		if _, _, err := storeBusPayloadChunks(dir, data, busBlobWriteOpts{ChunkSize: size}); !errors.Is(err, errEvidenceGap) {
			t.Fatalf("invalid chunk-size=%d err=%v", size, err)
		}
	}
	for _, size := range []string{"0", "1", "65537"} {
		err := runBusSend([]string{"--state-dir", dir, "--session", "alpha", "--from", "lead", "--body", "ok", "--chunk-size", size})
		if !errors.Is(err, errEvidenceGap) {
			t.Fatalf("inline CLI invalid chunk-size=%s err=%v", size, err)
		}
	}
	secret := []byte("note\r\n-----BEGIN RSA PRIVATE " + "KEY-----\r\nplaceholder\r\n-----END RSA PRIVATE KEY-----\r\n")
	if _, _, err := storeBusPayloadChunks(dir, secret, busBlobWriteOpts{}); !errors.Is(err, errEvidenceGap) {
		t.Fatal("default verifier accepted PEM", err)
	}
	if _, _, err := storeBusPayloadChunks(dir, []byte("ok"), busBlobWriteOpts{Session: strings.Repeat("x", maxBusChunkMetadata)}); !errors.Is(err, errEvidenceGap) {
		t.Fatal("oversized metadata", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bus-blobs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected writes created blob files", err)
	}
	for _, size := range []int{4096, 4097, 0, 65536} {
		refs, prov, err := storeBusPayloadChunks(dir, data, busBlobWriteOpts{ChunkSize: size, SkipCleanVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		if size == 0 {
			size = defaultBusChunkBytes
		}
		if len(refs) != (len(data)+size-1)/size || len(refs) > 64 {
			t.Fatalf("chunk-size=%d: %d refs", size, len(refs))
		}
		got, err := reconstructBusPayloadChunks(dir, refs, prov.EffectiveSHA256(), len(data), "", "", time.Now())
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("chunk-size=%d got=%d err=%v", size, len(got), err)
		}
	}
}

func TestBusBlobCollectionAndRollback(t *testing.T) {
	dir := testStateDir(t)
	path, root, err := openBusBlobsRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	now := time.Now()
	badName := "blob-" + digestHex([]byte("bad")) + "-c0000.json"
	bigName := "blob-" + digestHex([]byte("big")) + "-c0000.json"
	linkName := "blob-" + digestHex([]byte("link")) + "-c0000.json"
	for _, name := range []string{badName, bigName, ".tmp-orphan", ".tmp-fresh", "unrelated"} {
		data := []byte("{")
		if name == bigName {
			data = make([]byte, busChunkWireLimit(maxBusChunkBytes)+1)
		}
		if err := root.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stale := now.Add(-2 * busBlobTempLifetime)
	if err := os.Chtimes(filepath.Join(path, ".tmp-orphan"), stale, stale); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("unrelated", filepath.Join(path, linkName)); err != nil {
		t.Fatal(err)
	}
	if got := gcExpiredBusBlobs(dir, now); got != 3 {
		t.Fatalf("removed %d", got)
	}
	for _, name := range []string{badName, bigName, ".tmp-orphan"} {
		if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("not collected: %s", name)
		}
	}
	for _, name := range []string{".tmp-fresh", "unrelated", linkName} {
		if _, err := root.Lstat(name); err != nil {
			t.Fatal(err)
		}
	}
	first := "blob-" + digestHex([]byte("attempt")) + "-c0000.json"
	// Force the second publish to collide with an existing unrelated entry.
	if _, err := persistBusChunks(dir, now, []encodedBusChunk{{first, []byte("test")}, {"unrelated", []byte("test")}}); !errors.Is(err, errEvidenceGap) {
		t.Fatal(err)
	}
	if _, err := root.Lstat(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("first chunk not rolled back", err)
	}
	if data, err := root.ReadFile("unrelated"); err != nil || string(data) != "{" {
		t.Fatal("collision overwrote an existing file")
	}
}

func TestBusBlobConcurrentQuota(t *testing.T) {
	dir := testStateDir(t)
	path, root, err := openBusBlobsRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("space", nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Only one writer's serialized chunk fits in the remaining space.
	if err := os.Truncate(filepath.Join(path, "space"), maxBusBlobBytes-8192); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, _, err := storeBusPayloadChunks(dir, bytes.Repeat([]byte("z"), 4096), busBlobWriteOpts{})
			done <- err
		}()
	}
	successes := 0
	for range 2 {
		if err := <-done; err == nil {
			successes++
		} else if !errors.Is(err, errEvidenceGap) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("expected one writer under quota, got %d", successes)
	}
	if _, err := persistBusChunks(dir, time.Now(), make([]encodedBusChunk, maxBusBlobFiles)); !errors.Is(err, errEvidenceGap) || !strings.Contains(err.Error(), "quota") {
		t.Fatal("count quota not enforced", err)
	}
}

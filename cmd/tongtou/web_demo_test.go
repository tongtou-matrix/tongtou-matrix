package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

func TestWebDemoFourChecks(t *testing.T) {
	value, err := runWebDemo()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Checks    []demoCheck `json:"checks"`
		SHA256    string      `json:"sha256"`
		PackID    string      `json:"pack_id"`
		ElapsedMS *int64      `json:"elapsed_ms"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	sum, err := hex.DecodeString(out.SHA256)
	if err != nil || len(sum) != 32 || out.PackID != "offline-demo" || out.ElapsedMS == nil || *out.ElapsedMS < 0 {
		t.Fatalf("invalid demo metadata: %s", raw)
	}
	want := []string{"redaction:PASS", "provenance:PASS", "tamper:REJECT", "signature:PASS"}
	if len(out.Checks) != len(want) {
		t.Fatalf("checks: %+v", out.Checks)
	}
	for i, check := range out.Checks {
		if check.ID+":"+check.Result != want[i] || check.Name == "" || check.Detail == "" {
			t.Fatalf("check %d: %+v", i, check)
		}
	}
}

func TestWebTamperJSON(t *testing.T) {
	for _, tamper := range []bool{true, false} {
		value, err := runWebTamper(tamper)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"sha256", "original_sha256", "before", "after", "diagnostic"} {
			if s, ok := got[key].(string); !ok || s == "" {
				t.Fatalf("missing %s: %s", key, raw)
			}
		}
		if got["verified"] != !tamper || (got["sha256"] != got["original_sha256"]) != tamper ||
			(got["before"] != got["after"]) != tamper {
			t.Fatalf("tamper=%t: %s", tamper, raw)
		}
		if tamper && !strings.Contains(got["diagnostic"].(string), "SHA-256 mismatch") {
			t.Fatalf("missing digest diagnosis: %s", raw)
		}
	}
}

func TestWebDemoOneByteOnDisk(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, restore, err := makeDemoPack(root)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	path := filepath.Join(dir, "manifest.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := verifyDemoManifest(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if digestHex(before) != got.OriginalSHA256 || digestHex(after) != got.SHA256 {
		t.Fatal("reported hashes do not match manifest.json bytes")
	}
	if got.Before != `"object_id":"synthetic-item-1"` || got.After != `"object_id":"synthetic-item-2"` ||
		!bytes.Equal(bytes.Replace(before, []byte(got.Before), []byte(got.After), 1), after) {
		t.Fatal("expected exactly one changed digit in the reported object_id")
	}
	var manifest evidence.EvidenceManifestV2
	if err := json.Unmarshal(after, &manifest); err != nil {
		t.Fatal(err)
	}
	if err := evidence.ValidateManifestV2Semantics(manifest); err != nil {
		t.Fatalf("changed manifest should remain structurally valid: %v", err)
	}
	if _, err := evidence.VerifyPack(dir); !errors.Is(err, evidence.ErrInvalidManifest) {
		t.Fatalf("unexpected verifier result: %v", err)
	}
}

func TestWebDemoConcurrentCleanup(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	oldPath, oldSHA := evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256
	var wg sync.WaitGroup
	for i := range 9 {
		wg.Go(func() {
			var err error
			if i%3 == 0 {
				_, err = runWebDemo()
			} else {
				_, err = runWebTamper(i%3 == 1)
			}
			if err != nil {
				t.Errorf("concurrent demo %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if evidence.PinnedTrustAnchorPath != oldPath || evidence.PinnedTrustAnchorSHA256 != oldSHA {
		t.Fatal("temporary trust anchor was not restored")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("temporary pack cleanup: %v, %v", entries, err)
	}
}

func TestWebDemoBuildFailureRestoresPin(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A regular file blocks pack publication after the temporary pin is set.
	if err := os.WriteFile(filepath.Join(root, "evidence"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	oldPath, oldSHA := evidence.PinnedTrustAnchorPath, evidence.PinnedTrustAnchorSHA256
	if _, restore, err := makeDemoPack(root); err == nil {
		restore()
		t.Fatal("pack creation unexpectedly succeeded")
	}
	if !demoPinMu.TryLock() {
		t.Fatal("demo pin lock leaked after failed build")
	}
	defer demoPinMu.Unlock()
	if evidence.PinnedTrustAnchorPath != oldPath || evidence.PinnedTrustAnchorSHA256 != oldSHA {
		t.Fatal("temporary trust anchor survived failed build")
	}
}

func TestWebDemoFallsBackFromWritableTmpDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ancestor permission checks are Unix-only")
	}
	writable := filepath.Join(testStateDir(t), "public-tmp")
	if err := os.Mkdir(writable, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(writable, 0777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	home := testStateDir(t)
	t.Setenv("TMPDIR", writable)
	t.Setenv("HOME", home)
	res, err := runDemoExperiment(true)
	if err != nil {
		t.Fatalf("runDemoExperiment with sticky world-writable TMPDIR: %v", err)
	}
	if res.Verified {
		t.Fatal("expected tampered demo pack to be rejected")
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("temporary demo dir leaked in HOME: %v, %v", entries, err)
	}
}

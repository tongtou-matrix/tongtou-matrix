package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const passTestEvents = `{"Action":"run","Package":"a","Test":"T"}
{"Action":"pass","Package":"a","Test":"T"}
{"Action":"pass","Package":"a"}
`

func TestWebControlEvidenceFirstSave(t *testing.T) {
	state := testStateDir(t)
	dir := filepath.Join(state, "test-evidence")
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected absent evidence directory, got %v", err)
	}
	p := managedProcess{ID: "first", Worktree: t.TempDir(), Preset: "go_test", State: "passed", EndedAt: time.Now()}
	var out testOutput
	out.Write([]byte(passTestEvents))
	ev, err := saveTestEvidenceFromStream(state, p, testTree{}, testTree{}, &out)
	if err != nil || !ev.Passed || ev.SealedSHA16 == "" {
		t.Fatalf("first save: %+v, %v", ev, err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
		t.Fatalf("evidence directory: %v %v", info, err)
	}
	path := filepath.Join(dir, ev.ID+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := evidenceWire(ev, path)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatalf("sealed bytes differ on disk: %v", err)
	}
}

func TestWebControlEvidenceDirectory(t *testing.T) {
	state := testStateDir(t)
	dir := filepath.Join(state, "test-evidence")
	var registry managedProcessRegistry
	p := managedProcess{ID: "fixture", Worktree: t.TempDir(), Preset: "pytest", State: "passed", EndedAt: time.Now()}
	if list, err := registry.readEvidence(state, p.Worktree); err != nil || len(list) != 0 {
		t.Fatalf("missing evidence directory: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("listing created the evidence directory")
	}
	save := func() (localTestEvidence, error) {
		return saveTestEvidenceFromStream(state, p, testTree{}, testTree{}, &testOutput{})
	}
	ev, err := save()
	if err != nil {
		t.Fatal(err)
	}
	if list, err := registry.readEvidence(state, p.Worktree); err != nil || len(list) != 1 || list[0].ID != ev.ID {
		t.Fatalf("evidence round trip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.readEvidence(state, p.Worktree); err != errState {
		t.Fatalf("read inside Git: %v", err)
	}
	if _, err := save(); err != errState {
		t.Fatalf("write inside Git: %v", err)
	}
}

func TestGoTestEventEvidence(t *testing.T) {
	for _, tc := range []struct {
		extra               string
		skip, empty, cached int
		gap                 bool
	}{
		{"", 0, 0, 0, false},
		{`{"Action":"run","Package":"b","Test":"S"}
{"Action":"skip","Package":"b","Test":"S"}
{"Action":"pass","Package":"b"}`, 1, 0, 0, true},
		{`{"Action":"output","Package":"b","Output":"? b [no test files]"}
{"Action":"skip","Package":"b"}`, 0, 1, 0, true},
		{`{"Action":"run","Package":"b","Test":"S"}
{"Action":"pass","Package":"b","Test":"S"}
{"Action":"output","Package":"b","Output":"ok b (cached)"}
{"Action":"pass","Package":"b"}`, 0, 0, 1, true},
		{strings.Repeat("a", 5000) + "--- SKIP: TestX", 1, 0, 0, true},
		{`{"Action":"run","Test":"unfinished"}`, 0, 0, 0, true},
	} {
		var out testOutput
		for _, b := range []byte(passTestEvents + tc.extra) {
			out.Write([]byte{b})
		}
		c := out.stream.finish("go_test")
		if c.Run < 1 || c.Pass < 1 || c.Skip != tc.skip || c.Empty != tc.empty || c.Cached != tc.cached || c.gap() != tc.gap {
			t.Fatalf("%+v", c)
		}
	}
}

func TestGoTestFailureAndEvidenceSeal(t *testing.T) {
	var out testOutput
	out.Write([]byte(`{"Action":"run","Package":"a","Test":"T"}
{"Action":"fail","Package":"a","Test":"T"}
{"Action":"fail","Package":"a"}`))
	counts := out.stream.finish("go_test")
	if !counts.failed() || counts.Fail != 1 || counts.FailedPackages != 1 {
		t.Fatal(counts)
	}
	ev := localTestEvidence{EvidenceKind: "unit_test", VerificationStatus: "PASS", GoTest: counts}
	path := testStateDir(t) + "/event.json"
	raw, err := evidenceWire(ev, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*localTestEvidence){
		func(e *localTestEvidence) { e.HasSkips = true },
		func(e *localTestEvidence) { e.VerificationStatus = "EVIDENCE_GAP" },
		func(e *localTestEvidence) { e.EvidenceKind = "static_check" },
	} {
		changed := ev
		edit(&changed)
		wire, err := evidenceWire(changed, path)
		if err != nil {
			t.Fatal(err)
		}
		var a, b localTestEvidence
		if bytes.Equal(raw, wire) || json.Unmarshal(raw, &a) != nil || json.Unmarshal(wire, &b) != nil || a.SealedSHA16 == b.SealedSHA16 {
			t.Fatal("unbound evidence field")
		}
	}
}

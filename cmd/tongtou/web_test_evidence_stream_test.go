package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const passTestEvents = `{"Action":"run","Package":"a","Test":"T"}
{"Action":"pass","Package":"a","Test":"T"}
{"Action":"pass","Package":"a"}
`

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

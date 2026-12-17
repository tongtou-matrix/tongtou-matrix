package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudioQuotasAGYMissingBucketsStayUnknown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	path := agyCacheSnapshotPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range []string{
		`{"quota":{"gemini-5h":{"remaining_fraction":0.6},"3p-weekly":{"remaining_fraction":0.5}}}`,
		`{"quota":{"gemini-5h":{"remaining_fraction":0.6},"gemini-weekly":{},"3p-weekly":{"remaining_fraction":0.5},"3p-5h":{"remaining_fraction":null}}}`,
	} {
		if err := os.WriteFile(path, []byte(snapshot), 0600); err != nil {
			t.Fatal(err)
		}
		gemini, claude := readAGYLocalQuota()
		for _, q := range []*routeQuotaInfo{gemini, claude} {
			if q == nil {
				t.Fatal("expected available route")
			}
			if strings.Contains(q.BadgeZH+q.DetailZH, "unknown") || strings.Contains(q.BadgeEN+q.DetailEN, "未知") {
				t.Fatalf("mixed locale quota text: %+v", q)
			}
			if !strings.Contains(q.BadgeZH, "未知") || !strings.Contains(q.DetailZH, "未知") {
				t.Fatalf("missing Chinese unknown label: %+v", q)
			}
			for _, empty := range []string{"(重置)", "(resets )", "()"} {
				if strings.Contains(q.DetailZH+q.DetailEN, empty) {
					t.Fatalf("empty reset annotation: %+v", q)
				}
			}
			if !strings.Contains(q.BadgeEN, "unknown") || !strings.Contains(q.DetailEN, "unknown") {
				t.Fatalf("missing bucket shown as measured: %+v", q)
			}
		}
	}
	if err := os.WriteFile(path, []byte(`{"quota":{"gemini-5h":{"remaining_fraction":1}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	gemini, _ := readAGYLocalQuota()
	if gemini == nil || !strings.Contains(gemini.BadgeEN, "G5h 0%") {
		t.Fatalf("measured zero must remain zero: %+v", gemini)
	}
}

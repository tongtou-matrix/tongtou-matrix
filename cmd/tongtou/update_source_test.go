package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const retiredUpdateURL = "https://DL.TongtouMatrix.Com.:443/retired"
const fixtureAsset = "https://assets.example/tongtou"

func TestUpdateSourceOffline(t *testing.T) {
	pinTestUpdateTrust(t, "", "", "", "", "", "", "")
	meshHandlerTransport(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected network request to %s", r.URL)
	}))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--source", "cn"}, "国内独立更新源暂未上线，请使用默认源或国内 npm 镜像安装（原程序未改动）"},
		{[]string{"--source=CN", "--manifest-url", fixtureAsset}, "国内独立更新源暂未上线"},
		{[]string{"--manifest-url", retiredUpdateURL}, "移除"},
		{[]string{"--manifest-url", "https://dl.tongtoumatrix.com/manifest"}, "移除"},
		{[]string{"--manifest-url", "http://example.com"}, "HTTPS"},
		{[]string{"--source", "auto"}, "EG13A"},
	} {
		code, out, diag := captureRun(t, append([]string{"update", "--json"}, tc.args...)...)
		var v struct{ Reason string }
		if code == 0 || json.Unmarshal([]byte(out), &v) != nil || !strings.Contains(v.Reason, tc.want) ||
			!strings.Contains(diag, tc.want) {
			t.Fatalf("%q: code=%d out=%s diag=%s", tc.args, code, out, diag)
		}
		t.Logf("%q offline, requests=0", tc.args)
	}
}

func fixtureUpdateKeys(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pinTestUpdateTrust(t, "fixture", hex.EncodeToString(pub), "root", hex.EncodeToString(root), "", "", "")
	return priv
}

func TestUpdateGenerationRejectsRetiredURLs(t *testing.T) {
	key := fixtureUpdateKeys(t)
	for _, a := range []releaseArtifact{
		{URL: retiredUpdateURL}, {URL: fixtureAsset, CNURL: retiredUpdateURL},
		{URL: fixtureAsset, CNURL: "https://another.example/asset"}, {CNURL: fixtureAsset},
	} {
		v1 := releaseManifest{Artifacts: map[string]releaseArtifact{"test": a}}
		v2 := seal.UpdateManifestV2{Artifacts: []seal.UpdateArtifact{{URL: a.URL, CNURL: a.CNURL}}}
		if signReleaseManifest(&v1, key) == nil || seal.SignUpdateManifestV2(&v2, "fixture", key) == nil ||
			v1.SignatureHex != "" || len(v2.Signatures) != 0 {
			t.Fatalf("signed unsupported release URL: %+v", a)
		}
	}
}

// Reproduce an already signed document, including a legacy cn_url.
// The client must authenticate the original fields and never fetch that alternate.
func historicalUpdate(key ed25519.PrivateKey, url string, payload []byte) seal.UpdateManifestV2 {
	now := time.Now().UTC()
	m := seal.UpdateManifestV2{
		SchemaVer: seal.UpdateManifestSchemaV2, Version: "1.1.1", MonotonicSeq: 12, KeyID: "fixture",
		IssuedAt: now.Add(-time.Minute).Format(time.RFC3339), ExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
		Artifacts: []seal.UpdateArtifact{{
			Platform: runtime.GOOS, Arch: runtime.GOARCH, Filename: "tongtou", PackageType: "cli",
			URL: url, CNURL: retiredUpdateURL, SizeBytes: int64(len(payload)), SHA256: sha256HexBytes(payload),
		}},
	}
	sig := ed25519.Sign(key, seal.CanonicalUpdateManifestBytes(m))
	m.Signatures = []seal.UpdateSignature{{KeyID: m.KeyID, Ed25519Sig: hex.EncodeToString(sig)}}
	return m
}

func TestUpdateSingleSource(t *testing.T) {
	const official = "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download/release-manifest.json"
	for _, source := range []string{"auto", "global"} {
		t.Run(source, func(t *testing.T) {
			for _, scenario := range []string{"check", "unreachable", "manifest-redirect", "payload-redirect", "bad-primary", "bad-digest", "tampered-cn", "install"} {
				t.Run(scenario, func(t *testing.T) { exerciseSingleSource(t, source, scenario, official) })
			}
		})
	}
}

func exerciseSingleSource(t *testing.T, source, scenario, official string) {
	if runtime.GOOS == "windows" && scenario == "install" {
		t.Skip("fixture executable uses POSIX sh")
	}
	key := fixtureUpdateKeys(t)
	payload := []byte("#!/bin/sh\necho 'tongtou 1.1.1'\n")
	primary := fixtureAsset
	if scenario == "bad-primary" {
		primary = retiredUpdateURL
	}
	m := historicalUpdate(key, primary, payload)
	if scenario == "tampered-cn" {
		m.Artifacts[0].CNURL = ""
	}
	var calls []string
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.String())
		switch r.URL.String() {
		case official:
			serveFixtureManifest(w, r, scenario, m)
		case fixtureAsset:
			switch scenario {
			case "payload-redirect":
				http.Redirect(w, r, "https://assets.example/hop", 302)
			case "bad-digest":
				_, _ = w.Write(make([]byte, len(payload)))
			default:
				_, _ = w.Write(payload)
			}
		case "https://assets.example/hop":
			http.Redirect(w, r, retiredUpdateURL, 302)
		default:
			t.Fatalf("unexpected request %s", r.URL)
		}
	}))
	assertUpdateRequests(t, source, scenario, official, &calls, payload)
}

func serveFixtureManifest(w http.ResponseWriter, r *http.Request, scenario string, m seal.UpdateManifestV2) {
	switch scenario {
	case "manifest-redirect":
		http.Redirect(w, r, retiredUpdateURL, 302)
	case "unreachable":
		w.WriteHeader(503)
	default:
		_ = json.NewEncoder(w).Encode(m)
	}
}

func assertUpdateRequests(t *testing.T, source, scenario, official string, calls *[]string, payload []byte) {
	dest := filepath.Join(t.TempDir(), "tongtou")
	before := "old release"
	if err := os.WriteFile(dest, []byte(before), 0755); err != nil {
		t.Fatal(err)
	}
	args := []string{"update", "--source", source, "--json", "--target-bin", dest}
	expected := []string{official}
	if scenario == "check" || scenario == "bad-primary" {
		args = append(args, "--check")
	}
	if scenario == "install" || scenario == "bad-digest" || scenario == "payload-redirect" {
		expected = append(expected, fixtureAsset)
	}
	if scenario == "payload-redirect" {
		expected = append(expected, "https://assets.example/hop")
	}
	code, out, diag := captureRun(t, args...)
	t.Logf("requests=%q", *calls)
	if !slices.Equal(*calls, expected) {
		t.Fatalf("expected requests %q, diag=%q", expected, diag)
	}
	if scenario == "install" || scenario == "check" {
		if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, "1.1.1") {
			t.Fatalf("code=%d out=%q diag=%q", code, out, diag)
		}
	} else if code == 0 {
		t.Fatal("unexpected success")
	}
	if scenario == "install" {
		before = string(payload)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != before {
		t.Fatalf("unexpected target contents, err=%v", err)
	}
}

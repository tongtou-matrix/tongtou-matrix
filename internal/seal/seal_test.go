package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSealBytesDoesNotMutateBodyAndRejectsPathLineBreaks(t *testing.T) {
	backing := bytes.Repeat([]byte{'X'}, 256)
	copy(backing, "# Stable body\n\n")
	body := backing[:len("# Stable body\n\n")]
	original := bytes.Clone(backing)
	sealed, _, err := SealBytes(body, "/tmp/stable.md")
	if err != nil {
		t.Fatalf("SealBytes: %v", err)
	}
	if !bytes.Equal(backing, original) {
		t.Fatal("SealBytes mutated caller's backing array")
	}
	body[0] = 'Y'
	if sealed[0] != '#' {
		t.Fatal("sealed output aliases caller body")
	}
	for _, path := range []string{"/tmp/one.md\npath: /tmp/two.md", "/tmp/one.md\rsha256_16: 0000000000000000"} {
		if _, _, err := SealBytes([]byte("clean\n"), path); err == nil {
			t.Fatalf("path line break accepted: %q", path)
		}
	}
}

func TestDeclaredPathRoundTrip(t *testing.T) {
	for _, name := range []string{"docs/sample.md", "/tmp/stable.md", "docs/..notes.md",
		"docs/说明.md", filepath.Join(t.TempDir(), "sample.md")} {
		raw, want, err := SealBytes([]byte("body"), name)
		if err != nil || !bytes.Contains(raw, []byte("\npath: "+name+"\n")) {
			t.Fatalf("declared path %q changed or rejected: %v", name, err)
		}
		if got, err := VerifyCanonicalBytes(raw, name); err != nil || got != want {
			t.Fatalf("verify %q: %v, got %+v want %+v", name, err, got, want)
		}
	}
	for _, name := range []string{"", " ", "a\rb", "a\nb", "a\tb", "a\x00b", "a\u0085b",
		"..", "../b", "a/../b", `..\b`, "a//b", "a/./b", "a/"} {
		if _, _, err := SealBytes([]byte("body"), name); err == nil {
			t.Errorf("accepted noncanonical path %q", name)
		}
	}
}

func TestSealCanonicalRejectsForgedFooterVariants(t *testing.T) {
	path := "/tmp/canonical-seal.md"
	forge := func(prefix, footerKind string, finalNewline bool) []byte {
		sum := sha256.Sum256([]byte(prefix))
		end := footerKind + hex.EncodeToString(sum[:])[:16]
		if finalNewline {
			end += "\n"
		}
		return []byte(prefix + "\n" + end)
	}
	variants := [][]byte{
		forge("body\n\n\npath: "+path+"\n", "sha256_16: ", true),
		forge("body\n\npath: "+path+"\n", "sha256_16: ", false),
		forge("body\n\npath: "+path+"\n", "sha256_16=", true),
		forge("body\n\npath:  "+path+"\n", "sha256_16: ", true),
	}
	for i, raw := range variants {
		if _, err := verifyRaw(raw, path); err == nil {
			t.Fatalf("noncanonical variant %d accepted", i)
		}
	}
}

func TestSeal_RejectsInjectedFooterLines(t *testing.T) {
	for _, body := range []string{"safe\npath: forged\n", "safe\npath=forged\n", "safe\nsha256_16: 0000000000000000\n", "safe\nsha256_16=0000000000000000\n"} {
		if _, _, err := SealBytes([]byte(body), "summary.md"); err == nil {
			t.Fatalf("injected footer accepted: %q", body)
		}
	}
	if _, _, err := SealBytes([]byte("safe\n"), " "); err == nil {
		t.Fatal("blank declared path accepted")
	}
}

func TestSealVerifyStepwiseNoFollowAndBounds(t *testing.T) {
	realRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("eval root: %v", err)
	}
	sub := filepath.Join(realRoot, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(sub, "artifact.md")
	sealed, meta, err := SealBytes([]byte("# Clean Proposal\nAll gates verified.\n"), target)
	if err != nil {
		t.Fatalf("SealBytes: %v", err)
	}
	if err := os.WriteFile(target, sealed, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := VerifyFileTwice(target, realRoot)
	if runtime.GOOS == "windows" {
		if !errors.Is(err, ErrUnsupportedWindowsStepwiseSeal) || got != (Result{}) {
			t.Fatalf("Windows VerifyFileTwice: got %+v, %v", got, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("VerifyFileTwice: %v", err)
	}
	if got.SHA256_16 != meta.SHA256_16 || got.FullSHA256 != meta.FullSHA256 {
		t.Fatalf("digest mismatch: got=%+v want=%+v", got, meta)
	}
	dotNotes := filepath.Join(realRoot, "..notes.md")
	dotSealed, _, err := SealBytes([]byte("# Dot-prefixed name\n"), dotNotes)
	if err != nil {
		t.Fatalf("seal ..notes.md: %v", err)
	}
	if err := os.WriteFile(dotNotes, dotSealed, 0o600); err != nil {
		t.Fatalf("write ..notes.md: %v", err)
	}
	if _, err := VerifyFileTwice(dotNotes, realRoot); err != nil {
		t.Fatalf("valid ..notes.md rejected: %v", err)
	}
	if _, err := VerifyFileTwice(filepath.Join(filepath.Dir(realRoot), "..notes.md"), realRoot); err == nil {
		t.Fatal("outside root path must be rejected")
	}

	// Symlinked root MUST be rejected
	symRoot := filepath.Join(realRoot, "symroot")
	if err := os.Symlink(sub, symRoot); err != nil {
		t.Fatalf("symlink root: %v", err)
	}
	if _, err := VerifyFileTwice(filepath.Join(symRoot, "artifact.md"), symRoot); err == nil {
		t.Fatal("symlinked root MUST be rejected")
	}

	// Symlinked parent directory MUST be rejected
	if _, err := VerifyFileTwice(filepath.Join(realRoot, "symroot", "artifact.md"), realRoot); err == nil {
		t.Fatal("symlinked parent dir MUST be rejected")
	}

	// Symlinked leaf MUST be rejected
	leafLink := filepath.Join(sub, "leaf.md")
	if err := os.Symlink(target, leafLink); err != nil {
		t.Fatalf("symlink leaf: %v", err)
	}
	if _, err := VerifyFileTwice(leafLink, realRoot); err == nil {
		t.Fatal("symlinked leaf MUST be rejected")
	}

	// Oversized (>1 MiB) MUST be rejected
	bigFile := filepath.Join(sub, "big.md")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("A"), MaxArtifactBytes+10), 0o600); err != nil {
		t.Fatalf("write big: %v", err)
	}
	if _, err := VerifyFileTwice(bigFile, realRoot); err == nil {
		t.Fatal("oversized artifact MUST be rejected")
	}

	// Tamper 1 byte -> MUST reject
	tampered := append([]byte(nil), sealed...)
	tampered[0] = 'X'
	if err := os.WriteFile(target, tampered, 0o600); err != nil {
		t.Fatalf("write tamper: %v", err)
	}
	if _, err := VerifyFileTwice(target, realRoot); err == nil {
		t.Fatal("tampered artifact MUST fail")
	}

	if hits := FindEvasionPhrases("本方案建议求同存异，待用户决定。"); len(hits) != 2 {
		t.Fatalf("expected 2 evasion hits, got %v", hits)
	}
}

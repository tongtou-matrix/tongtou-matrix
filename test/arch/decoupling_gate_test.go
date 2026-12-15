package arch_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPublic12PackageAllowlistAndDecoupling verifies on EVERY build that:
//  1. Only the Founder-approved 12 Wave-1 Fair Source packages (+ cmd/tongtou & test/arch) exist in the public repo;
//  2. None of the 12 core library packages reverse-import cmd/tongtou or web, preserving clean plug-and-play decoupling
//     for future Wave-2/Wave-3 package additions.
func TestPublic12PackageAllowlistAndDecoupling(t *testing.T) {
	root := repositoryRoot(t)
	const modPrefix = "github.com/tongtou-matrix/tongtou-matrix/"

	// Exact 12 approved public packages + entrypoint/arch test directories
	approvedPkgDirs := map[string]bool{
		"pkg/protocol":        true, // #1 Protocol & contracts
		"internal/seal":       true, // #2 Caliber-A sha256_16 & evasion lint
		"internal/redact":     true, // #3 Secret & host-path redaction
		"internal/provenance": true, // #4 Cross-vendor anti-self-review
		"internal/evidence":   true, // #5 Ed25519 V2 offline evidence packs
		"internal/brand":      true, // #6 Brand & private config dir resolution
		"internal/adapter":    true, // #10 CLI & API model adapters
		"internal/observe":    true, // #16 SHA-256 hash-chained audit ledger
		"internal/transcript": true, // #17 0600 AEAD encrypted transcripts
		"internal/i18n":       true, // #19 Internationalization
		"locales":             true, // #19 Embedded locale catalogs
		"web":                 true, // #20 Visual cockpit static assets
		"internal/ipc":        true, // #22 Read-only stdio MCP server
		"cmd/tongtou":         true, // Unified CLI + Web + Trio entrypoint
		"test/arch":           true, // Architecture hygiene & decoupling gates
	}

	// Pure foundation leaf packages must have ZERO internal sibling imports so they stay 100% pluggable.
	pureLeafPkgs := map[string]bool{
		"pkg/protocol":    true,
		"internal/brand":  true,
		"internal/redact": true,
		"internal/seal":   true,
		"locales":         true,
		"web":             true,
	}

	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		relFile, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		pkgDir := filepath.ToSlash(filepath.Dir(relFile))
		if !approvedPkgDirs[pkgDir] {
			t.Errorf("unapproved Go package directory %q outside the 12 approved public packages (%s)", pkgDir, relFile)
			return nil
		}
		astFile, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("parse imports in %s: %v", relFile, err)
			return nil
		}
		for _, imp := range astFile.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(impPath, modPrefix) {
				continue
			}
			target := strings.TrimPrefix(impPath, modPrefix)
			if !approvedPkgDirs[target] {
				t.Errorf("%s imports unapproved package %q", relFile, target)
			}
			// Core 12 library packages must NEVER reverse-import the cmd/tongtou shell or web assets
			if pkgDir != "cmd/tongtou" && pkgDir != "test/arch" {
				if target == "cmd/tongtou" || target == "web" {
					t.Errorf("library decoupling violation: %s reverse-imports %s", pkgDir, target)
				}
			}
			// Pure leaf packages may only depend on the Layer-0 contract (pkg/protocol), never on sibling internal/* packages
			if pureLeafPkgs[pkgDir] && target != pkgDir && target != "pkg/protocol" && !strings.HasSuffix(relFile, "_test.go") {
				t.Errorf("leaf package coupling violation: %s imports %s", pkgDir, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

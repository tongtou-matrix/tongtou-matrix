package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// T-M3-01..06a/b & M0-M5b 7-state matrix tests (Plan V3.6 §2.3 & §2.5).
func TestM0ToM5bAndM3UnifiedTable(t *testing.T) {
	// T-M3-05 / M0: all fixed probes Absent -> M0 safe first install + import entry.
	t.Run("M0_all_probes_absent", func(t *testing.T) {
		leaf := filepath.Join(realTempDir(t), "fresh-leaf")
		dec := ResolveStateRoot(RootDetectInput{
			LeafDir:            leaf,
			LegacyDefaultDir:   filepath.Join(realTempDir(t), "nonexistent-legacy"),
			LegacyAncestorSafe: true,
		})
		if dec.Compat != CompatM0 || dec.TableRow != "e" || !dec.AllowM0Init || !dec.ShowImportEntry || dec.Halted {
			t.Fatalf("unexpected M0 decision: %+v", dec)
		}
	})

	// T-M3-02 / M3: explicit --state-dir safe -> in-place continue; unsafe -> Halted.
	t.Run("M3_explicit_state_dir", func(t *testing.T) {
		okDec := ResolveStateRoot(RootDetectInput{ExplicitStateDir: "/safe/dir", ExplicitDirSafe: true})
		if okDec.Compat != CompatM3 || okDec.TableRow != "a" || okDec.Halted {
			t.Fatalf("expected M3 safe continue, got %+v", okDec)
		}
		badDec := ResolveStateRoot(RootDetectInput{ExplicitStateDir: "/unsafe/dir", ExplicitDirSafe: false})
		if badDec.Compat != CompatM3 || !badDec.Halted {
			t.Fatalf("expected M3 unsafe Halted, got %+v", badDec)
		}
	})

	// T-M3-04: any probe Present or Unknown -> non-M0 (confirm in interactive, Halted in non-interactive).
	t.Run("T-M3-04_probe_present_or_unknown", func(t *testing.T) {
		decUnknown := ResolveStateRoot(RootDetectInput{
			LeafDir: filepath.Join(realTempDir(t), "empty-leaf"),
			ProbeOverride: func(id string) (ProbeResult, bool) {
				if id == "P1" {
					return ProbeUnknown, true
				}
				return ProbeAbsent, true
			},
			Interactive: false,
		})
		if decUnknown.TableRow != "d" || decUnknown.AllowM0Init || !decUnknown.Halted {
			t.Fatalf("unknown probe in non-interactive must Halt and not M0, got %+v", decUnknown)
		}
		decInter := ResolveStateRoot(RootDetectInput{
			LeafDir: filepath.Join(realTempDir(t), "empty-leaf"),
			ProbeOverride: func(id string) (ProbeResult, bool) {
				if id == "P2" {
					return ProbePresent, true
				}
				return ProbeAbsent, true
			},
			Interactive: true,
		})
		if decInter.TableRow != "c" || decInter.AllowM0Init || !decInter.AllowFirstRunConfirm {
			t.Fatalf("present probe in interactive must ask confirm and not M0, got %+v", decInter)
		}
	})

	// M1 (safe legacy) & M2 (unsafe legacy) & M5a (multi-root).
	t.Run("M1_M2_M5a", func(t *testing.T) {
		leg := filepath.Join(realTempDir(t), "legacy")
		_ = os.MkdirAll(leg, 0o700)
		m1 := ResolveStateRoot(RootDetectInput{LegacyDefaultDir: leg, LegacyAncestorSafe: true, Interactive: true})
		if m1.Compat != CompatM1 {
			t.Fatalf("expected M1, got %+v", m1)
		}
		m2 := ResolveStateRoot(RootDetectInput{LegacyDefaultDir: leg, LegacyAncestorSafe: false, Interactive: true})
		if m2.Compat != CompatM2 || !m2.Halted {
			t.Fatalf("expected M2 Halted, got %+v", m2)
		}
		m5a := ResolveStateRoot(RootDetectInput{MultiRootCandidates: []string{"/a", "/b"}})
		if m5a.Compat != CompatM5a || !m5a.Halted {
			t.Fatalf("expected M5a Halted, got %+v", m5a)
		}
	})

	// M4 (committed new leaf).
	t.Run("M4_committed_leaf", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		m4 := ResolveStateRoot(RootDetectInput{LeafDir: leaf, VRK: vrk})
		if m4.Compat != CompatM4 || m4.TableRow != "b" || m4.Halted {
			t.Fatalf("expected M4 clean, got %+v", m4)
		}
	})

	// T-M3-06a & T-M3-06b (C-04-A): Exclusive priority over §2.5 rows c/d & §6.4 item 3!
	t.Run("T-M3-06a_verifiable_row2_grants_reinit", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(leafStateDirPath(leaf)) // V=true, S=false, C=true -> Row 2!
		dec := ResolveStateRoot(RootDetectInput{
			LeafDir: leaf, VRK: vrk, Interactive: true,
			LegacyDefaultDir: src, LegacyAncestorSafe: true,
		})
		if dec.TableRow != "§2.4a-row-2" || !dec.Halted || !dec.AllowReinit || dec.AllowFirstRunConfirm {
			t.Fatalf("T-M3-06a failed: got %+v", dec)
		}
	})

	t.Run("T-M3-06b_dual_active_journals_row5_no_reinit_no_firstrun", func(t *testing.T) {
		leaf, src, vrk := setupMigrationFixture(t)
		if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(leafStateDirPath(leaf))
		// Add a second valid MAC-authenticated active journal -> V=false -> Row 5!
		id2, _ := newTxnID()
		_ = appendJournalRecordDurable(activeJournalPath(leaf, id2), vrk, MigrateJournalRecord{
			TxnID: id2, Seq: 1, Step: StepBegin, Gen: 1,
		})
		dec := ResolveStateRoot(RootDetectInput{
			LeafDir: leaf, VRK: vrk, Interactive: true,
			LegacyDefaultDir: src, LegacyAncestorSafe: true,
		})
		if dec.TableRow != "§2.4a-row-5" || !dec.Halted || dec.AllowReinit || dec.AllowFirstRunConfirm {
			t.Fatalf("T-M3-06b failed: dual active journals must hit Row 5 with AllowReinit=false, got %+v", dec)
		}
	})
}

// T-R-07, T-R-08 & C-01 composite: Synthetic external write in <leaf>/state ->
// version_back; composite with WAL gen rollback -> Halted + union prohibitions;
// high schema -> read-only version_back.
func TestTR07_TR08_VersionBackAndCompositeHalted(t *testing.T) {
	leaf, src, vrk := setupMigrationFixture(t)
	if _, err := RunMigrationTxn(leaf, src, vrk, "", nil); err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(leafStateDirPath(leaf), stateMetaFilename)

	// T-R-07: Synthetic external write (foreign writer version, WAL MAC & gen intact) -> version_back.
	extMeta := StateLeafMeta{
		SchemaVersion: currentStateSchemaVer,
		WriterVersion: "external-writer",
		StateVersion:  1,
		WALGen:        1,
		WALMAC:        computeLeafWALMAC(vrk, 1),
	}
	raw, _ := json.Marshal(extMeta)
	_ = os.WriteFile(metaPath, raw, 0o600)
	st := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false)
	if st.PrimaryState != "version_back" || !slices.Contains(st.Prohibitions, "NO_AUTO_WRITE") {
		t.Fatalf("T-R-07 expected version_back with NO_AUTO_WRITE, got %+v", st)
	}

	// C-01 composite: external write + WAL gen rollback -> Halted title + union prohibitions!
	compMeta := StateLeafMeta{
		SchemaVersion: currentStateSchemaVer,
		WriterVersion: "external-writer",
		StateVersion:  1,
		WALGen:        1,
		WALMAC:        computeLeafWALMAC(vrk, 1),
	}
	raw2, _ := json.Marshal(compMeta)
	_ = os.WriteFile(metaPath, raw2, 0o600)
	stComp := CheckSplitBrainAndVersionBack(leaf, vrk, 2, 5, false)
	if stComp.PrimaryState != "Halted" ||
		!slices.Contains(stComp.Prohibitions, "NO_WRITE") ||
		!slices.Contains(stComp.Prohibitions, "NO_AUTO_WRITE") {
		t.Fatalf("C-01 composite expected Halted + union prohibitions, got %+v", stComp)
	}

	// T-R-08: Higher schema version -> read-only version_back.
	hiMeta := StateLeafMeta{
		SchemaVersion: currentStateSchemaVer + 1,
		WriterVersion: "v1.2.0",
		StateVersion:  2,
		WALGen:        1,
		WALMAC:        computeLeafWALMAC(vrk, 1),
	}
	raw3, _ := json.Marshal(hiMeta)
	_ = os.WriteFile(metaPath, raw3, 0o600)
	stHi := CheckSplitBrainAndVersionBack(leaf, vrk, 1, 1, false)
	if stHi.PrimaryState != "version_back" || !stHi.ReadOnly {
		t.Fatalf("T-R-08 expected read-only version_back, got %+v", stHi)
	}
	_ = time.Now()
}

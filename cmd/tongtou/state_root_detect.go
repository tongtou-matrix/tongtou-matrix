package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

// CompatState represents the M0-M5b 7-state compatibility matrix (Plan V3.6 §2.3).
type CompatState string

const (
	CompatM0  CompatState = "M0"
	CompatM1  CompatState = "M1"
	CompatM2  CompatState = "M2"
	CompatM3  CompatState = "M3"
	CompatM4  CompatState = "M4"
	CompatM5a CompatState = "M5a"
	CompatM5b CompatState = "M5b"
)

// ProbeResult is the tri-state result for closed fixed probes P1-P3 (§2.5).
type ProbeResult string

const (
	ProbeAbsent  ProbeResult = "absent"
	ProbePresent ProbeResult = "present"
	ProbeUnknown ProbeResult = "unknown"
)

// RootDetectInput encapsulates all observable inputs for §2.3 & §2.5 state root
// classification (zero hidden config/env/registry memory).
type RootDetectInput struct {
	ExplicitStateDir    string
	ExplicitDirSafe     bool
	LeafDir             string
	LegacyDefaultDir    string
	LegacyAncestorSafe  bool
	VRK                 []byte
	Interactive         bool
	MultiRootCandidates []string
	ProbeOverride       func(probeID string) (ProbeResult, bool)
}

// RootDetectDecision is the deterministic output of §2.5 & §2.3 resolution.
type RootDetectDecision struct {
	Compat               CompatState
	TableRow             string // "a".."e" or "§2.4a-row-N"
	Halted               bool
	AllowM0Init          bool
	AllowFirstRunConfirm bool // §6.4 item 3 (strictly false when §2.4a intercepts!)
	AllowReinit          bool // §6.4 item 4 (strictly true ONLY on §2.4a Row 2!)
	MigrationAssessment  *RecoveryAssessment
	ShowImportEntry      bool
	Diagnostic           string
}

func evalFixedProbe(path string, checkSafe bool, isSafe bool) ProbeResult {
	if path == "" {
		return ProbeAbsent
	}
	_, err := os.Lstat(path)
	if err == nil {
		return ProbePresent
	}
	if checkSafe && !isSafe {
		return ProbeUnknown
	}
	if os.IsNotExist(err) {
		return ProbeAbsent
	}
	return ProbeUnknown
}

func evalLeafOtherContentProbe(leafDir string) ProbeResult {
	if leafDir == "" {
		return ProbeAbsent
	}
	entries, err := os.ReadDir(leafDir)
	if err != nil {
		if os.IsNotExist(err) {
			return ProbeAbsent
		}
		return ProbeUnknown
	}
	for _, e := range entries {
		name := e.Name()
		if name == "migrate" || name == "state" {
			continue
		}
		return ProbePresent
	}
	return ProbeAbsent
}

// ResolveStateRoot implements Plan V3.6 §2.5 exact parse order & unified M0/M3
// table (a..e) with §2.4a step-3 exclusive priority (C-04-A).
func ResolveStateRoot(in RootDetectInput) RootDetectDecision {
	// Multi-root conflict -> M5a Halted (§2.3).
	if len(in.MultiRootCandidates) >= 2 {
		return RootDetectDecision{
			Compat:     CompatM5a,
			Halted:     true,
			Diagnostic: "检测到多个候选状态库，已暂停，禁止自动择一。",
		}
	}

	// Step 1 (row a): explicit --state-dir only from current invocation.
	if in.ExplicitStateDir != "" {
		if !in.ExplicitDirSafe {
			return RootDetectDecision{
				Compat:     CompatM3,
				TableRow:   "a",
				Halted:     true,
				Diagnostic: "检测到状态目录祖先不安全，已暂停。可用 --state-dir <安全目录> 显式指定。",
			}
		}
		return RootDetectDecision{
			Compat:     CompatM3,
			TableRow:   "a",
			Diagnostic: "已原地安全绑定续用显式 --state-dir。",
		}
	}

	// Step 2 (row b): new-side <leaf>/state exists -> M4.
	if in.LeafDir != "" {
		if info, err := os.Lstat(leafStateDirPath(in.LeafDir)); err == nil && info.IsDir() {
			assess := ClassifyMigrationRecovery(in.LeafDir, in.VRK)
			if assess.Row == RecoveryRow3Committed {
				return RootDetectDecision{
					Compat:              CompatM4,
					TableRow:            "b",
					MigrationAssessment: &assess,
					Diagnostic:          "新侧 ProgramData 隔离叶核验通过。",
				}
			}
			// Check if leaf state has valid anchor even without active journal (post-clean M4)
			if len(in.VRK) == vaultKeyBytes {
				if _, aErr := readAndVerifyAnchor(in.LeafDir, in.VRK); aErr == nil && assess.Verifiable {
					return RootDetectDecision{
						Compat:              CompatM4,
						TableRow:            "b",
						MigrationAssessment: &assess,
						Diagnostic:          "新侧隔离叶权威锚核验通过。",
					}
				}
			}
			return RootDetectDecision{
				Compat:              CompatM4,
				TableRow:            "b",
				Halted:              true,
				MigrationAssessment: &assess,
				Diagnostic:          "新侧状态目录核验未通过，已暂停（Halted）。",
			}
		}
	}

	// Step 3 (C-04-A exclusive priority): ANY active txn-*.journal or archive-*.journal
	// under <leaf>/migrate/ preempts fixed probes P1-P3 and §2.5 rows c/d/e!
	if in.LeafDir != "" {
		active, archives, lErr := listMigrateJournals(in.LeafDir)
		if lErr != nil || len(active) > 0 || len(archives) > 0 {
			assess := ClassifyMigrationRecovery(in.LeafDir, in.VRK)
			switch assess.Row {
			case RecoveryRow2ReinitHalted:
				// Strictly ONLY V=true && S=false && C=true grants --reinit (T-M3-06a).
				return RootDetectDecision{
					Compat:               CompatM5b,
					TableRow:             "§2.4a-row-2",
					Halted:               true,
					AllowFirstRunConfirm: false,
					AllowReinit:          true,
					MigrationAssessment:  &assess,
					Diagnostic:           "迁移日志已提交但新侧状态缺失，已暂停（Halted）；仅允许确认执行 tongtou state migrate --reinit。",
				}
			case RecoveryRow5Unverifiable:
				// Unverifiable (including >=2 active journals!) -> Row 5 Halted, NO --reinit, NO first-run confirm (T-M3-06b).
				return RootDetectDecision{
					Compat:               CompatM5b,
					TableRow:             "§2.4a-row-5",
					Halted:               true,
					AllowFirstRunConfirm: false,
					AllowReinit:          false,
					MigrationAssessment:  &assess,
					Diagnostic:           "迁移日志或 Vault 不可验（含双活跃日志/损坏），已暂停（Halted），禁止首启确认与自动重迁。",
				}
			default:
				return RootDetectDecision{
					Compat:               CompatM5b,
					TableRow:             fmt.Sprintf("§2.4a-row-%d", assess.Row),
					Halted:               assess.Row != RecoveryRow1Rollback,
					AllowFirstRunConfirm: false,
					AllowReinit:          false,
					MigrationAssessment:  &assess,
					Diagnostic:           "检测到未完成迁移，按 §2.4a 恢复表处理。",
				}
			}
		}
	}

	// Step 4: closed fixed probes P1, P2, P3 (only when Step 3 had no migration journals).
	probe := func(id string, def func() ProbeResult) ProbeResult {
		if in.ProbeOverride != nil {
			if r, ok := in.ProbeOverride(id); ok {
				return r
			}
		}
		return def()
	}
	p1 := probe("P1", func() ProbeResult {
		return evalFixedProbe(in.LegacyDefaultDir, true, in.LegacyAncestorSafe)
	})
	p2 := probe("P2", func() ProbeResult {
		if in.LegacyDefaultDir == "" {
			return ProbeAbsent
		}
		return evalFixedProbe(filepath.Join(in.LegacyDefaultDir, migrateTombstoneFilename), true, in.LegacyAncestorSafe)
	})
	p3 := probe("P3", func() ProbeResult {
		return evalLeafOtherContentProbe(in.LeafDir)
	})

	// Check legacy default M1/M2 direct states when P1 present.
	if p1 == ProbePresent && in.LegacyDefaultDir != "" {
		if in.LegacyAncestorSafe {
			return RootDetectDecision{
				Compat:               CompatM1,
				TableRow:             "c",
				Halted:               !in.Interactive,
				AllowFirstRunConfirm: in.Interactive,
				Diagnostic:           "检测到旧默认安全状态库（M1），可原地安全绑定续用或交互确认。",
			}
		}
		return RootDetectDecision{
			Compat:               CompatM2,
			TableRow:             "c",
			Halted:               true,
			AllowFirstRunConfirm: in.Interactive,
			Diagnostic:           "检测到旧默认状态库但祖先不安全（M2），已暂停，请经 F1 迁移向导迁移至隔离叶。",
		}
	}

	if p1 == ProbePresent || p2 == ProbePresent || p3 == ProbePresent {
		return RootDetectDecision{
			Compat:               CompatM2,
			TableRow:             "c",
			Halted:               !in.Interactive,
			AllowFirstRunConfirm: in.Interactive,
			Diagnostic:           "检测到可能存在旧数据，未自动初始化。若之前用 --state-dir 指定过目录，请以相同参数启动；或运行迁移向导导入；确认全新使用请显式确认新建。",
		}
	}
	if p1 == ProbeUnknown || p2 == ProbeUnknown || p3 == ProbeUnknown {
		return RootDetectDecision{
			Compat:               CompatM2,
			TableRow:             "d",
			Halted:               !in.Interactive,
			AllowFirstRunConfirm: in.Interactive,
			Diagnostic:           "检测到可能存在旧数据（探针结果未知），未自动初始化。",
		}
	}

	// Row e: all fixed probes strictly Absent -> M0 safe first install + permanent import entry.
	return RootDetectDecision{
		Compat:          CompatM0,
		TableRow:        "e",
		AllowM0Init:     true,
		ShowImportEntry: true,
		Diagnostic:      "固定探针全部确定无，进入 M0 安全首装（首页常驻「导入已有状态目录」入口）。",
	}
}

func runStateCmd(args []string) int {
	if err := RejectInsecurePassphraseFlags(args); err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state: %v\n", err)
		return 1
	}
	if len(args) == 0 || (args[0] != "migrate" && args[0] != "status") {
		fmt.Fprintln(os.Stderr, "usage: tongtou state <migrate|status> [--src DIR] [--leaf DIR] [--passphrase-fd N] [--abort|--reinit] --confirm")
		return 1
	}
	if args[0] == "status" {
		fs := flag.NewFlagSet("state status", flag.ContinueOnError)
		fs.SetOutput(os.Stderr)
		stateDir := fs.String("state-dir", "", "explicit state directory")
		leaf := fs.String("leaf", "", "protected state leaf directory")
		if err := fs.Parse(args[1:]); err != nil {
			return 1
		}
		targetLeaf := *leaf
		if targetLeaf == "" {
			targetLeaf, _ = brand.DefaultStateLeaf("")
		}
		dec := ResolveStateRoot(RootDetectInput{
			ExplicitStateDir: *stateDir,
			ExplicitDirSafe:  *stateDir != "",
			LeafDir:          targetLeaf,
		})
		fmt.Fprintf(os.Stdout, "compat=%s row=%s halted=%t reinit=%t diag=%s\n",
			dec.Compat, dec.TableRow, dec.Halted, dec.AllowReinit, dec.Diagnostic)
		return 0
	}

	fs := flag.NewFlagSet("state migrate", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	src := fs.String("src", "", "source state directory to migrate")
	leaf := fs.String("leaf", "", "target protected state leaf directory")
	passFD := fs.Int("passphrase-fd", -1, "inherited file descriptor carrying passphrase")
	doAbort := fs.Bool("abort", false, "abort incomplete migration (clean staging only)")
	doReinit := fs.Bool("reinit", false, "re-initiate migration from §2.4a Row 2")
	confirm := fs.Bool("confirm", false, "explicit user confirmation required before writes")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	targetLeaf := *leaf
	if targetLeaf == "" {
		var err error
		targetLeaf, err = brand.DefaultStateLeaf("")
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
			return 1
		}
	}
	var vrk []byte
	if *passFD >= 0 {
		pass, err := ReadPassphraseFromFD(*passFD)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
			return 1
		}
		if vaultHeaderExists(targetLeaf) {
			vrk, err = UnlockVault(targetLeaf, pass, nil)
		} else if !*doAbort {
			vrk, err = InitVaultWithState(targetLeaf, pass, 0, nil)
		}
		if err != nil && !*doAbort {
			fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
			return 1
		}
		defer zeroBytes(vrk)
	}
	if *doAbort {
		if err := AbortMigration(targetLeaf, vrk, *confirm); err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate --abort: %v\n", err)
			return 1
		}
		fmt.Fprintln(os.Stdout, "migration aborted cleanly")
		return 0
	}
	if *doReinit {
		if *src == "" {
			fmt.Fprintln(os.Stderr, "tongtou state migrate --reinit: --src required")
			return 1
		}
		id, err := ReinitMigration(targetLeaf, *src, vrk, *confirm, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate --reinit: %v\n", err)
			return 1
		}
		fmt.Fprintf(os.Stdout, "migration re-initiated txn_id=%s\n", id)
		return 0
	}
	if !*confirm || *src == "" {
		fmt.Fprintln(os.Stderr, "tongtou state migrate: --src and --confirm required")
		return 1
	}
	id, err := RunMigrationTxn(targetLeaf, *src, vrk, "", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "migration committed txn_id=%s\n", id)
	return 0
}

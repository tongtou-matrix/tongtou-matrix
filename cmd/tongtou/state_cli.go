package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
)

const stateUsage = `usage:
  tongtou state status [--state-dir DIR] [--leaf DIR] [--passphrase-fd N]
  tongtou state recover [--leaf DIR] [--passphrase-fd N]
  tongtou state migrate --src DIR [--leaf DIR] [--passphrase-fd N] --confirm
  tongtou state migrate --reinit --src DIR [--leaf DIR] [--passphrase-fd N] --confirm
  tongtou state migrate --abort [--leaf DIR] [--passphrase-fd N] --confirm
`

func runStateCmd(args []string) int {
	if err := RejectInsecurePassphraseFlags(args); err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state: %v\n", err)
		return 1
	}
	if len(args) == 0 || isHelpArg(args) {
		fmt.Fprint(os.Stdout, stateUsage)
		if len(args) == 0 {
			return 1
		}
		return 0
	}
	if len(args) == 2 && (args[0] == "status" || args[0] == "migrate" || args[0] == "recover") && isHelpArg(args[1:]) {
		fmt.Fprint(os.Stdout, stateUsage)
		return 0
	}
	if args[0] == "status" {
		return runStateStatusCmd(args[1:])
	}
	if args[0] == "recover" {
		return runStateRecoverCmd(args[1:])
	}
	if args[0] == "migrate" {
		return runStateMigrateCmd(args[1:])
	}
	fmt.Fprint(os.Stderr, stateUsage)
	return 1
}

func runStateStatusCmd(args []string) int {
	fs := flag.NewFlagSet("state status", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	stateDir := fs.String("state-dir", "", "explicit state directory")
	leaf := fs.String("leaf", "", "protected state leaf directory")
	passFD := fs.Int("passphrase-fd", -1, "optional FD to unlock Vault read-only for full verification")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "tongtou state status: unexpected positional args: %v\n", fs.Args())
		return 1
	}
	targetLeaf := *leaf
	if targetLeaf == "" {
		var err error
		targetLeaf, err = brand.DefaultStateLeaf("")
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state status: resolve leaf: %v\n", err)
			return 1
		}
	}
	var vrk []byte
	if *passFD >= 0 {
		pass, err := ReadPassphraseFromFD(*passFD)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state status: %v\n", err)
			return 1
		}
		if v, uErr := UnlockVaultReadOnly(targetLeaf, pass); uErr == nil {
			vrk = v
			defer zeroBytes(vrk)
		}
	}
	legDir, legSafe := probeLegacyDefaultDir()
	dec := ResolveStateRoot(RootDetectInput{
		ExplicitStateDir:   *stateDir,
		ExplicitDirSafe:    probeDirSafetyReadOnly(*stateDir),
		LeafDir:            targetLeaf,
		LegacyDefaultDir:   legDir,
		LegacyAncestorSafe: legSafe,
		VRK:                vrk,
		Interactive:        isTerminalFD(int(os.Stdin.Fd())),
	})
	finalHalted := dec.Halted
	integrityState := "skipped"
	integrityReadOnly := false
	integrityReason := ""
	if len(vrk) == vaultKeyBytes && dec.Compat == CompatM4 {
		integrity := CheckSplitBrainAndVersionBack(targetLeaf, vrk, 1, 1, false)
		integrityState = integrity.PrimaryState
		integrityReadOnly = integrity.ReadOnly
		integrityReason = integrity.Reason
		if integrity.PrimaryState == "Halted" {
			finalHalted = true
		}
	}
	fmt.Fprintf(os.Stdout, "compat=%s row=%s halted=%t locked=%t reinit=%t integrity=%s readonly=%t diag=%s\n",
		dec.Compat, dec.TableRow, finalHalted, dec.LockedVault, dec.AllowReinit, integrityState, integrityReadOnly, dec.Diagnostic)
	if integrityReason != "" {
		fmt.Fprintf(os.Stdout, "integrity_reason=%s\n", integrityReason)
	}
	if finalHalted {
		return 1
	}
	return 0
}

func runStateRecoverCmd(args []string) int {
	fs := flag.NewFlagSet("state recover", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	leaf := fs.String("leaf", "", "protected state leaf directory")
	passFD := fs.Int("passphrase-fd", -1, "inherited file descriptor carrying passphrase")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "tongtou state recover: unexpected positional args: %v\n", fs.Args())
		return 1
	}
	targetLeaf := *leaf
	if targetLeaf == "" {
		var err error
		targetLeaf, err = brand.DefaultStateLeaf("")
		if err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state recover: resolve leaf: %v\n", err)
			return 1
		}
	}
	pass, err := AcquirePassphraseCLI(*passFD, "Vault passphrase: ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state recover: %v\n", err)
		return 1
	}
	vrk, err := UnlockVault(targetLeaf, pass, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state recover: %v\n", err)
		return 1
	}
	defer zeroBytes(vrk)
	assess, err := RecoverMigrationOnRestart(targetLeaf, vrk)
	fmt.Fprintf(os.Stdout, "row=%d verifiable=%t state_exists=%t reason=%s\n",
		assess.Row, assess.Verifiable, assess.StateExists, assess.Reason)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state recover: %v\n", err)
		return 1
	}
	return 0
}

func runStateMigrateCmd(args []string) int {
	fs := flag.NewFlagSet("state migrate", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	src := fs.String("src", "", "source state directory to migrate")
	leaf := fs.String("leaf", "", "target protected state leaf directory")
	passFD := fs.Int("passphrase-fd", -1, "inherited file descriptor carrying passphrase")
	doAbort := fs.Bool("abort", false, "abort incomplete migration (clean staging only)")
	doReinit := fs.Bool("reinit", false, "re-initiate migration from §2.4a Row 2")
	confirm := fs.Bool("confirm", false, "explicit user confirmation required before writes")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: unexpected positional args: %v\n", fs.Args())
		return 1
	}
	if *doAbort && *doReinit {
		fmt.Fprintln(os.Stderr, "tongtou state migrate: --abort and --reinit are mutually exclusive")
		return 1
	}
	if !*confirm {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", ErrMigrationConfirm)
		return 1
	}
	if !*doAbort && *src == "" {
		fmt.Fprintln(os.Stderr, "tongtou state migrate: --src required")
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

	if *doAbort {
		var vrk []byte
		if *passFD >= 0 || isTerminalFD(int(os.Stdin.Fd())) {
			if pass, pErr := AcquirePassphraseCLI(*passFD, "Vault passphrase (for --abort): "); pErr == nil {
				if v, uErr := UnlockVaultReadOnly(targetLeaf, pass); uErr == nil {
					vrk = v
					defer zeroBytes(vrk)
				}
			}
		}
		if err := AbortMigration(targetLeaf, vrk, true); err != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate --abort: %v\n", err)
			return 1
		}
		fmt.Fprintln(os.Stdout, "migration aborted cleanly")
		return 0
	}

	pass, err := AcquirePassphraseCLI(*passFD, "Vault passphrase: ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
		return 1
	}

	if *doReinit {
		vrk, uErr := UnlockVault(targetLeaf, pass, nil)
		if uErr != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate --reinit: %v\n", uErr)
			return 1
		}
		defer zeroBytes(vrk)
		id, rErr := ReinitMigration(targetLeaf, *src, vrk, true, nil)
		if rErr != nil {
			fmt.Fprintf(os.Stderr, "tongtou state migrate --reinit: %v\n", rErr)
			return 1
		}
		fmt.Fprintf(os.Stdout, "migration re-initiated txn_id=%s\n", id)
		return 0
	}

	exists, stErr := vaultHeaderState(targetLeaf)
	if stErr != nil {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: inspect vault header: %v\n", stErr)
		return 1
	}
	var vrk []byte
	if exists {
		vrk, err = UnlockVault(targetLeaf, pass, nil)
	} else {
		if active, archs, _ := listMigrateJournals(targetLeaf); len(active) > 0 || len(archs) > 0 {
			fmt.Fprintln(os.Stderr, "tongtou state migrate: migration journals exist without vault header (Halted)")
			return 1
		}
		vrk, err = InitVaultWithState(targetLeaf, pass, 0, nil)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
		return 1
	}
	defer zeroBytes(vrk)

	id, err := RunMigrationTxn(targetLeaf, *src, vrk, "", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tongtou state migrate: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "migration committed txn_id=%s\n", id)
	return 0
}

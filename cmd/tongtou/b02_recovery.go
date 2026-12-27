package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

type b02Unresolved struct {
	Session  string                 `json:"session_id"`
	Command  string                 `json:"command_id"`
	Entry    string                 `json:"entry"`
	Digest   string                 `json:"request_digest"`
	Effect   protocol.DispatchPhase `json:"effect"`
	Queue    protocol.DispatchPhase `json:"queue,omitempty"`
	Evidence int                    `json:"late_evidence"`
}

func b02UnresolvedCommands(rep transcript.WALReplayResult) []b02Unresolved {
	rows := []b02Unresolved{}
	counts := make(map[string]int)
	for _, r := range rep.Records {
		if r.Phase == protocol.PhaseLateEvidence {
			counts[r.CommandID]++
		}
	}
	for _, r := range rep.Records {
		if r.Phase != protocol.PhaseIntentRecorded {
			continue
		}
		s := rep.Commands[r.CommandID]
		if s.Phase == protocol.PhaseReceiptSealed && !s.QueueHalted {
			continue
		}
		row := b02Unresolved{Session: r.SessionID, Command: r.CommandID, Entry: r.TaskID, Digest: s.RequestDigest, Effect: s.Phase, Evidence: counts[r.CommandID]}
		if s.QueueHalted {
			row.Queue = protocol.PhaseHalted
		}
		rows = append(rows, row)
	}
	return rows
}

func b02Print(w io.Writer, r b02Unresolved) error {
	_, err := fmt.Fprintf(w, "session=%s command_id=%s entry=%s effect=%s queue=%s late_evidence=%d\n",
		r.Session, r.Command, r.Entry, r.Effect, r.Queue, r.Evidence)
	return err
}

// A read-only scan also checks orphaned high-water marks. A damaged journal
// must be reported, without hiding unresolved commands from healthy sessions.
func b02Scan(dir string) ([]b02Unresolved, error) {
	rows := []b02Unresolved{}
	root, err := b02Directory(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return rows, nil
	}
	if err != nil {
		return rows, err
	}
	files, err := os.ReadDir(root)
	if err != nil {
		return rows, err
	}
	names := make(map[string]bool)
	for _, f := range files {
		name := strings.TrimSuffix(f.Name(), ".hwm.json")
		if strings.HasSuffix(name, ".wal") {
			names[name] = true
		}
	}
	if len(names) == 0 {
		return rows, nil
	}
	key, err := b02Key(root)
	if err != nil {
		return rows, err
	}
	defer clear(key)
	var failures []error
	for name := range names {
		path := filepath.Join(root, name)
		rep := transcript.ReplayRecoveryWAL(path, key, 0)
		if rep.State == protocol.RecoveryHalted || rep.TailTruncated || (rep.LastSeq != 0 && path != b02Path(root, rep.SessionID)) {
			failures = append(failures, fmt.Errorf("recovery WAL %q: %w", name, transcript.ErrWALCorruptOrMissing))
		}
		rows = append(rows, b02UnresolvedCommands(rep)...)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Command < rows[j].Command })
	return rows, errors.Join(failures...)
}

func b02LateByID(dir, session, commandID, evidence string) error {
	root, err := b02Directory(dir, false)
	if err != nil {
		return err
	}
	key, err := b02Key(root)
	if err != nil {
		return err
	}
	defer clear(key)
	path := b02Path(root, session)
	rep := transcript.ReplayRecoveryWALForSession(path, key, session, 1)
	state, ok := rep.Commands[commandID]
	if !ok || rep.TailTruncated || rep.State == protocol.RecoveryHalted {
		return transcript.ErrWALOrderViolation
	}
	// A supervisor may reread the same bus record even after a queue
	// transition. It is still the original piece of evidence.
	receipt := b02Receipt(commandID, state.RequestDigest, evidence)
	for _, record := range rep.Records {
		if record.CommandID == commandID && record.Phase == protocol.PhaseLateEvidence && record.ResultDigest == receipt.ResultDigest {
			return nil
		}
	}
	w, err := transcript.OpenRecoveryWAL(path, key)
	if err != nil {
		return err
	}
	defer w.Close()
	return w.AppendLateEvidenceByID(session, receipt)
}

// The supervisor holds a process lock while handling one recovery item.
// A surviving attempt marker under the reacquired lock identifies a crashed
// attempt. Re-reporting that marker after a second interruption is idempotent.
// No provider callback is reachable from reconciliation.
func b02Reconcile(dir string, row b02Unresolved, visit func(b02Unresolved) error) error {
	root, err := b02Directory(dir, false)
	if err != nil {
		return err
	}
	base := filepath.Join(root, digestHex([]byte(row.Command))+".recovery")
	unlock, err := acquireFileLock(base+".lock", time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	marker := base + ".attempt"
	if info, err := os.Lstat(marker); err == nil {
		if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 128 {
			return transcript.ErrWALCorruptOrMissing
		}
		data, err := os.ReadFile(marker)
		if err != nil {
			return err
		}
		w, err := b02Open(dir, row.Session)
		if err != nil {
			return err
		}
		defer w.Close()
		if err := w.RecordRecoveryCrashByID(row.Session, row.Command, row.Digest, string(data)); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return b02Visit(root, marker, row, visit)
}

func b02Visit(root, marker string, row b02Unresolved, visit func(b02Unresolved) error) error {
	key, err := b02Key(root)
	if err != nil {
		return err
	}
	defer clear(key)
	rep := transcript.ReplayRecoveryWALForSession(b02Path(root, row.Session), key, row.Session, 1)
	s, ok := rep.Commands[row.Command]
	if !ok || s.RequestDigest != row.Digest || rep.TailTruncated || rep.State == protocol.RecoveryHalted {
		return transcript.ErrWALCorruptOrMissing
	}
	if s.QueueHalted {
		row.Queue = protocol.PhaseHalted
	} else {
		f, err := os.CreateTemp(root, "reconcile-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, writeErr := f.WriteString(rand.Text())
		if err := errors.Join(writeErr, brand.SyncFile(f), f.Close()); err != nil {
			return err
		}
		if err := brand.AtomicRenameDurable(f.Name(), marker); err != nil {
			return err
		}
	}
	// Normal completion (including a reported output error) consumes the
	// attempt. Process death leaves it for the next supervisor.
	if row.Entry == "trio" {
		err = b02ReconcileTrio(filepath.Dir(root), row.Session)
		rep = transcript.ReplayRecoveryWALForSession(b02Path(root, row.Session), key, row.Session, 1)
		if rep.State == protocol.RecoveryHalted || rep.TailTruncated {
			err = errors.Join(err, transcript.ErrWALCorruptOrMissing)
		}
		for _, updated := range b02UnresolvedCommands(rep) {
			if updated.Command == row.Command {
				row = updated
			}
		}
	}
	err = errors.Join(err, visit(row))
	if e := os.Remove(marker); e != nil && !errors.Is(e, os.ErrNotExist) {
		return errors.Join(e, err)
	}
	return errors.Join(err, brand.SyncDir(root))
}

func runB02Recovery(args []string) int {
	fs := flag.NewFlagSet("session pending", flag.ContinueOnError)
	dir := fs.String("state-dir", "", "private state directory")
	reconcile := fs.Bool("reconcile", false, "supervise local recovery, without dispatch")
	asJSON := fs.Bool("json", false, "emit a JSON array of unresolved commands")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 1
	}
	root, err := resolveStateDir(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "recovery:", err)
		return 1
	}
	rows, err := b02Scan(root)
	for i, row := range rows {
		if *reconcile && err == nil {
			err = b02Reconcile(root, row, func(updated b02Unresolved) error {
				rows[i] = updated
				return nil
			})
		}
		if !*asJSON {
			err = errors.Join(err, b02Print(os.Stdout, rows[i]))
		}
	}
	if *asJSON {
		err = errors.Join(err, json.NewEncoder(os.Stdout).Encode(rows))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "recovery:", err)
		return 1
	}
	return 0
}

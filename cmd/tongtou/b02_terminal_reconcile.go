package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func b02ValidReply(r busRecord) bool {
	switch r.Envelope.Kind {
	case "proposal", "critique", "vote", "verdict":
	default:
		return false
	}
	if !b02Answer(busRecordBody(r)) {
		return false
	}
	meta, attached := r.payloadMeta()
	return (!attached || meta.HasFullBody) && r.Envelope.Validate() == nil &&
		strings.TrimSpace(r.Envelope.Summary) != ""
}

// Preserve the original receive cursor. A duplicate submission can leave an
// additional pending journal entry but may never advance this cursor.
func b02TrioCursors(path, session string) (map[string]dispatchJournalRecord, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]dispatchJournalRecord)
	for _, line := range strings.Split(string(raw), "\n") {
		var r dispatchJournalRecord
		if json.Unmarshal([]byte(line), &r) != nil || r.Session != session || r.Status != dispatchStatusPending ||
			!validTrioRole(r.From) || !validTrioRole(r.Role) || r.From == r.Role || r.AfterSeq < 0 ||
			!strings.HasPrefix(r.DispatchID, "dsp-") || len(r.DispatchID) != 36 {
			continue
		}
		if _, exists := out[r.DispatchID]; !exists {
			out[r.DispatchID] = r
		}
	}
	return out, nil
}

// Only look up existing ledgers. A pre-WAL session must not acquire a new
// journal or key during recovery. No runner or provider is needed here.
func b02ReconcileTrio(dir, session string) error {
	if !validTrioSessionRe.MatchString(session) {
		return nil
	}
	root, err := b02Directory(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dir = filepath.Dir(root)
	journal := filepath.Join(dir, "trio", "dispatch-"+session+".jsonl")
	bus := filepath.Join(dir, "bus", session+".jsonl")
	for _, path := range []string{b02Path(root, session), journal, bus} {
		parent, err := os.Lstat(filepath.Dir(path))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !parent.IsDir() {
			return errState
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.Mode().IsRegular() {
			return errState
		}
	}
	cursors, err := b02TrioCursors(journal, session)
	if err != nil || len(cursors) == 0 {
		return err
	}
	records, _, err := readBusLedger(bus, "", 0)
	if err != nil {
		return err
	}
	return b02TrioEvidence(dir, session, bus, cursors, records)
}

func b02TrioEvidence(dir, session, bus string, cursors map[string]dispatchJournalRecord, records []busRecord) error {
	for _, r := range records {
		c, ok := cursors[busReplyTo(r)]
		e := r.Envelope
		if !ok || r.Seq <= c.AfterSeq || e.TaskID != session || e.FromSeat != c.Role || e.ToSeat != c.From {
			continue
		}
		one := []busRecord{r}
		err := hydrateBusRecords(bus, one, c.From)
		if errors.Is(err, errBusAttachmentExpired) || errors.Is(err, errBusAttachmentUnauthorized) {
			continue
		}
		if err != nil {
			return err
		}
		if !b02ValidReply(one[0]) {
			continue
		}
		commandID := b02CommandID(session, "trio", c.DispatchID)
		if err := b02LateByID(dir, session, commandID, busRecordBody(one[0])); err != nil {
			return err
		}
	}
	return nil
}

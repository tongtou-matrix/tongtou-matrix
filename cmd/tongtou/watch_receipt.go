package main

import (
	"errors"
	"os"
	"path/filepath"
)

// Start at the session tail. A local sample is never a request to a model.
// Receipt notifications carry no body, grant, or command.
type watchReceiptCursor struct {
	busPath string
	seq     int
	digest  string
}

func (c *watchReceiptCursor) poll(dir, session string) (bool, error) {
	// Keep a read-only watch from creating an audit store or an absent bus.
	root, err := resolveStateDir(dir)
	if err != nil {
		return false, err
	}
	busDir := filepath.Join(root, "bus")
	if info, err := os.Lstat(busDir); !errors.Is(err, os.ErrNotExist) && (err != nil || !info.IsDir()) {
		return false, errors.New("watch: invalid session bus directory")
	}
	path := filepath.Join(busDir, session+".jsonl")
	if !validTrioSessionRe.MatchString(session) || (c.busPath != "" && c.busPath != path) {
		return false, errors.New("watch: invalid or changed session")
	}
	records, tail, err := readBusLedger(path, "", c.seq)
	if err != nil {
		return false, err
	}
	if tail < c.seq {
		return false, errors.New("watch: session bus sequence regressed")
	}
	digest := c.digest
	receiptDir := filepath.Join(root, "blade-receipts")
	if _, err := os.Lstat(filepath.Join(receiptDir, session+".json")); err == nil {
		raw, err := readPrivateFile(receiptDir, session+".json", 1<<20)
		if err != nil {
			return false, err
		}
		if _, err := parseValidatedBladeReceipt(raw, session); err != nil {
			return false, err
		}
		digest = digestHex(raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	arrived := digest != c.digest
	for _, r := range records {
		if watchBusReceipt(r, session) {
			arrived = true
			break
		}
	}
	first := c.busPath == ""
	*c = watchReceiptCursor{busPath: path, seq: tail, digest: digest}
	return !first && arrived, nil
}

func watchBusReceipt(r busRecord, session string) bool {
	e := r.Envelope
	if e.TaskID != session || e.FromSeat == "watchdog" || e.Validate() != nil || !b02Answer(e.Summary) {
		return false
	}
	switch e.Kind {
	case "critique", "vote", "verdict":
		return true
	case "proposal", "handoff":
		return busReplyTo(r) != "" || validBusSHA16Re.MatchString(r.SHA16)
	}
	return false
}

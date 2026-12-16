package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	dispatchStatusPending       = "pending"
	dispatchStatusSent          = "sent"
	dispatchStatusPendingVerify = "pending_verify"
)

type dispatchJournalRecord struct {
	DispatchID string    `json:"dispatch_id"`
	Session    string    `json:"session"`
	Role       string    `json:"role"`
	Target     string    `json:"target"`
	Summary    string    `json:"summary"`
	Status     string    `json:"status"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type trioSendDeps struct {
	runner       tmuxExecFn
	lister       procListFn
	writeJournal func(stateDirOverride string, rec dispatchJournalRecord) error
	appendBus    func(stateDirOverride, sid, kind, stage, fromSeat, toRole, dispatchID, body string) error
}

func generateDispatchID() string {
	suffix := strings.ToLower(rand.Text())
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	return fmt.Sprintf("dsp-%d-%s", time.Now().Unix(), suffix)
}

func dispatchJournalPath(stateDirOverride, session string) (string, error) {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(sdir, "trio")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "dispatch-"+session+".jsonl"), nil
}

func appendDispatchJournalRecord(stateDirOverride string, rec dispatchJournalRecord) error {
	p, err := dispatchJournalPath(stateDirOverride, rec.Session)
	if err != nil {
		return err
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func busHasDispatchID(busPath, dispatchID string) bool {
	if dispatchID == "" {
		return false
	}
	recs, _, err := readBusRecordsStrict(busPath, "", 0)
	if err != nil {
		return false
	}
	marker := "[" + dispatchID + "]"
	for _, r := range recs {
		if strings.Contains(r.Envelope.Summary, marker) {
			return true
		}
	}
	return false
}

func defaultAppendBusAuditDedup(stateDirOverride, sid, kind, stage, fromSeat, toRole, dispatchID, body string) error {
	busPath, err := resolveBusFile(stateDirOverride, sid)
	if err != nil {
		return fmt.Errorf("resolve bus ledger: %w", err)
	}
	if busHasDispatchID(busPath, dispatchID) {
		return nil
	}
	env, ok := mintBusEnvelope(sid, stage, fromSeat, toRole, kind, body)
	if !ok {
		return fmt.Errorf("failed to mint valid protocol envelope (kind=%q, stage=%q)", kind, stage)
	}
	if _, aerr := appendBusEnvelope(busPath, env); aerr != nil {
		return fmt.Errorf("append bus audit record: %w", aerr)
	}
	return nil
}

// finalizeDispatchPostEnter records post-Enter bus audit and journal completion.
// It retries transient bus/ledger append failures using the SAME dispatch_id (deduplicated)
// and marks the journal record pending_verify on persistent failure — NEVER re-sending Enter.
func finalizeDispatchPostEnter(stateDirOverride string, deps trioSendDeps, rec dispatchJournalRecord, kind, stage, fromSeat, body string) error {
	writeJournal := deps.writeJournal
	if writeJournal == nil {
		writeJournal = appendDispatchJournalRecord
	}
	appendBus := deps.appendBus
	if appendBus == nil {
		appendBus = defaultAppendBusAuditDedup
	}

	var busErr error
	for attempt := 0; attempt < 3; attempt++ {
		busErr = appendBus(stateDirOverride, rec.Session, kind, stage, fromSeat, rec.Role, rec.DispatchID, body)
		if busErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if busErr != nil {
		pv := rec
		pv.Status = dispatchStatusPendingVerify
		pv.UpdatedAt = time.Now().UTC()
		_ = writeJournal(stateDirOverride, pv)
		return busErr
	}

	sent := rec
	sent.Status = dispatchStatusSent
	sent.UpdatedAt = time.Now().UTC()
	var jErr error
	for attempt := 0; attempt < 2; attempt++ {
		jErr = writeJournal(stateDirOverride, sent)
		if jErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jErr != nil {
		pv := rec
		pv.Status = dispatchStatusPendingVerify
		pv.UpdatedAt = time.Now().UTC()
		_ = writeJournal(stateDirOverride, pv)
		return fmt.Errorf("finalize dispatch journal: %w", jErr)
	}
	return nil
}

// recoverPendingDispatches reconciles leftover "pending" records from the session
// dispatch journal across process restarts. If the bus already contains the
// dispatch_id, it marks the record "sent" with 0 duplicate bus append and 0 Enter;
// otherwise delivery cannot be proven, so it marks "pending_verify" and never re-sends Enter.
func recoverPendingDispatches(stateDirOverride, session string, busAppender func(stateDirOverride, sid, kind, stage, fromSeat, toRole, dispatchID, body string) error) (int, error) {
	_ = busAppender
	p, err := dispatchJournalPath(stateDirOverride, session)
	if err != nil {
		return 0, err
	}
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var order []string
	latest := map[string]dispatchJournalRecord{}
	for _, ln := range strings.Split(string(raw), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		var rec dispatchJournalRecord
		if uerr := json.Unmarshal([]byte(ln), &rec); uerr != nil || rec.DispatchID == "" {
			continue
		}
		if _, seen := latest[rec.DispatchID]; !seen {
			order = append(order, rec.DispatchID)
		}
		latest[rec.DispatchID] = rec
	}
	busPath, err := resolveBusFile(stateDirOverride, session)
	if err != nil {
		return 0, err
	}
	reconciled := 0
	for _, id := range order {
		rec := latest[id]
		if rec.Status != dispatchStatusPending {
			continue
		}
		next := rec
		next.UpdatedAt = time.Now().UTC()
		if busHasDispatchID(busPath, id) {
			next.Status = dispatchStatusSent
		} else {
			next.Status = dispatchStatusPendingVerify
		}
		if werr := appendDispatchJournalRecord(stateDirOverride, next); werr != nil {
			return reconciled, fmt.Errorf("recover pending dispatch %s: %w", id, werr)
		}
		reconciled++
	}
	return reconciled, nil
}

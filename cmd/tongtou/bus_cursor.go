package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func resolveBusCursorFile(busPath, cursorName string) (string, error) {
	name := strings.TrimSpace(cursorName)
	if !validBusCursorRe.MatchString(name) {
		return "", fmt.Errorf("invalid --cursor name %q", cursorName)
	}
	return strings.TrimSuffix(busPath, ".jsonl") + ".cursor." + name, nil
}

func busCursorLockPath(cursorPath string) string {
	dir, base := filepath.Dir(cursorPath), filepath.Base(cursorPath)
	if session, name, ok := strings.Cut(base, ".cursor."); ok && session != "" && name != "" {
		return filepath.Join(dir, "cursor-"+session+"-"+name+".lock")
	}
	return cursorPath + ".lock"
}

func readBusCursor(cursorPath string) (int, bool, error) {
	raw, err := os.ReadFile(cursorPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && n >= 0 {
		return n, true, nil
	}
	return 0, false, fmt.Errorf("corrupt bus cursor file: %s", filepath.Base(cursorPath))
}

func saveBusCursor(cursorPath string, newSeq int) (int, error) {
	unlock, err := acquireFileLock(busCursorLockPath(cursorPath), 5*time.Second)
	if err != nil {
		return 0, err
	}
	defer unlock()
	curSeq, ok, err := readBusCursor(cursorPath)
	if err != nil {
		return 0, err
	}
	if ok && curSeq > newSeq {
		newSeq = curSeq
	}
	return newSeq, writeAtomicFile(cursorPath, []byte(strconv.Itoa(newSeq)+"\n"))
}

func resolveWaitStartAfter(busPath, cursorPath string, after int, afterSet, fromTail bool) (int, error) {
	if afterSet {
		return after, nil
	}
	if cursorPath != "" {
		unlock, err := acquireFileLockShared(busCursorLockPath(cursorPath), 5*time.Second)
		if err != nil {
			return 0, err
		}
		saved, ok, rerr := readBusCursor(cursorPath)
		unlock()
		if rerr != nil || ok {
			return saved, rerr
		}
	}
	if !fromTail {
		return 0, nil
	}
	_, curMax, err := readBusRecords(busPath, "", 0)
	return curMax, err
}

func filterRecordsAfterSeq(recs []busRecord, minSeq int) []busRecord {
	var out []busRecord
	for _, r := range recs {
		if r.Seq > minSeq {
			out = append(out, r)
		}
	}
	return out
}

func filterSingleSeatWait(recs []busRecord, singleTarget, taskID string, allowedKinds map[string]bool) []busRecord {
	var incoming []busRecord
	for _, r := range recs {
		if (singleTarget == "" || r.Envelope.FromSeat != singleTarget) &&
			busRecordMatchesTask(r, taskID) && isAllowedWaitKind(r.Envelope.Kind, allowedKinds, false) {
			incoming = append(incoming, r)
		}
	}
	return incoming
}

type multiSeatTaskBucket struct {
	seen   map[string]bool
	msgs   []busRecord
	maxSeq int
}

// evalMultiSeatWait checks whether all required seats replied within a single coherent task_id.
// When taskID is empty, messages with different TaskIDs (e.g. round1 vs round2) are NEVER mixed.
func evalMultiSeatWait(recs []busRecord, required []string, recipientFilter, taskID string, allowedKinds map[string]bool) (matched []busRecord, received, missing []string) {
	reqSet := map[string]bool{}
	for _, s := range required {
		reqSet[s] = true
	}
	buckets := map[string]*multiSeatTaskBucket{}
	for _, r := range recs {
		if !busRecordMatchesTask(r, taskID) || !isAllowedWaitKind(r.Envelope.Kind, allowedKinds, true) || !reqSet[r.Envelope.FromSeat] {
			continue
		}
		if (recipientFilter == "*" && r.Envelope.ToSeat != "*") || (recipientFilter != "" && recipientFilter != "*" && r.Envelope.ToSeat != "*" && r.Envelope.ToSeat != recipientFilter) {
			continue
		}
		b, ok := buckets[r.TaskID]
		if !ok {
			b = &multiSeatTaskBucket{seen: map[string]bool{}}
			buckets[r.TaskID] = b
		}
		b.seen[r.Envelope.FromSeat] = true
		b.msgs = append(b.msgs, r)
		if r.Seq > b.maxSeq {
			b.maxSeq = r.Seq
		}
	}
	var best *multiSeatTaskBucket
	for _, b := range buckets {
		if best == nil || len(b.seen) > len(best.seen) || (len(b.seen) == len(best.seen) && b.maxSeq > best.maxSeq) {
			best = b
		}
	}
	if best == nil {
		return nil, nil, append([]string(nil), required...)
	}
	for _, s := range required {
		if best.seen[s] {
			received = append(received, s)
		} else {
			missing = append(missing, s)
		}
	}
	if len(missing) == 0 {
		matched = best.msgs
	}
	return matched, received, missing
}

func resolveBusSessionID(session string) string {
	if sid := strings.TrimSpace(session); sid != "" {
		return sid
	}
	return strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
}

func printBusMessages(recs []busRecord) error {
	for _, r := range recs {
		if _, err := fmt.Fprintf(os.Stdout, "[#%d %s] %s -> %s: %s\n", r.Seq, r.Envelope.Kind, r.Envelope.FromSeat, r.Envelope.ToSeat, r.Envelope.Summary); err != nil {
			return err
		}
	}
	return nil
}

func emitWaitOutput(msgs []busRecord, payload any, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(payload)
	}
	return printBusMessages(msgs)
}

// claimAndEmitWait serializes same-cursor consumption under one exclusive cursor flock:
// re-reading on-disk cursor seq, filtering to unconsumed records, writing output, and committing cursor atomically.
func claimAndEmitWait(
	cursorPath string,
	startAfter int,
	asJSON bool,
	evalFn func(minSeq int) (msgs []busRecord, payload any, ready bool),
) (claimed bool, updatedAfter int, err error) {
	updatedAfter = startAfter
	if cursorPath == "" {
		msgs, payload, ready := evalFn(startAfter)
		if !ready {
			return false, updatedAfter, nil
		}
		if err := emitWaitOutput(msgs, payload, asJSON); err != nil {
			return false, updatedAfter, err
		}
		return true, updatedAfter, nil
	}
	unlock, err := acquireFileLock(busCursorLockPath(cursorPath), 5*time.Second)
	if err != nil {
		return false, updatedAfter, err
	}
	defer unlock()

	curSeq, hasCursor, err := readBusCursor(cursorPath)
	if err != nil {
		return false, updatedAfter, err
	}
	if hasCursor && curSeq > updatedAfter {
		updatedAfter = curSeq
	}
	msgs, payload, ready := evalFn(updatedAfter)
	if !ready {
		return false, updatedAfter, nil
	}
	if err := emitWaitOutput(msgs, payload, asJSON); err != nil {
		return false, updatedAfter, err
	}
	if len(msgs) > 0 {
		newSeq := msgs[len(msgs)-1].Seq
		if hasCursor && curSeq > newSeq {
			newSeq = curSeq
		}
		if werr := writeAtomicFile(cursorPath, []byte(strconv.Itoa(newSeq)+"\n")); werr != nil {
			return false, updatedAfter, werr
		}
		updatedAfter = newSeq
	}
	return true, updatedAfter, nil
}

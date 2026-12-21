package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type busCursorState struct {
	LastSeq      int64   `json:"last_seq"`
	BaseSeq      int64   `json:"base_seq,omitempty"`
	ConsumedSeqs []int64 `json:"consumed_seqs,omitempty"`
}

func (s busCursorState) effectiveBase() int64 {
	if s.BaseSeq > 0 {
		return s.BaseSeq
	}
	if s.LastSeq > 0 && len(s.ConsumedSeqs) == 0 {
		return s.LastSeq
	}
	return 0
}

func (s busCursorState) isConsumed(seq int) bool {
	sq := int64(seq)
	return sq <= s.effectiveBase() || slices.Contains(s.ConsumedSeqs, sq)
}

func (s *busCursorState) markConsumed(seqs []int) {
	if len(seqs) == 0 {
		return
	}
	if s.BaseSeq == 0 && s.LastSeq > 0 && len(s.ConsumedSeqs) == 0 {
		s.BaseSeq = s.LastSeq
	}
	for _, seq := range seqs {
		sq := int64(seq)
		if sq <= 0 {
			continue
		}
		if sq > s.LastSeq {
			s.LastSeq = sq
		}
		if sq > s.BaseSeq && !slices.Contains(s.ConsumedSeqs, sq) {
			s.ConsumedSeqs = append(s.ConsumedSeqs, sq)
		}
	}
	slices.Sort(s.ConsumedSeqs)
	if len(s.ConsumedSeqs) > 2048 {
		i := 0
		for i < len(s.ConsumedSeqs) && s.ConsumedSeqs[i] == s.BaseSeq+1 {
			s.BaseSeq = s.ConsumedSeqs[i]
			i++
		}
		if i > 0 {
			s.ConsumedSeqs = append([]int64(nil), s.ConsumedSeqs[i:]...)
		}
	}
}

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

func readBusCursorState(cursorPath string) (busCursorState, bool, error) {
	raw, err := os.ReadFile(cursorPath)
	if err != nil {
		if os.IsNotExist(err) {
			return busCursorState{}, false, nil
		}
		return busCursorState{}, false, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return busCursorState{}, false, fmt.Errorf("corrupt bus cursor file: %s", filepath.Base(cursorPath))
	}
	if strings.HasPrefix(trimmed, "{") {
		var st busCursorState
		if err := json.Unmarshal([]byte(trimmed), &st); err != nil || st.LastSeq < 0 || st.BaseSeq < 0 {
			return busCursorState{}, false, fmt.Errorf("corrupt bus cursor file: %s", filepath.Base(cursorPath))
		}
		for _, sq := range st.ConsumedSeqs {
			if sq <= 0 {
				return busCursorState{}, false, fmt.Errorf("corrupt bus cursor file: %s", filepath.Base(cursorPath))
			}
		}
		if st.LastSeq < st.BaseSeq {
			st.LastSeq = st.BaseSeq
		}
		return st, true, nil
	}
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n >= 0 {
		return busCursorState{LastSeq: n, BaseSeq: n}, true, nil
	}
	return busCursorState{}, false, fmt.Errorf("corrupt bus cursor file: %s", filepath.Base(cursorPath))
}

func writeBusCursorState(cursorPath string, st busCursorState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomicFile(cursorPath, append(raw, '\n'))
}

func readBusCursor(cursorPath string) (int, bool, error) {
	st, ok, err := readBusCursorState(cursorPath)
	return int(st.LastSeq), ok, err
}

func saveBusCursor(cursorPath string, newSeq int) (int, error) {
	unlock, err := acquireFileLock(busCursorLockPath(cursorPath), 5*time.Second)
	if err != nil {
		return 0, err
	}
	defer unlock()
	st, ok, err := readBusCursorState(cursorPath)
	if err != nil {
		return 0, err
	}
	ns := int64(newSeq)
	if !ok || ns > st.BaseSeq {
		st.BaseSeq = ns
	}
	if ns > st.LastSeq {
		st.LastSeq = ns
	}
	if len(st.ConsumedSeqs) > 0 {
		kept := st.ConsumedSeqs[:0]
		for _, sq := range st.ConsumedSeqs {
			if sq > st.BaseSeq {
				kept = append(kept, sq)
			}
		}
		st.ConsumedSeqs = kept
	}
	return int(st.LastSeq), writeBusCursorState(cursorPath, st)
}

func resolveWaitStartState(busPath, cursorPath string, after int, afterSet, fromTail bool) (curState busCursorState, floorAfter int, initTailBase int64, err error) {
	if afterSet {
		floorAfter = after
	}
	if cursorPath != "" {
		unlock, lerr := acquireFileLockShared(busCursorLockPath(cursorPath), 5*time.Second)
		if lerr != nil {
			return busCursorState{}, 0, 0, lerr
		}
		st, ok, rerr := readBusCursorState(cursorPath)
		unlock()
		if rerr != nil {
			return busCursorState{}, 0, 0, rerr
		}
		if ok {
			return st, floorAfter, 0, nil
		}
	}
	if afterSet || !fromTail {
		return busCursorState{}, floorAfter, 0, nil
	}
	_, curMax, rerr := readBusLedger(busPath, "", 0)
	if rerr != nil {
		return busCursorState{}, 0, 0, rerr
	}
	return busCursorState{}, curMax, int64(curMax), nil
}

func cursorReadFloor(st busCursorState, floorAfter int) int {
	if b := int(st.effectiveBase()); b > floorAfter {
		return b
	}
	return floorAfter
}

func filterUnconsumedRecords(recs []busRecord, st busCursorState, floorAfter int) []busRecord {
	var out []busRecord
	for _, r := range recs {
		if r.Seq > floorAfter && !st.isConsumed(r.Seq) {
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
		if best == nil {
			best = b
			continue
		}
		if len(b.seen) != len(best.seen) {
			if len(b.seen) > len(best.seen) {
				best = b
			}
			continue
		}
		if len(b.seen) == len(required) {
			if b.maxSeq < best.maxSeq {
				best = b
			}
		} else if b.maxSeq > best.maxSeq {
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
		if _, err := fmt.Fprintf(os.Stdout, "[#%d %s] %s -> %s: %s\n", r.Seq, r.Envelope.Kind, r.Envelope.FromSeat, r.Envelope.ToSeat, busRecordBody(r)); err != nil {
			return err
		}
	}
	return nil
}

func emitWaitOutput(busPath, viewer string, msgs []busRecord, payload any, asJSON bool) error {
	if err := hydrateBusRecords(busPath, msgs, viewer); err != nil {
		return err
	}
	if asJSON {
		if obj, ok := payload.(map[string]any); ok {
			obj["messages"] = msgs
		}
		return json.NewEncoder(os.Stdout).Encode(payload)
	}
	return printBusMessages(msgs)
}

// claimAndEmitWait serializes same-cursor consumption under one exclusive cursor flock:
// re-reading on-disk cursor state, filtering to unconsumed records, writing output, and recording only delivered seqs atomically.
func claimAndEmitWait(
	busPath, viewer string,
	cursorPath string,
	initTailBase int64,
	asJSON bool,
	evalFn func(st busCursorState) (msgs []busRecord, payload any, ready bool),
) (claimed bool, updatedState busCursorState, err error) {
	if cursorPath == "" {
		msgs, payload, ready := evalFn(busCursorState{})
		if !ready {
			return false, busCursorState{}, nil
		}
		if err := emitWaitOutput(busPath, viewer, msgs, payload, asJSON); err != nil {
			return false, busCursorState{}, err
		}
		return true, busCursorState{}, nil
	}
	unlock, err := acquireFileLock(busCursorLockPath(cursorPath), 5*time.Second)
	if err != nil {
		return false, busCursorState{}, err
	}
	defer unlock()

	st, hasCursor, err := readBusCursorState(cursorPath)
	if err != nil {
		return false, busCursorState{}, err
	}
	if !hasCursor && initTailBase > 0 && st.BaseSeq < initTailBase {
		st.BaseSeq = initTailBase
		if st.LastSeq < initTailBase {
			st.LastSeq = initTailBase
		}
	}
	msgs, payload, ready := evalFn(st)
	if !ready {
		return false, st, nil
	}
	if err := emitWaitOutput(busPath, viewer, msgs, payload, asJSON); err != nil {
		return false, st, err
	}
	if len(msgs) > 0 {
		seqs := make([]int, 0, len(msgs))
		for _, m := range msgs {
			seqs = append(seqs, m.Seq)
		}
		st.markConsumed(seqs)
		if werr := writeBusCursorState(cursorPath, st); werr != nil {
			return false, st, werr
		}
	}
	return true, st, nil
}

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

const busUsage = `usage: tongtou bus <send|read|wait|seal|status|quota-line> [options]
  tongtou bus send   [--session SID] [--from SEAT] [--to *|all|SEAT] [--kind proposal|critique|verdict|vote|handoff] [--task-id ID] [--verdict ACCEPT|CONTEST] [--blockers N] [--sha16 HEX16] [--provider NAME] --summary TEXT
  tongtou bus read   [--session SID] [--for SEAT] [--after SEQ] [--task-id ID] [--json]
  tongtou bus wait   [--session SID] [--for SEAT[,SEAT...]] [--require-from SEAT,...] [--kind KIND,...] [--task-id ID] [--after SEQ | --cursor NAME] [--from-tail] [--timeout 120s] [--json]
  tongtou bus seal   [--session SID] [--from lead] --file PATH [--task-id ID] [--require-votes SEAT,...] [--require-cross-vendor] [--broadcast] [--json]
  tongtou bus status [--session SID] [--json]
  tongtou bus quota-line --seat <codex|grok|agy|...> [--tmux]`

func writeAtomicFile(destPath string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".tongtou-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmpPath, destPath)
	}
	if err != nil {
		_ = os.Remove(tmpPath)
	}
	return err
}

func resolveBusFile(stateDir, session string) (string, error) {
	if session == "" {
		session = strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
	}
	if !validTrioSessionRe.MatchString(session) {
		return "", errors.New("valid --session (or $TONGTOU_BUS_SESSION) is required")
	}
	st, err := openAuditState(stateDir)
	if err != nil {
		return "", err
	}
	busDir := filepath.Join(st.dir, "bus")
	if err := os.MkdirAll(busDir, 0700); err != nil {
		return "", errors.New("cannot initialize private bus directory")
	}
	return filepath.Join(busDir, session+".jsonl"), nil
}

func busRecordMatchesFor(rec busRecord, forSeat string) bool {
	if forSeat == "" || forSeat == "*" || strings.EqualFold(forSeat, "all") {
		return true
	}
	return rec.Envelope.ToSeat == "*" || rec.Envelope.ToSeat == forSeat || rec.Envelope.FromSeat == forSeat
}

// readBusRecordsStrict parses the bus JSONL ledger fail-closed without acquiring a lock.
func readBusRecordsStrict(busPath, forSeat string, afterSeq int) ([]busRecord, int, error) {
	info, err := os.Lstat(busPath)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, 0, errors.New("ERR_LEDGER_CORRUPT: invalid bus ledger file")
	}
	f, err := os.Open(busPath)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	var out []busRecord
	prevSeq, lineNum := 0, 0
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		rawLine, rerr := br.ReadBytes('\n')
		if len(rawLine) > 0 {
			lineNum++
			if errors.Is(rerr, io.EOF) && rawLine[len(rawLine)-1] != '\n' {
				return nil, 0, fmt.Errorf("ERR_LEDGER_CORRUPT: line %d truncated (missing trailing newline)", lineNum)
			}
			line := strings.TrimSpace(string(rawLine))
			if line == "" {
				return nil, 0, fmt.Errorf("ERR_LEDGER_CORRUPT: line %d empty", lineNum)
			}
			var rec busRecord
			if uerr := json.Unmarshal([]byte(line), &rec); uerr != nil {
				return nil, 0, fmt.Errorf("ERR_LEDGER_CORRUPT: line %d invalid JSON: %w", lineNum, uerr)
			}
			if rec.Seq <= 0 || rec.Seq <= prevSeq {
				return nil, 0, fmt.Errorf("ERR_LEDGER_CORRUPT: line %d non-monotonic or duplicate seq=%d (prev=%d)", lineNum, rec.Seq, prevSeq)
			}
			if strings.TrimSpace(rec.Envelope.FromSeat) == "" || strings.TrimSpace(rec.Envelope.ToSeat) == "" || strings.TrimSpace(rec.Envelope.Kind) == "" {
				return nil, 0, fmt.Errorf("ERR_LEDGER_CORRUPT: line %d missing envelope routing fields", lineNum)
			}
			prevSeq = rec.Seq
			if rec.Seq > afterSeq && busRecordMatchesFor(rec, forSeat) {
				out = append(out, rec)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, 0, fmt.Errorf("read bus ledger: %w", rerr)
		}
	}
	return out, prevSeq, nil
}

func readBusRecords(busPath, forSeat string, afterSeq int) ([]busRecord, int, error) {
	if _, err := os.Lstat(busPath); os.IsNotExist(err) {
		return nil, 0, nil
	}
	unlock, err := acquireFileLockShared(busPath+".lock", 5*time.Second)
	if err != nil {
		return nil, 0, err
	}
	defer unlock()
	return readBusRecordsStrict(busPath, forSeat, afterSeq)
}

func acquireBusLock(busPath string) (func(), error) {
	return acquireFileLock(busPath+".lock", 5*time.Second)
}

func normalizeBusRecordForAppend(rec busRecord) (busRecord, error) {
	rec.Envelope.Summary = sanitizeEnvelopeSummary(redact.RedactCrashText(rec.Envelope.Summary))
	rec.Envelope.ToSeat = normalizeBusRecipient(rec.Envelope.ToSeat)
	if err := rec.Envelope.Validate(); err != nil {
		return busRecord{}, fmt.Errorf("invalid protocol envelope: %w", err)
	}
	if hasBusControlChar(rec.TaskID) || hasBusControlChar(rec.Provider) {
		return busRecord{}, errors.New("control character forbidden in bus metadata")
	}
	if rec.Verdict != "" {
		v, err := normalizeBusVerdict(rec.Verdict)
		if err != nil {
			return busRecord{}, err
		}
		rec.Verdict = v
	}
	if rec.Blockers != nil && *rec.Blockers < 0 {
		return busRecord{}, errors.New("--blockers must be >= 0")
	}
	if rec.SHA16 != "" {
		s, err := normalizeBusSHA16(rec.SHA16)
		if err != nil {
			return busRecord{}, err
		}
		rec.SHA16 = s
	}
	return rec, nil
}

func appendBusRecordLocked(busPath string, maxSeq int, rec busRecord) (busRecord, error) {
	rec, err := normalizeBusRecordForAppend(rec)
	if err != nil {
		return busRecord{}, err
	}
	rec.Seq = maxSeq + 1
	raw, err := json.Marshal(rec)
	if err != nil {
		return busRecord{}, err
	}
	f, err := os.OpenFile(busPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return busRecord{}, err
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		return busRecord{}, err
	}
	if err := f.Sync(); err != nil {
		return busRecord{}, err
	}
	return rec, nil
}

func appendBusRecord(busPath string, rec busRecord) (busRecord, error) {
	if _, err := normalizeBusRecordForAppend(rec); err != nil {
		return busRecord{}, err
	}
	unlock, err := acquireBusLock(busPath)
	if err != nil {
		return busRecord{}, err
	}
	defer unlock()
	_, maxSeq, err := readBusRecordsStrict(busPath, "", 0)
	if err != nil {
		return busRecord{}, err
	}
	return appendBusRecordLocked(busPath, maxSeq, rec)
}

func appendBusEnvelope(busPath string, env protocol.Envelope) (busRecord, error) {
	return appendBusRecord(busPath, busRecord{Envelope: env})
}

func runBus(args []string) error {
	if len(args) == 0 || isHelpArg(args) {
		if len(args) == 0 {
			return errors.New(busUsage)
		}
		fmt.Fprintln(os.Stdout, busUsage)
		return nil
	}
	sub, rest := args[0], args[1:]
	if isHelpArg(rest) {
		fmt.Fprintln(os.Stdout, busUsage)
		return nil
	}
	switch sub {
	case "send":
		return runBusSend(rest)
	case "read":
		return runBusRead(rest)
	case "wait":
		return runBusWait(rest)
	case "seal":
		return runBusSeal(rest)
	case "status":
		return runBusStatus(rest)
	case "quota-line":
		fs := flag.NewFlagSet("bus quota-line", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		seat, worktree := fs.String("seat", "codex", ""), fs.String("worktree", "", "")
		since, tmuxFmt := fs.Int64("since", 0, ""), fs.Bool("tmux", false, "")
		if fs.Parse(rest) != nil || fs.NArg() != 0 {
			return errors.New("usage: tongtou bus quota-line --seat <codex|grok|agy> [--worktree DIR] [--since UNIX] [--tmux]")
		}
		fmt.Fprint(os.Stdout, renderTerminalQuotaLineScoped(*seat, *worktree, *since, *tmuxFmt))
		return nil
	default:
		return errors.New(busUsage)
	}
}

func runBusSend(rest []string) error {
	fs := flag.NewFlagSet("bus send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir, session := fs.String("state-dir", "", ""), fs.String("session", "", "")
	from, to := fs.String("from", os.Getenv("TONGTOU_SEAT"), ""), fs.String("to", "*", "")
	stage, kind := fs.String("stage", "collab", ""), fs.String("kind", "proposal", "")
	summary, taskID := fs.String("summary", "", ""), fs.String("task-id", "", "")
	verdictFlag, blockersFlag := fs.String("verdict", "", ""), fs.Int("blockers", -1, "")
	sha16Flag, providerFlag, asJSON := fs.String("sha16", "", ""), fs.String("provider", "", ""), fs.Bool("json", false, "")
	if fs.Parse(rest) != nil || fs.NArg() != 0 {
		return errors.New(busUsage)
	}
	kindSet, blockersSet := false, false
	fs.Visit(func(f *flag.Flag) {
		kindSet = kindSet || f.Name == "kind"
		blockersSet = blockersSet || f.Name == "blockers"
	})

	fromSeat := strings.TrimSpace(*from)
	verdict, err := normalizeBusVerdict(*verdictFlag)
	if err != nil {
		return err
	}
	sha16, err := normalizeBusSHA16(*sha16Flag)
	if err != nil {
		return err
	}
	if blockersSet && *blockersFlag < 0 {
		return errors.New("--blockers must be >= 0")
	}
	if verdict == "ACCEPT" && !blockersSet {
		return errors.New("ERR_BLOCKERS_REQUIRED: --verdict ACCEPT requires explicit --blockers N")
	}
	var blockersPtr *int
	if blockersSet {
		b := *blockersFlag
		blockersPtr = &b
	}
	msgSummary := strings.TrimSpace(*summary)
	if msgSummary == "" && verdict != "" {
		msgSummary = "VERDICT: " + verdict
		if blockersPtr != nil {
			msgSummary += fmt.Sprintf(" BLOCKERS: %d", *blockersPtr)
		}
		if sha16 != "" {
			msgSummary += " sha256_16=" + sha16
		}
	}
	if fromSeat == "" || msgSummary == "" {
		return errors.New(busUsage)
	}
	envKind := strings.TrimSpace(*kind)
	if verdict != "" && !kindSet {
		envKind = "vote"
	}

	busPath, err := resolveBusFile(*dir, *session)
	if err != nil {
		return err
	}
	sid := resolveBusSessionID(*session)
	env, ok := mintBusEnvelope(sid, *stage, fromSeat, normalizeBusRecipient(*to), envKind, msgSummary)
	if !ok {
		return errors.New("envelope rejected by pkg/protocol validation")
	}
	prov := strings.ToLower(strings.TrimSpace(*providerFlag))
	if prov == "" {
		prov = inferSeatProvider(*dir, sid, fromSeat, "")
	}
	rec, err := appendBusRecord(busPath, busRecord{
		Envelope: env, TaskID: strings.TrimSpace(*taskID),
		Verdict: verdict, Blockers: blockersPtr, SHA16: sha16, Provider: prov,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(rec)
	}
	extra := ""
	if rec.Verdict != "" {
		extra = " verdict=" + rec.Verdict
		if rec.Blockers != nil {
			extra += fmt.Sprintf(" blockers=%d", *rec.Blockers)
		}
		if rec.SHA16 != "" {
			extra += " sha256_16=" + rec.SHA16
		}
	}
	fmt.Fprintf(os.Stdout, "sent seq=%d id=%s %s -> %s (%s)%s\n", rec.Seq, rec.Envelope.EnvelopeID, rec.Envelope.FromSeat, rec.Envelope.ToSeat, rec.Envelope.Kind, extra)
	return nil
}

func runBusRead(rest []string) error {
	fs := flag.NewFlagSet("bus read", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir, session := fs.String("state-dir", "", ""), fs.String("session", "", "")
	forSeat, after := fs.String("for", os.Getenv("TONGTOU_SEAT"), ""), fs.Int("after", 0, "")
	taskID, asJSON := fs.String("task-id", "", ""), fs.Bool("json", false, "")
	if fs.Parse(rest) != nil || fs.NArg() != 0 {
		return errors.New(busUsage)
	}
	busPath, err := resolveBusFile(*dir, *session)
	if err != nil {
		return err
	}
	recs, maxSeq, err := readBusRecords(busPath, strings.TrimSpace(*forSeat), *after)
	if err != nil {
		return err
	}
	if tid := strings.TrimSpace(*taskID); tid != "" {
		filtered := make([]busRecord, 0, len(recs))
		for _, r := range recs {
			if busRecordMatchesTask(r, tid) {
				filtered = append(filtered, r)
			}
		}
		recs = filtered
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"latest_seq": maxSeq, "messages": recs})
	}
	return printBusMessages(recs)
}

func runBusWait(rest []string) error {
	fs := flag.NewFlagSet("bus wait", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir, session := fs.String("state-dir", "", ""), fs.String("session", "", "")
	forSeat, requireFrom := fs.String("for", os.Getenv("TONGTOU_SEAT"), ""), fs.String("require-from", "", "")
	kindFilter, taskID := fs.String("kind", "", ""), fs.String("task-id", "", "")
	after, cursor := fs.Int("after", 0, ""), fs.String("cursor", "", "")
	fromTail, timeout, asJSON := fs.Bool("from-tail", false, ""), fs.Duration("timeout", 120*time.Second, ""), fs.Bool("json", false, "")
	if fs.Parse(rest) != nil || fs.NArg() != 0 {
		return errors.New(busUsage)
	}
	afterSet := false
	fs.Visit(func(f *flag.Flag) { afterSet = afterSet || f.Name == "after" })
	busPath, err := resolveBusFile(*dir, *session)
	if err != nil {
		return err
	}
	cursorPath := ""
	if strings.TrimSpace(*cursor) != "" {
		if cursorPath, err = resolveBusCursorFile(busPath, *cursor); err != nil {
			return err
		}
	}
	curState, floorAfter, initTailBase, err := resolveWaitStartState(busPath, cursorPath, *after, afterSet, *fromTail)
	if err != nil {
		return err
	}

	forSeats, reqSeats := parseSeatCSV(*forSeat), parseSeatCSV(*requireFrom)
	allowedKinds, tid := parseKindCSV(*kindFilter), strings.TrimSpace(*taskID)
	multiMode := len(reqSeats) > 0 || len(forSeats) > 1
	requiredSenders, recipientFilter, singleTarget := reqSeats, "", ""
	if multiMode {
		recipientFilter = "lead"
		if len(requiredSenders) == 0 {
			requiredSenders = forSeats
		} else if len(forSeats) == 1 {
			recipientFilter = normalizeBusRecipient(forSeats[0])
		}
	} else if len(forSeats) == 1 && forSeats[0] != "*" && !strings.EqualFold(forSeats[0], "all") {
		singleTarget = forSeats[0]
	}

	deadline := time.Now().Add(min(10*time.Minute, max(100*time.Millisecond, *timeout)))
	for {
		if multiMode {
			recs, maxSeq, rerr := readBusRecords(busPath, "", cursorReadFloor(curState, floorAfter))
			if rerr != nil {
				return rerr
			}
			_, received, missing := evalMultiSeatWait(filterUnconsumedRecords(recs, curState, floorAfter), requiredSenders, recipientFilter, tid, allowedKinds)
			if len(missing) == 0 {
				claimed, nextState, cerr := claimAndEmitWait(cursorPath, initTailBase, *asJSON, func(st busCursorState) ([]busRecord, any, bool) {
					m, recv, miss := evalMultiSeatWait(filterUnconsumedRecords(recs, st, floorAfter), requiredSenders, recipientFilter, tid, allowedKinds)
					if len(miss) > 0 {
						return nil, nil, false
					}
					return m, map[string]any{"latest_seq": maxSeq, "received": recv, "missing": miss, "messages": m}, true
				})
				if cerr != nil {
					return cerr
				}
				if claimed {
					return nil
				}
				curState = nextState
				_, received, missing = evalMultiSeatWait(filterUnconsumedRecords(recs, curState, floorAfter), requiredSenders, recipientFilter, tid, allowedKinds)
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("WAIT_TIMEOUT: received=%v missing=%v", received, missing)
			}
		} else {
			recs, maxSeq, rerr := readBusRecords(busPath, singleTarget, cursorReadFloor(curState, floorAfter))
			if rerr != nil {
				return rerr
			}
			if len(filterSingleSeatWait(filterUnconsumedRecords(recs, curState, floorAfter), singleTarget, tid, allowedKinds)) > 0 {
				claimed, nextState, cerr := claimAndEmitWait(cursorPath, initTailBase, *asJSON, func(st busCursorState) ([]busRecord, any, bool) {
					inc := filterSingleSeatWait(filterUnconsumedRecords(recs, st, floorAfter), singleTarget, tid, allowedKinds)
					if len(inc) == 0 {
						return nil, nil, false
					}
					return inc, map[string]any{"latest_seq": maxSeq, "messages": inc}, true
				})
				if cerr != nil {
					return cerr
				}
				if claimed {
					return nil
				}
				curState = nextState
			}
			if time.Now().After(deadline) {
				miss := singleTarget
				if miss == "" {
					miss = "peer"
				}
				return fmt.Errorf("WAIT_TIMEOUT: received=[] missing=[%s]", miss)
			}
		}
		time.Sleep(60 * time.Millisecond)
	}
}

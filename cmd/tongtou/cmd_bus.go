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
Native pure-Go multi-directional protocol.Envelope bus for terminal 3-pane collaboration:
  tongtou bus send   [--session SID] [--from SEAT] [--to *|all|SEAT] [--kind proposal|critique|verdict|vote|handoff] [--task-id ID] [--verdict ACCEPT|CONTEST] [--blockers N] [--sha16 HEX16] [--provider NAME] --summary TEXT
  tongtou bus read   [--session SID] [--for SEAT] [--after SEQ] [--task-id ID] [--json]
  tongtou bus wait   [--session SID] [--for SEAT[,SEAT...]] [--require-from SEAT,...] [--task-id ID] [--after SEQ | --cursor NAME] [--from-tail] [--timeout 120s] [--json]
  tongtou bus seal   [--session SID] [--from lead] --file PATH [--require-votes SEAT,...] [--require-cross-vendor] [--broadcast] [--json]
  tongtou bus status [--session SID] [--json]
  tongtou bus quota-line --seat <codex|grok|agy|...> [--tmux]
Defaults --session to $TONGTOU_BUS_SESSION and --from/--for to $TONGTOU_SEAT.`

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

func readBusRecords(busPath string, forSeat string, afterSeq int) ([]busRecord, int, error) {
	info, err := os.Lstat(busPath)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, 0, errors.New("invalid bus ledger file")
	}
	f, err := os.Open(busPath)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	var out []busRecord
	maxSeq := 0
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		rawLine, rerr := br.ReadBytes('\n')
		if len(rawLine) > 0 {
			if line := strings.TrimSpace(string(rawLine)); line != "" {
				var rec busRecord
				if json.Unmarshal([]byte(line), &rec) == nil {
					if rec.Seq > maxSeq {
						maxSeq = rec.Seq
					}
					if rec.Seq > afterSeq && busRecordMatchesFor(rec, forSeat) {
						out = append(out, rec)
					}
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, 0, fmt.Errorf("read bus ledger: %w", rerr)
		}
	}
	return out, maxSeq, nil
}

func acquireBusLock(busPath string) (func(), error) {
	lockPath := busPath + ".lock"
	deadline := time.Now().Add(3 * time.Second)
	for {
		lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_ = lf.Close()
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if st, serr := os.Lstat(lockPath); serr == nil && time.Since(st.ModTime()) > 5*time.Second {
			_ = os.Remove(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("timed out acquiring bus ledger lock")
		}
		time.Sleep(12 * time.Millisecond)
	}
}

func appendBusRecord(busPath string, rec busRecord) (busRecord, error) {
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

	unlock, lerr := acquireBusLock(busPath)
	if lerr != nil {
		return busRecord{}, lerr
	}
	defer unlock()

	_, maxSeq, err := readBusRecords(busPath, "", 0)
	if err != nil {
		return busRecord{}, err
	}
	rec.Seq = maxSeq + 1
	raw, err := json.Marshal(rec)
	if err != nil {
		return busRecord{}, err
	}
	f, err := os.OpenFile(busPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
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

func appendBusEnvelope(busPath string, env protocol.Envelope) (busRecord, error) {
	return appendBusRecord(busPath, busRecord{Envelope: env})
}

func resolveBusSessionID(session string) string {
	if sid := strings.TrimSpace(session); sid != "" {
		return sid
	}
	return strings.TrimSpace(os.Getenv("TONGTOU_BUS_SESSION"))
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
		seat := fs.String("seat", "codex", "CLI seat name")
		worktree := fs.String("worktree", "", "bound window worktree for ctx% isolation")
		since := fs.Int64("since", 0, "window launch unix timestamp for ctx% isolation")
		tmuxFmt := fs.Bool("tmux", false, "emit tmux color tags")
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
	dir := fs.String("state-dir", "", "private state dir")
	session := fs.String("session", "", "bus session ID")
	from := fs.String("from", os.Getenv("TONGTOU_SEAT"), "sender seat")
	to := fs.String("to", "*", "recipient seat or *|all")
	stage := fs.String("stage", "collab", "stage ID")
	kind := fs.String("kind", "proposal", "envelope kind")
	summary := fs.String("summary", "", "message summary")
	taskID := fs.String("task-id", "", "optional dispatch correlation ID")
	verdictFlag := fs.String("verdict", "", "optional vote verdict (ACCEPT|CONTEST)")
	blockersFlag := fs.Int("blockers", -1, "optional blocker count (>= 0)")
	sha16Flag := fs.String("sha16", "", "optional Caliber-A sha256_16 digest")
	providerFlag := fs.String("provider", "", "optional explicit provider label")
	asJSON := fs.Bool("json", false, "JSON output")
	if fs.Parse(rest) != nil || fs.NArg() != 0 {
		return errors.New(busUsage)
	}
	kindSet, blockersSet := false, false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "kind" {
			kindSet = true
		} else if f.Name == "blockers" {
			blockersSet = true
		}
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
	var blockersPtr *int
	if blockersSet {
		b := *blockersFlag
		blockersPtr = &b
	} else if verdict == "ACCEPT" {
		zero := 0
		blockersPtr = &zero
	}

	msgSummary := strings.TrimSpace(*summary)
	if msgSummary == "" && verdict != "" {
		bVal := 0
		if blockersPtr != nil {
			bVal = *blockersPtr
		}
		msgSummary = fmt.Sprintf("VERDICT: %s BLOCKERS: %d", verdict, bVal)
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
	rec, err := appendBusRecord(busPath, busRecord{
		Envelope: env, TaskID: strings.TrimSpace(*taskID),
		Verdict: verdict, Blockers: blockersPtr, SHA16: sha16,
		Provider: inferSeatProvider(*dir, sid, fromSeat, *providerFlag),
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(rec)
	}
	extra := ""
	if rec.Verdict != "" {
		bVal := 0
		if rec.Blockers != nil {
			bVal = *rec.Blockers
		}
		extra = fmt.Sprintf(" verdict=%s blockers=%d", rec.Verdict, bVal)
		if rec.SHA16 != "" {
			extra += " sha256_16=" + rec.SHA16
		}
	}
	fmt.Fprintf(os.Stdout, "sent seq=%d id=%s %s -> %s (%s)%s\n", rec.Seq, rec.Envelope.EnvelopeID, rec.Envelope.FromSeat, rec.Envelope.ToSeat, rec.Envelope.Kind, extra)
	return nil
}

func printBusMessages(recs []busRecord) {
	for _, r := range recs {
		fmt.Fprintf(os.Stdout, "[#%d %s] %s -> %s: %s\n", r.Seq, r.Envelope.Kind, r.Envelope.FromSeat, r.Envelope.ToSeat, r.Envelope.Summary)
	}
}

func runBusRead(rest []string) error {
	fs := flag.NewFlagSet("bus read", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("state-dir", "", "private state dir")
	session := fs.String("session", "", "bus session ID")
	forSeat := fs.String("for", os.Getenv("TONGTOU_SEAT"), "filter recipient seat")
	after := fs.Int("after", 0, "sequence cursor")
	taskID := fs.String("task-id", "", "optional correlation task ID filter")
	asJSON := fs.Bool("json", false, "JSON output")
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
	printBusMessages(recs)
	return nil
}

func runBusWait(rest []string) error {
	fs := flag.NewFlagSet("bus wait", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("state-dir", "", "private state dir")
	session := fs.String("session", "", "bus session ID")
	forSeat := fs.String("for", os.Getenv("TONGTOU_SEAT"), "recipient seat or comma-separated required sender seats")
	requireFrom := fs.String("require-from", "", "comma-separated sender seats that must all reply")
	taskID := fs.String("task-id", "", "optional correlation task ID filter")
	after := fs.Int("after", 0, "sequence cursor")
	cursor := fs.String("cursor", "", "named persistent cursor")
	fromTail := fs.Bool("from-tail", false, "start from current tail when --after is omitted")
	timeout := fs.Duration("timeout", 120*time.Second, "max wait duration")
	asJSON := fs.Bool("json", false, "JSON output")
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
	startAfter, err := resolveWaitStartAfter(busPath, cursorPath, *after, afterSet, *fromTail)
	if err != nil {
		return err
	}

	forSeats, reqSeats := parseSeatCSV(*forSeat), parseSeatCSV(*requireFrom)
	tid := strings.TrimSpace(*taskID)
	multiMode := len(reqSeats) > 0 || len(forSeats) > 1
	requiredSenders, recipientFilter, singleTarget := reqSeats, "", ""
	if multiMode {
		if len(requiredSenders) == 0 {
			requiredSenders = forSeats
		} else if len(forSeats) == 1 && forSeats[0] != "*" && !strings.EqualFold(forSeats[0], "all") {
			recipientFilter = forSeats[0]
		}
	} else if len(forSeats) == 1 && forSeats[0] != "*" && !strings.EqualFold(forSeats[0], "all") {
		singleTarget = forSeats[0]
	}

	deadline := time.Now().Add(min(10*time.Minute, max(100*time.Millisecond, *timeout)))
	for {
		if multiMode {
			recs, maxSeq, rerr := readBusRecords(busPath, "", startAfter)
			if rerr != nil {
				return rerr
			}
			matched, received, missing := evalMultiSeatWait(recs, requiredSenders, recipientFilter, tid)
			if len(missing) == 0 {
				if cursorPath != "" && len(matched) > 0 {
					_ = writeBusCursor(cursorPath, matched[len(matched)-1].Seq)
				}
				if *asJSON {
					return json.NewEncoder(os.Stdout).Encode(map[string]any{"latest_seq": maxSeq, "received": received, "missing": missing, "messages": matched})
				}
				printBusMessages(matched)
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("WAIT_TIMEOUT: received=%v missing=%v", received, missing)
			}
		} else {
			recs, maxSeq, rerr := readBusRecords(busPath, singleTarget, startAfter)
			if rerr != nil {
				return rerr
			}
			var incoming []busRecord
			for _, r := range recs {
				if (singleTarget == "" || r.Envelope.FromSeat != singleTarget) && busRecordMatchesTask(r, tid) {
					incoming = append(incoming, r)
				}
			}
			if len(incoming) > 0 {
				if cursorPath != "" {
					_ = writeBusCursor(cursorPath, incoming[len(incoming)-1].Seq)
				}
				if *asJSON {
					return json.NewEncoder(os.Stdout).Encode(map[string]any{"latest_seq": maxSeq, "messages": incoming})
				}
				printBusMessages(incoming)
				return nil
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

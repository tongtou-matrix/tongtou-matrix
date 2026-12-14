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

const busUsage = `usage: tongtou bus <send|read|wait|seal|status> [options]
Native pure-Go multi-directional protocol.Envelope bus for terminal 3-pane collaboration:
  tongtou bus send   [--session SID] [--from SEAT] [--to *|SEAT] [--kind proposal|critique|verdict|vote|handoff] --summary TEXT
  tongtou bus read   [--session SID] [--for SEAT] [--after SEQ] [--json]
  tongtou bus wait   [--session SID] [--for SEAT] [--after SEQ] [--timeout 120s] [--json]
  tongtou bus seal       [--session SID] [--from lead] --file PATH [--broadcast]
  tongtou bus status     [--session SID] [--json]
  tongtou bus quota-line --seat <codex|grok|agy|...> [--tmux]
Defaults --session to $TONGTOU_BUS_SESSION and --from/--for to $TONGTOU_SEAT.`

type busRecord struct {
	Seq      int               `json:"seq"`
	Envelope protocol.Envelope `json:"envelope"`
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
	sc := bufio.NewScanner(io.LimitReader(f, 8<<20))
	sc.Buffer(make([]byte, 64<<10), 512<<10)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec busRecord
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if rec.Seq > maxSeq {
			maxSeq = rec.Seq
		}
		if rec.Seq <= afterSeq {
			continue
		}
		if forSeat != "" && rec.Envelope.ToSeat != "*" && rec.Envelope.ToSeat != forSeat && rec.Envelope.FromSeat != forSeat {
			continue
		}
		out = append(out, rec)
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

func appendBusEnvelope(busPath string, env protocol.Envelope) (busRecord, error) {
	cleanSum := redact.RedactCrashText(env.Summary)
	env.Summary = sanitizeEnvelopeSummary(cleanSum)
	if err := env.Validate(); err != nil {
		return busRecord{}, fmt.Errorf("invalid protocol envelope: %w", err)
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
	rec := busRecord{Seq: maxSeq + 1, Envelope: env}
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

func runBus(args []string) error {
	if len(args) == 0 || isHelpArg(args) {
		if len(args) == 0 {
			return errors.New(busUsage)
		}
		fmt.Fprintln(os.Stdout, busUsage)
		return nil
	}
	sub := args[0]
	rest := args[1:]
	if isHelpArg(rest) {
		fmt.Fprintln(os.Stdout, busUsage)
		return nil
	}

	switch sub {
	case "send":
		fs := flag.NewFlagSet("bus send", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("state-dir", "", "private state dir")
		session := fs.String("session", "", "bus session ID")
		from := fs.String("from", os.Getenv("TONGTOU_SEAT"), "sender seat")
		to := fs.String("to", "*", "recipient seat or *")
		stage := fs.String("stage", "collab", "stage ID")
		kind := fs.String("kind", "proposal", "envelope kind")
		summary := fs.String("summary", "", "message summary")
		asJSON := fs.Bool("json", false, "JSON output")
		if fs.Parse(rest) != nil || fs.NArg() != 0 || strings.TrimSpace(*from) == "" || strings.TrimSpace(*summary) == "" {
			return errors.New(busUsage)
		}
		busPath, err := resolveBusFile(*dir, *session)
		if err != nil {
			return err
		}
		sid := *session
		if sid == "" {
			sid = os.Getenv("TONGTOU_BUS_SESSION")
		}
		env, ok := mintBusEnvelope(sid, *stage, strings.TrimSpace(*from), strings.TrimSpace(*to), strings.TrimSpace(*kind), *summary)
		if !ok {
			return errors.New("envelope rejected by pkg/protocol validation")
		}
		rec, err := appendBusEnvelope(busPath, env)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(rec)
		}
		fmt.Fprintf(os.Stdout, "sent seq=%d id=%s %s -> %s (%s)\n", rec.Seq, rec.Envelope.EnvelopeID, rec.Envelope.FromSeat, rec.Envelope.ToSeat, rec.Envelope.Kind)
		return nil

	case "read":
		fs := flag.NewFlagSet("bus read", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("state-dir", "", "private state dir")
		session := fs.String("session", "", "bus session ID")
		forSeat := fs.String("for", os.Getenv("TONGTOU_SEAT"), "filter recipient seat")
		after := fs.Int("after", 0, "sequence cursor")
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
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{"latest_seq": maxSeq, "messages": recs})
		}
		for _, r := range recs {
			fmt.Fprintf(os.Stdout, "[#%d %s] %s -> %s: %s\n", r.Seq, r.Envelope.Kind, r.Envelope.FromSeat, r.Envelope.ToSeat, r.Envelope.Summary)
		}
		return nil

	case "wait":
		fs := flag.NewFlagSet("bus wait", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("state-dir", "", "private state dir")
		session := fs.String("session", "", "bus session ID")
		forSeat := fs.String("for", os.Getenv("TONGTOU_SEAT"), "recipient seat")
		after := fs.Int("after", 0, "sequence cursor")
		timeout := fs.Duration("timeout", 120*time.Second, "max wait duration")
		asJSON := fs.Bool("json", false, "JSON output")
		if fs.Parse(rest) != nil || fs.NArg() != 0 {
			return errors.New(busUsage)
		}
		busPath, err := resolveBusFile(*dir, *session)
		if err != nil {
			return err
		}
		deadline := time.Now().Add(min(10*time.Minute, max(200*time.Millisecond, *timeout)))
		target := strings.TrimSpace(*forSeat)
		for {
			recs, maxSeq, err := readBusRecords(busPath, target, *after)
			if err != nil {
				return err
			}
			// Wake up only on messages sent BY other seats (not self echoes)
			var incoming []busRecord
			for _, r := range recs {
				if target == "" || r.Envelope.FromSeat != target {
					incoming = append(incoming, r)
				}
			}
			if len(incoming) > 0 {
				if *asJSON {
					return json.NewEncoder(os.Stdout).Encode(map[string]any{"latest_seq": maxSeq, "messages": incoming})
				}
				for _, r := range incoming {
					fmt.Fprintf(os.Stdout, "[#%d %s] %s -> %s: %s\n", r.Seq, r.Envelope.Kind, r.Envelope.FromSeat, r.Envelope.ToSeat, r.Envelope.Summary)
				}
				return nil
			}
			if time.Now().After(deadline) {
				return errors.New("bus wait timeout: no new peer messages")
			}
			time.Sleep(220 * time.Millisecond)
		}

	case "seal":
		fs := flag.NewFlagSet("bus seal", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("state-dir", "", "private state dir")
		session := fs.String("session", "", "bus session ID")
		from := fs.String("from", "lead", "chair seat")
		file := fs.String("file", "", "synthesis markdown file")
		broadcast := fs.Bool("broadcast", false, "broadcast verdict envelope on bus")
		asJSON := fs.Bool("json", false, "JSON output")
		if fs.Parse(rest) != nil || fs.NArg() != 0 || *file == "" {
			return errors.New(busUsage)
		}
		raw, err := readPrompt(*file)
		if err != nil {
			return errors.New("cannot read synthesis file")
		}
		sha16, evasions := sealCaliberASynthesis("bus-verdict", raw)
		if *broadcast {
			busPath, berr := resolveBusFile(*dir, *session)
			if berr != nil {
				return berr
			}
			sid := *session
			if sid == "" {
				sid = os.Getenv("TONGTOU_BUS_SESSION")
			}
			if env, ok := mintBusEnvelope(sid, "verdict", *from, "*", "verdict", "sha256_16="+sha16+" "+raw); ok {
				_, _ = appendBusEnvelope(busPath, env)
			}
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"sha256_16":     sha16,
				"declared_path": "/tongtou/verdict/bus-verdict.md",
				"evasions":      evasions,
				"clean":         len(evasions) == 0,
			})
		}
		fmt.Fprintf(os.Stdout, "sha256_16: %s (declared_path=/tongtou/verdict/bus-verdict.md, evasions=%d)\n", sha16, len(evasions))
		return nil

	case "status":
		fs := flag.NewFlagSet("bus status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("state-dir", "", "private state dir")
		session := fs.String("session", "", "bus session ID")
		asJSON := fs.Bool("json", false, "JSON output")
		if fs.Parse(rest) != nil || fs.NArg() != 0 {
			return errors.New(busUsage)
		}
		busPath, err := resolveBusFile(*dir, *session)
		if err != nil {
			return err
		}
		recs, maxSeq, err := readBusRecords(busPath, "", 0)
		if err != nil {
			return err
		}
		seats := map[string]bool{}
		for _, r := range recs {
			seats[r.Envelope.FromSeat] = true
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{"messages": len(recs), "latest_seq": maxSeq, "active_seats": len(seats)})
		}
		fmt.Fprintf(os.Stdout, "Bus messages: %d (active seats: %d)\n", len(recs), len(seats))
		return nil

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

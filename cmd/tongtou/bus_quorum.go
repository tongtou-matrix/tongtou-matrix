package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var (
	validBusSHA16Re   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	validBusCursorRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,47}$`)
	summaryVerdictRe  = regexp.MustCompile(`(?i)\bverdict\s*[:=]\s*(ACCEPT|CONTEST)\b`)
	summaryBlockersRe = regexp.MustCompile(`(?i)\bblockers\s*[:=]\s*([0-9]+)\b`)
	summarySHA16Re    = regexp.MustCompile(`(?i)\bsha256_16\s*[:=]\s*([0-9a-f]{16})\b`)
)

type busRecord struct {
	Seq      int               `json:"seq"`
	Envelope protocol.Envelope `json:"envelope"`
	TaskID   string            `json:"task_id,omitempty"`
	Verdict  string            `json:"verdict,omitempty"`
	Blockers *int              `json:"blockers,omitempty"`
	SHA16    string            `json:"sha256_16,omitempty"`
	Provider string            `json:"provider,omitempty"`
}

type busVoteSummary struct {
	Seat     string `json:"seat"`
	Seq      int    `json:"seq"`
	Verdict  string `json:"verdict"`
	Blockers int    `json:"blockers"`
	SHA16    string `json:"sha256_16,omitempty"`
	Provider string `json:"provider,omitempty"`
}

type busStatusSummary struct {
	Messages     int                       `json:"messages"`
	LatestSeq    int                       `json:"latest_seq"`
	ActiveSeats  int                       `json:"active_seats"`
	LatestSHA16  string                    `json:"latest_sha256_16,omitempty"`
	LatestVotes  map[string]busVoteSummary `json:"latest_votes"`
	SortedVoters []string                  `json:"-"`
}

type busQuorumEval struct {
	VotesChecked      bool     `json:"votes_checked"`
	ConsensusVerified bool     `json:"consensus_verified"`
	MissingVoters     []string `json:"missing_voters"`
	ContestingVoters  []string `json:"contesting_voters"`
	StaleVoters       []string `json:"stale_voters,omitempty"`
	Providers         []string `json:"providers,omitempty"`
}

func normalizeBusRecipient(to string) string {
	t := strings.TrimSpace(to)
	if t == "" || strings.EqualFold(t, "all") {
		return "*"
	}
	return t
}

func parseSeatCSV(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		if seat := strings.TrimSpace(part); seat != "" && !seen[seat] {
			seen[seat] = true
			out = append(out, seat)
		}
	}
	return out
}

func hasBusControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func normalizeBusVerdict(raw string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" || v == "ACCEPT" || v == "CONTEST" {
		return v, nil
	}
	return "", fmt.Errorf("invalid --verdict %q (must be ACCEPT or CONTEST)", raw)
}

func normalizeBusSHA16(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || validBusSHA16Re.MatchString(s) {
		return s, nil
	}
	return "", fmt.Errorf("invalid --sha16 %q (must be 16 hex characters)", raw)
}

func inferSeatProvider(stateDir, session, seat, explicit string) string {
	if p := strings.ToLower(strings.TrimSpace(explicit)); p != "" {
		return p
	}
	s := strings.ToLower(strings.TrimSpace(seat))
	if session != "" {
		if m, err := loadTrioManifestFromState(stateDir, session); err == nil {
			for _, pane := range m.Panes {
				if strings.EqualFold(pane.Role, s) || strings.EqualFold(pane.CLI, s) {
					if prov := strings.ToLower(strings.TrimSpace(pane.Provider)); prov != "" {
						return prov
					}
				}
			}
		}
	}
	switch {
	case s == "agy" || s == "gemini" || strings.HasPrefix(s, "gemini"):
		return "google"
	case s == "grok" || strings.HasPrefix(s, "grok"):
		return "xai"
	case s == "codex" || s == "openai" || strings.HasPrefix(s, "gpt"):
		return "openai"
	case s == "claude" || s == "blade" || s == "anthropic":
		return "anthropic"
	case s == "qwen" || strings.HasPrefix(s, "qwen"):
		return "qwen"
	case s == "kimi" || strings.HasPrefix(s, "kimi"):
		return "kimi"
	case s == "deepseek" || strings.HasPrefix(s, "deepseek"):
		return "deepseek"
	default:
		return ""
	}
}

func busRecordMatchesTask(rec busRecord, taskID string) bool {
	return taskID == "" || rec.TaskID == taskID || rec.Envelope.TaskID == taskID
}

func isVoteRecord(rec busRecord) bool {
	return rec.Envelope.Kind == "vote" || strings.TrimSpace(rec.Verdict) != ""
}

func extractRecordVoteMeta(rec busRecord) (verdict string, blockers int, hasBlockers bool, sha16 string) {
	verdict = strings.ToUpper(strings.TrimSpace(rec.Verdict))
	if rec.Blockers != nil {
		blockers, hasBlockers = *rec.Blockers, true
	}
	sha16 = strings.ToLower(strings.TrimSpace(rec.SHA16))
	sum := rec.Envelope.Summary
	if verdict == "" {
		if m := summaryVerdictRe.FindStringSubmatch(sum); len(m) == 2 {
			verdict = strings.ToUpper(m[1])
		}
	}
	if !hasBlockers {
		if m := summaryBlockersRe.FindStringSubmatch(sum); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
				blockers, hasBlockers = n, true
			}
		}
	}
	if sha16 == "" {
		if m := summarySHA16Re.FindStringSubmatch(sum); len(m) == 2 {
			sha16 = strings.ToLower(m[1])
		}
	}
	return verdict, blockers, hasBlockers, sha16
}

func resolveBusCursorFile(busPath, cursorName string) (string, error) {
	name := strings.TrimSpace(cursorName)
	if !validBusCursorRe.MatchString(name) {
		return "", fmt.Errorf("invalid --cursor name %q", cursorName)
	}
	return strings.TrimSuffix(busPath, ".jsonl") + ".cursor." + name, nil
}

func readBusCursor(cursorPath string) (int, bool, error) {
	raw, err := os.ReadFile(cursorPath)
	if os.IsNotExist(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n < 0 {
		return 0, false, fmt.Errorf("corrupt bus cursor file: %s", filepath.Base(cursorPath))
	}
	return n, true, nil
}

func writeBusCursor(cursorPath string, seq int) error {
	tmp := cursorPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(seq)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, cursorPath)
}

func evaluateBusSealQuorum(recs []busRecord, sha16 string, requiredVoters []string, requireCrossVendor bool, stateDir, session string) (busQuorumEval, error) {
	eval := busQuorumEval{
		VotesChecked:     len(requiredVoters) > 0,
		MissingVoters:    []string{},
		ContestingVoters: []string{},
		StaleVoters:      []string{},
		Providers:        []string{},
	}
	if len(requiredVoters) == 0 {
		if requireCrossVendor {
			return eval, errors.New("ERR_QUORUM_UNMET: --require-cross-vendor requires --require-votes")
		}
		return eval, nil
	}
	latestBySeat := map[string]busRecord{}
	for _, r := range recs {
		if !isVoteRecord(r) {
			continue
		}
		if prev, ok := latestBySeat[r.Envelope.FromSeat]; !ok || r.Seq >= prev.Seq {
			latestBySeat[r.Envelope.FromSeat] = r
		}
	}
	providerSet := map[string]bool{}
	var unknownProviders []string
	for _, seat := range requiredVoters {
		rec, ok := latestBySeat[seat]
		if !ok {
			eval.MissingVoters = append(eval.MissingVoters, seat)
			continue
		}
		verdict, blockers, hasBlockers, voteSHA := extractRecordVoteMeta(rec)
		if voteSHA != sha16 {
			eval.StaleVoters = append(eval.StaleVoters, seat)
			eval.MissingVoters = append(eval.MissingVoters, seat)
			continue
		}
		if verdict != "ACCEPT" || !hasBlockers || blockers > 0 {
			eval.ContestingVoters = append(eval.ContestingVoters, seat)
			continue
		}
		if prov := inferSeatProvider(stateDir, session, seat, rec.Provider); prov != "" {
			providerSet[prov] = true
		} else {
			unknownProviders = append(unknownProviders, seat)
		}
	}
	for p := range providerSet {
		eval.Providers = append(eval.Providers, p)
	}
	sort.Strings(eval.Providers)
	if len(eval.MissingVoters) > 0 || len(eval.ContestingVoters) > 0 {
		var parts []string
		if len(eval.MissingVoters) > 0 {
			parts = append(parts, fmt.Sprintf("missing=%v", eval.MissingVoters))
		}
		if len(eval.StaleVoters) > 0 {
			parts = append(parts, fmt.Sprintf("stale_sha16=%v", eval.StaleVoters))
		}
		if len(eval.ContestingVoters) > 0 {
			parts = append(parts, fmt.Sprintf("contesting=%v", eval.ContestingVoters))
		}
		return eval, fmt.Errorf("ERR_QUORUM_UNMET: unanimous ACCEPT (blockers=0, sha256_16=%s) not met (%s)", sha16, strings.Join(parts, ", "))
	}
	if requireCrossVendor {
		if len(unknownProviders) > 0 {
			return eval, fmt.Errorf("ERR_CROSS_VENDOR_REQUIRED: unknown provider for voter(s) %v", unknownProviders)
		}
		if len(eval.Providers) < 2 {
			return eval, fmt.Errorf("ERR_CROSS_VENDOR_REQUIRED: need >=2 distinct voter providers, got %v", eval.Providers)
		}
	}
	eval.ConsensusVerified = true
	return eval, nil
}

func summarizeBusStatus(recs []busRecord, maxSeq int) busStatusSummary {
	seats := map[string]bool{}
	votes := map[string]busVoteSummary{}
	latestSHA := ""
	for _, r := range recs {
		seats[r.Envelope.FromSeat] = true
		verdict, blockers, hasBlockers, sha16 := extractRecordVoteMeta(r)
		if sha16 != "" {
			latestSHA = sha16
		}
		if isVoteRecord(r) {
			b := blockers
			if !hasBlockers {
				b = -1
			}
			if verdict == "" {
				verdict = "UNPARSED"
			}
			if prev, ok := votes[r.Envelope.FromSeat]; !ok || r.Seq >= prev.Seq {
				votes[r.Envelope.FromSeat] = busVoteSummary{
					Seat: r.Envelope.FromSeat, Seq: r.Seq, Verdict: verdict,
					Blockers: b, SHA16: sha16, Provider: r.Provider,
				}
			}
		}
	}
	sortedVoters := make([]string, 0, len(votes))
	for s := range votes {
		sortedVoters = append(sortedVoters, s)
	}
	sort.Strings(sortedVoters)
	return busStatusSummary{
		Messages: len(recs), LatestSeq: maxSeq, ActiveSeats: len(seats),
		LatestSHA16: latestSHA, LatestVotes: votes, SortedVoters: sortedVoters,
	}
}

func runBusSeal(rest []string) error {
	fs := flag.NewFlagSet("bus seal", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("state-dir", "", "private state dir")
	session := fs.String("session", "", "bus session ID")
	from := fs.String("from", "lead", "chair seat")
	file := fs.String("file", "", "synthesis markdown file")
	broadcast := fs.Bool("broadcast", false, "broadcast verdict envelope on bus")
	requireVotes := fs.String("require-votes", "", "comma-separated voter seats")
	requireCrossVendor := fs.Bool("require-cross-vendor", false, "require >=2 distinct voter providers")
	asJSON := fs.Bool("json", false, "JSON output")
	if fs.Parse(rest) != nil || fs.NArg() != 0 || *file == "" {
		return errors.New(busUsage)
	}
	raw, err := readPrompt(*file)
	if err != nil {
		return errors.New("cannot read synthesis file")
	}
	if strings.TrimSpace(raw) == "" {
		return errors.New("ERR_EMPTY_SYNTHESIS: synthesis file is empty or whitespace-only")
	}
	sha16, evasions := sealCaliberASynthesis("bus-verdict", raw)
	if evasions == nil {
		evasions = []string{}
	}
	eval := busQuorumEval{
		MissingVoters: []string{}, ContestingVoters: []string{},
		StaleVoters: []string{}, Providers: []string{},
	}
	emitJSON := func() {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"digest_sha256_16": sha16, "sha256_16": sha16,
			"declared_path": "/tongtou/verdict/bus-verdict.md",
			"evasions":      evasions, "evasions_count": len(evasions), "clean": len(evasions) == 0,
			"votes_checked": eval.VotesChecked, "consensus_verified": eval.ConsensusVerified,
			"missing_voters": eval.MissingVoters, "contesting_voters": eval.ContestingVoters,
			"stale_voters": eval.StaleVoters, "providers": eval.Providers,
		})
	}
	if len(evasions) > 0 {
		if *asJSON {
			emitJSON()
		}
		return fmt.Errorf("ERR_EVASION_DETECTED: synthesis contains %d evasion phrase(s): %s", len(evasions), strings.Join(evasions, ", "))
	}
	requiredVoters := parseSeatCSV(*requireVotes)
	if len(requiredVoters) > 0 || *requireCrossVendor {
		var recs []busRecord
		sid := resolveBusSessionID(*session)
		if len(requiredVoters) > 0 {
			busPath, berr := resolveBusFile(*dir, *session)
			if berr != nil {
				return berr
			}
			recs, _, berr = readBusRecords(busPath, "", 0)
			if berr != nil {
				return berr
			}
		}
		var qerr error
		eval, qerr = evaluateBusSealQuorum(recs, sha16, requiredVoters, *requireCrossVendor, *dir, sid)
		if qerr != nil {
			if *asJSON {
				emitJSON()
			}
			return qerr
		}
	}
	if *broadcast {
		busPath, berr := resolveBusFile(*dir, *session)
		if berr != nil {
			return berr
		}
		sid := resolveBusSessionID(*session)
		env, ok := mintBusEnvelope(sid, "verdict", strings.TrimSpace(*from), "*", "verdict", "sha256_16="+sha16+" "+raw)
		if !ok {
			return errors.New("verdict envelope rejected by pkg/protocol validation")
		}
		if _, aerr := appendBusRecord(busPath, busRecord{
			Envelope: env, SHA16: sha16, Provider: inferSeatProvider(*dir, sid, strings.TrimSpace(*from), ""),
		}); aerr != nil {
			return fmt.Errorf("failed to broadcast sealed verdict: %w", aerr)
		}
	}
	if *asJSON {
		emitJSON()
		return nil
	}
	fmt.Fprintf(os.Stdout, "digest_sha256_16=%s evasions_count=%d votes_checked=%t consensus_verified=%t missing_voters=%v contesting_voters=%v (declared_path=/tongtou/verdict/bus-verdict.md)\n",
		sha16, len(evasions), eval.VotesChecked, eval.ConsensusVerified, eval.MissingVoters, eval.ContestingVoters)
	return nil
}

func resolveWaitStartAfter(busPath, cursorPath string, after int, afterSet, fromTail bool) (int, error) {
	if afterSet {
		return after, nil
	}
	if cursorPath != "" {
		saved, ok, err := readBusCursor(cursorPath)
		if err != nil {
			return 0, err
		}
		if ok {
			return saved, nil
		}
	}
	if fromTail {
		_, curMax, err := readBusRecords(busPath, "", 0)
		return curMax, err
	}
	return 0, nil
}

func evalMultiSeatWait(recs []busRecord, required []string, recipientFilter, taskID string) (matched []busRecord, received, missing []string) {
	reqSet, seen := map[string]bool{}, map[string]bool{}
	for _, s := range required {
		reqSet[s] = true
	}
	for _, r := range recs {
		if !busRecordMatchesTask(r, taskID) {
			continue
		}
		if recipientFilter != "" && r.Envelope.ToSeat != "*" && r.Envelope.ToSeat != recipientFilter {
			continue
		}
		if reqSet[r.Envelope.FromSeat] {
			seen[r.Envelope.FromSeat] = true
			matched = append(matched, r)
		}
	}
	for _, s := range required {
		if seen[s] {
			received = append(received, s)
		} else {
			missing = append(missing, s)
		}
	}
	return matched, received, missing
}

func runBusStatus(rest []string) error {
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
	st := summarizeBusStatus(recs, maxSeq)
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(st)
	}
	shaLabel := st.LatestSHA16
	if shaLabel == "" {
		shaLabel = "none"
	}
	fmt.Fprintf(os.Stdout, "Bus messages: %d (latest_seq: %d, active seats: %d, latest_sha256_16: %s)\n", st.Messages, st.LatestSeq, st.ActiveSeats, shaLabel)
	for _, seat := range st.SortedVoters {
		v := st.LatestVotes[seat]
		fmt.Fprintf(os.Stdout, "  vote %s: verdict=%s blockers=%d sha256_16=%s provider=%s (seq=#%d)\n",
			v.Seat, v.Verdict, v.Blockers, v.SHA16, v.Provider, v.Seq)
	}
	return nil
}

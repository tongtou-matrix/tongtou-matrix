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
	"time"
	"unicode"

	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

var (
	validBusSHA16Re   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	validBusCursorRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,47}$`)
	summaryVerdictRe  = regexp.MustCompile(`(?i)\bverdict\s*[:=]\s*(ACCEPT|CONTEST)\b`)
	summaryBlockersRe = regexp.MustCompile(`(?i)\bblockers\s*[:=]\s*([+-]?[0-9]+)\b`)
	summarySHA16Re    = regexp.MustCompile(`(?i)\bsha256_16\s*[:=]\s*([0-9a-f]{16})\b`)
	seatProviderHints = map[string]string{
		"agy": "google", "gemini": "google", "grok": "xai",
		"codex": "openai", "openai": "openai", "gpt": "openai",
		"claude": "anthropic", "blade": "anthropic", "anthropic": "anthropic",
		"qwen": "qwen", "kimi": "kimi", "deepseek": "deepseek",
	}
)

type busRecord struct {
	Seq               int               `json:"seq"`
	Envelope          protocol.Envelope `json:"envelope"`
	TaskID            string            `json:"task_id,omitempty"`
	Verdict           string            `json:"verdict,omitempty"`
	Blockers          *int              `json:"blockers,omitempty"`
	SHA16             string            `json:"sha256_16,omitempty"`
	Provider          string            `json:"provider,omitempty"`
	VotesChecked      bool              `json:"votes_checked,omitempty"`
	ConsensusVerified bool              `json:"consensus_verified,omitempty"`
	Voters            []string          `json:"voters,omitempty"`
	VoteSeqs          map[string]int    `json:"vote_seqs,omitempty"`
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
	VotesChecked      bool           `json:"votes_checked"`
	ConsensusVerified bool           `json:"consensus_verified"`
	MissingVoters     []string       `json:"missing_voters"`
	ContestingVoters  []string       `json:"contesting_voters"`
	StaleVoters       []string       `json:"stale_voters,omitempty"`
	Voters            []string       `json:"voters,omitempty"`
	VoteSeqs          map[string]int `json:"vote_seqs,omitempty"`
	Providers         []string       `json:"providers,omitempty"`
}

func normalizeBusRecipient(to string) string {
	if t := strings.TrimSpace(to); t != "" && !strings.EqualFold(t, "all") {
		return t
	}
	return "*"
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

func parseKindCSV(raw string) map[string]bool {
	out := map[string]bool{}
	for _, p := range parseSeatCSV(raw) {
		out[strings.ToLower(p)] = true
	}
	return out
}

func isAllowedWaitKind(kind string, allowed map[string]bool, multiReply bool) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	if len(allowed) > 0 {
		return allowed[k]
	}
	return !multiReply || k == "critique" || k == "vote" || k == "proposal" || k == "verdict" || k == "reply"
}

func hasBusControlChar(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

func normalizeBusVerdict(raw string) (string, error) {
	if v := strings.ToUpper(strings.TrimSpace(raw)); v == "" || v == "ACCEPT" || v == "CONTEST" {
		return v, nil
	}
	return "", fmt.Errorf("invalid --verdict %q (must be ACCEPT or CONTEST)", raw)
}

func normalizeBusSHA16(raw string) (string, error) {
	if s := strings.ToLower(strings.TrimSpace(raw)); s == "" || validBusSHA16Re.MatchString(s) {
		return s, nil
	}
	return "", fmt.Errorf("invalid --sha16 %q (must be 16 hex characters)", raw)
}

func resolveVerifiedSeatProvider(stateDir, session, seat, explicit string) (provider string, conflict, fromManifest bool) {
	exp, s := strings.ToLower(strings.TrimSpace(explicit)), strings.ToLower(strings.TrimSpace(seat))
	if session != "" {
		if m, err := loadTrioManifestFromState(stateDir, session); err == nil {
			for _, pane := range m.Panes {
				if (strings.EqualFold(pane.Role, s) || strings.EqualFold(pane.CLI, s)) && strings.TrimSpace(pane.Provider) != "" {
					mProv := strings.ToLower(strings.TrimSpace(pane.Provider))
					return mProv, exp != "" && exp != mProv, true
				}
			}
		}
	}
	if exp != "" {
		return exp, false, false
	}
	for prefix, p := range seatProviderHints {
		if s == prefix || strings.HasPrefix(s, prefix) {
			return p, false, false
		}
	}
	return "", false, false
}

func inferSeatProvider(stateDir, session, seat, explicit string) string {
	prov, _, _ := resolveVerifiedSeatProvider(stateDir, session, seat, explicit)
	return prov
}

func busRecordMatchesTask(rec busRecord, taskID string) bool {
	return taskID == "" || rec.TaskID == taskID
}
func isVoteRecord(rec busRecord) bool { return rec.Envelope.Kind == "vote" }

func extractStructuredVote(rec busRecord) (verdict string, blockers int, hasBlockers bool, sha16, conflict string) {
	if !isVoteRecord(rec) {
		return "", 0, false, "", "non-vote record"
	}
	if v := strings.ToUpper(strings.TrimSpace(rec.Verdict)); v == "ACCEPT" || v == "CONTEST" {
		verdict = v
	}
	if rec.Blockers != nil && *rec.Blockers >= 0 {
		blockers, hasBlockers = *rec.Blockers, true
	}
	sha16 = strings.ToLower(strings.TrimSpace(rec.SHA16))
	sum := rec.Envelope.Summary
	for _, m := range summaryVerdictRe.FindAllStringSubmatch(sum, -1) {
		if verdict != "" && strings.ToUpper(m[1]) != verdict {
			conflict = "conflicting verdict in summary"
		}
	}
	for _, m := range summaryBlockersRe.FindAllStringSubmatch(sum, -1) {
		if n, err := strconv.Atoi(m[1]); err != nil || n < 0 || (hasBlockers && n != blockers) {
			conflict = "conflicting blockers in summary"
		}
	}
	for _, m := range summarySHA16Re.FindAllStringSubmatch(sum, -1) {
		if sha16 != "" && strings.ToLower(m[1]) != sha16 {
			conflict = "conflicting sha256_16 in summary"
		}
	}
	return verdict, blockers, hasBlockers, sha16, conflict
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

func evaluateBusSealQuorum(recs []busRecord, sha16, taskID string, requiredVoters []string, requireCrossVendor bool, stateDir, session string) (busQuorumEval, error) {
	eval := busQuorumEval{
		VotesChecked: len(requiredVoters) > 0, MissingVoters: []string{}, ContestingVoters: []string{},
		StaleVoters: []string{}, Voters: []string{}, VoteSeqs: map[string]int{}, Providers: []string{},
	}
	if len(requiredVoters) == 0 {
		if requireCrossVendor {
			return eval, errors.New("ERR_QUORUM_UNMET: --require-cross-vendor requires --require-votes")
		}
		return eval, nil
	}
	latestBySeat := map[string]busRecord{}
	for _, r := range recs {
		if isVoteRecord(r) && busRecordMatchesTask(r, taskID) {
			if prev, ok := latestBySeat[r.Envelope.FromSeat]; !ok || r.Seq >= prev.Seq {
				latestBySeat[r.Envelope.FromSeat] = r
			}
		}
	}
	providerSet := map[string]bool{}
	var unknownProviders, conflictProviders []string
	for _, seat := range requiredVoters {
		rec, ok := latestBySeat[seat]
		if !ok {
			eval.MissingVoters = append(eval.MissingVoters, seat)
			continue
		}
		verdict, blockers, hasBlockers, voteSHA, conflict := extractStructuredVote(rec)
		if voteSHA != sha16 {
			eval.StaleVoters, eval.MissingVoters = append(eval.StaleVoters, seat), append(eval.MissingVoters, seat)
			continue
		}
		if conflict != "" || verdict != "ACCEPT" || !hasBlockers || blockers != 0 {
			eval.ContestingVoters = append(eval.ContestingVoters, seat)
			continue
		}
		eval.Voters, eval.VoteSeqs[seat] = append(eval.Voters, seat), rec.Seq
		if prov, pConflict, _ := resolveVerifiedSeatProvider(stateDir, session, seat, rec.Provider); pConflict {
			conflictProviders = append(conflictProviders, seat)
		} else if prov != "" {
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
		return eval, fmt.Errorf("ERR_QUORUM_UNMET: unanimous ACCEPT (blockers=0, sha256_16=%s) not met (missing=%v, stale_sha16=%v, contesting=%v)", sha16, eval.MissingVoters, eval.StaleVoters, eval.ContestingVoters)
	}
	if len(conflictProviders) > 0 {
		return eval, fmt.Errorf("ERR_CROSS_VENDOR_REQUIRED: provider mismatch with session manifest for voter(s) %v", conflictProviders)
	}
	if requireCrossVendor && (len(unknownProviders) > 0 || len(eval.Providers) < 2) {
		return eval, fmt.Errorf("ERR_CROSS_VENDOR_REQUIRED: need >=2 distinct known voter providers (got=%v unknown=%v)", eval.Providers, unknownProviders)
	}
	eval.ConsensusVerified = true
	return eval, nil
}

func summarizeBusStatus(recs []busRecord, maxSeq int) busStatusSummary {
	seats, votes, latestSHA := map[string]bool{}, map[string]busVoteSummary{}, ""
	for _, r := range recs {
		seats[r.Envelope.FromSeat] = true
		if s := strings.ToLower(strings.TrimSpace(r.SHA16)); s != "" {
			latestSHA = s
		}
		if !isVoteRecord(r) {
			continue
		}
		verdict, blockers, hasBlockers, sha16, conflict := extractStructuredVote(r)
		if sha16 != "" {
			latestSHA = sha16
		}
		if !hasBlockers {
			blockers = -1
		}
		if conflict != "" {
			verdict = "CONFLICTING"
		} else if verdict == "" {
			verdict = "UNPARSED"
		}
		if prev, ok := votes[r.Envelope.FromSeat]; !ok || r.Seq >= prev.Seq {
			votes[r.Envelope.FromSeat] = busVoteSummary{Seat: r.Envelope.FromSeat, Seq: r.Seq, Verdict: verdict, Blockers: blockers, SHA16: sha16, Provider: r.Provider}
		}
	}
	sortedVoters := make([]string, 0, len(votes))
	for s := range votes {
		sortedVoters = append(sortedVoters, s)
	}
	sort.Strings(sortedVoters)
	return busStatusSummary{Messages: len(recs), LatestSeq: maxSeq, ActiveSeats: len(seats), LatestSHA16: latestSHA, LatestVotes: votes, SortedVoters: sortedVoters}
}

func runBusSeal(rest []string) error {
	fs := flag.NewFlagSet("bus seal", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir, session, from := fs.String("state-dir", "", ""), fs.String("session", "", ""), fs.String("from", "lead", "")
	file, taskID := fs.String("file", "", ""), fs.String("task-id", "", "")
	broadcast, requireVotes := fs.Bool("broadcast", false, ""), fs.String("require-votes", "", "")
	requireCrossVendor, asJSON := fs.Bool("require-cross-vendor", false, ""), fs.Bool("json", false, "")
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
		StaleVoters: []string{}, Voters: []string{}, VoteSeqs: map[string]int{}, Providers: []string{},
	}
	emitJSON := func() error {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"digest_sha256_16": sha16, "sha256_16": sha16, "declared_path": "/tongtou/verdict/bus-verdict.md",
			"evasions": evasions, "evasions_count": len(evasions), "clean": len(evasions) == 0,
			"votes_checked": eval.VotesChecked, "consensus_verified": eval.ConsensusVerified,
			"missing_voters": eval.MissingVoters, "contesting_voters": eval.ContestingVoters,
			"stale_voters": eval.StaleVoters, "voters": eval.Voters, "vote_seqs": eval.VoteSeqs, "providers": eval.Providers,
		})
	}
	failOut := func(e error) error {
		if *asJSON {
			_ = emitJSON()
		}
		return e
	}
	if len(evasions) > 0 {
		return failOut(fmt.Errorf("ERR_EVASION_DETECTED: synthesis contains %d evasion phrase(s): %s", len(evasions), strings.Join(evasions, ", ")))
	}
	requiredVoters, tid := parseSeatCSV(*requireVotes), strings.TrimSpace(*taskID)
	if len(requiredVoters) == 0 && *requireCrossVendor {
		return failOut(errors.New("ERR_QUORUM_UNMET: --require-cross-vendor requires --require-votes"))
	}
	if len(requiredVoters) > 0 || *broadcast {
		busPath, berr := resolveBusFile(*dir, *session)
		if berr != nil {
			return berr
		}
		sid := resolveBusSessionID(*session)
		unlock, lerr := acquireBusLock(busPath)
		if lerr != nil {
			return lerr
		}
		defer unlock()
		recs, maxSeq, rerr := readBusRecordsStrict(busPath, "", 0)
		if rerr != nil {
			return rerr
		}
		if len(requiredVoters) > 0 {
			if eval, err = evaluateBusSealQuorum(recs, sha16, tid, requiredVoters, *requireCrossVendor, *dir, sid); err != nil {
				return failOut(err)
			}
		}
		if *broadcast {
			receipt := fmt.Sprintf("sha256_16=%s votes_checked=%t consensus_verified=%t voters=%v vote_seqs=%v %s",
				sha16, eval.VotesChecked, eval.ConsensusVerified, eval.Voters, eval.VoteSeqs, raw)
			env, ok := mintBusEnvelope(sid, "verdict", strings.TrimSpace(*from), "*", "verdict", receipt)
			if !ok {
				return errors.New("verdict envelope rejected by pkg/protocol validation")
			}
			if _, aerr := appendBusRecordLocked(busPath, maxSeq, busRecord{
				Envelope: env, TaskID: tid, SHA16: sha16, Provider: inferSeatProvider(*dir, sid, strings.TrimSpace(*from), ""),
				VotesChecked: eval.VotesChecked, ConsensusVerified: eval.ConsensusVerified, Voters: eval.Voters, VoteSeqs: eval.VoteSeqs,
			}); aerr != nil {
				return fmt.Errorf("failed to broadcast sealed verdict: %w", aerr)
			}
		}
	}
	if *asJSON {
		return emitJSON()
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

func evalMultiSeatWait(recs []busRecord, required []string, recipientFilter, taskID string, allowedKinds map[string]bool) (matched []busRecord, received, missing []string) {
	reqSet, seen := map[string]bool{}, map[string]bool{}
	for _, s := range required {
		reqSet[s] = true
	}
	for _, r := range recs {
		if !busRecordMatchesTask(r, taskID) || !isAllowedWaitKind(r.Envelope.Kind, allowedKinds, true) || !reqSet[r.Envelope.FromSeat] {
			continue
		}
		if (recipientFilter == "*" && r.Envelope.ToSeat != "*") || (recipientFilter != "" && recipientFilter != "*" && r.Envelope.ToSeat != "*" && r.Envelope.ToSeat != recipientFilter) {
			continue
		}
		seen[r.Envelope.FromSeat] = true
		matched = append(matched, r)
	}
	for _, s := range required {
		if seen[s] {
			received = append(received, s)
		} else {
			missing = append(missing, s)
		}
	}
	return
}

func runBusStatus(rest []string) error {
	fs := flag.NewFlagSet("bus status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir, session, asJSON := fs.String("state-dir", "", ""), fs.String("session", "", ""), fs.Bool("json", false, "")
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
	if st.LatestSHA16 == "" {
		st.LatestSHA16 = "none"
	}
	fmt.Fprintf(os.Stdout, "Bus messages: %d (latest_seq: %d, active seats: %d, latest_sha256_16: %s)\n", st.Messages, st.LatestSeq, st.ActiveSeats, st.LatestSHA16)
	for _, seat := range st.SortedVoters {
		v := st.LatestVotes[seat]
		fmt.Fprintf(os.Stdout, "  vote %s: verdict=%s blockers=%d sha256_16=%s provider=%s (seq=#%d)\n", v.Seat, v.Verdict, v.Blockers, v.SHA16, v.Provider, v.Seq)
	}
	return nil
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/internal/observe"
)

type commitRequest struct {
	runInput
	PreviewID string `json:"preview_id"`
	Confirm   bool   `json:"confirm"`
}

func (a *webApp) registerRuns(mux webRoutes) {
	mux.HandleFunc("GET /api/v1/catalog", a.serveCatalog)
	mux.HandleFunc("POST /api/v1/run/preview", a.servePreview)
	mux.HandleFunc("POST /api/v1/run/commit", a.serveCommit)
	mux.HandleFunc("POST /api/v1/run/seal", a.serveRunSeal)
}

func (a *webApp) serveCatalog(w http.ResponseWriter, r *http.Request) {
	snippets, err := a.mcpSnippets()
	if err != nil {
		http.Error(w, "catalog unavailable", 500)
		return
	}
	jsonReply(w, map[string]any{"routes": a.runs.catalog(), "mcp": snippets})
}

func (a *webApp) servePreview(w http.ResponseWriter, r *http.Request) {
	var in runInput
	if !readJSON(w, r, &in) {
		return
	}
	preview, err := a.runs.preview(r.Context(), in)
	if err != nil {
		runError(w, err)
		return
	}
	jsonReply(w, preview)
}

func (a *webApp) serveCommit(w http.ResponseWriter, r *http.Request) {
	var in commitRequest
	if !readJSON(w, r, &in) {
		return
	}
	result, err := a.runs.commit(r.Context(), in.PreviewID, in.Confirm, in.runInput)
	if err != nil {
		runError(w, err)
		return
	}
	jsonReply(w, result)
}

func (a *webApp) serveRunSeal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"run_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		http.Error(w, "run_id required", 400)
		return
	}
	if raw, ok := a.runs.peek(in.ID); ok {
		if err := checkCandidateSealHeterogeneity(a.studio.models(), raw); err != nil {
			runError(w, err)
			return
		}
	}
	result, err := a.runs.seal(in.ID)
	if err != nil {
		if errors.Is(err, errRunConflict) {
			runError(w, err)
		} else {
			sealError(w, err)
		}
		return
	}
	switch v := result.(type) {
	case webPackResult:
		if v.PackID != "" {
			a.studio.setTurnPackID(in.ID, v.PackID)
		}
	case *webPackResult:
		if v != nil && v.PackID != "" {
			a.studio.setTurnPackID(in.ID, v.PackID)
		}
	case map[string]any:
		if pid, _ := v["pack_id"].(string); pid != "" {
			a.studio.setTurnPackID(in.ID, pid)
		}
	}
	jsonReply(w, result)
}

func runError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRunInvalid):
		http.Error(w, errRunInvalid.Error(), 400)
	case errors.Is(err, errRunConflict):
		http.Error(w, errRunConflict.Error(), 409)
	case errors.Is(err, errRunDenied):
		http.Error(w, errRunDenied.Error(), 403)
	case errors.Is(err, adapter.ErrCLISandboxRequired):
		http.Error(w, "CLI routes are discovery-only", 403)
	default:
		http.Error(w, errRunState.Error(), 500)
	}
}

func (a *webApp) recordStreamAuditAndSeal(runID, cleanPrompt, grade string, complete bool, seats []threadSeatTurn) {
	summary := make([]map[string]string, len(seats))
	for i, s := range seats {
		summary[i] = map[string]string{
			"role":          s.Role,
			"route":         s.Route,
			"status":        s.Status,
			"prompt_sha256": digestHex([]byte(cleanPrompt)),
			"output_sha256": digestHex([]byte(s.Output)),
		}
	}
	if payload, err := json.Marshal(summary); err == nil {
		state := "complete"
		if !complete {
			state = "partial"
		}
		rec := observe.TaskRecord{TaskID: runID, StageID: "stream", State: state, LeadSeat: "lead"}
		_, _ = a.state.audit.Append(rec, "studio.stream", "tongtou", string(payload))
	}
	sealDoc := map[string]any{
		"run_id":             runID,
		"independence_grade": grade,
		"complete":           complete,
		"prompt_sha256":      digestHex([]byte(cleanPrompt)),
		"seats":              seats,
		"sealed_candidate":   true,
	}
	if raw, err := json.Marshal(sealDoc); err == nil {
		a.runs.mu.Lock()
		a.runs.expire(time.Now())
		a.runs.results[runID] = sealedCandidate{data: raw, expires: time.Now().Add(2 * time.Hour)}
		a.runs.mu.Unlock()
	}
}

func allVotesZeroBlocker(votes []seatVoteRecord, evasions []string) bool {
	if len(votes) == 0 || len(evasions) > 0 {
		return false
	}
	for _, v := range votes {
		if v.Verdict != "ACCEPT" || v.Blockers > 0 {
			return false
		}
	}
	return true
}

func (a *webApp) findTurnPrompt(threadID, runID string) string {
	th := a.studio.getThread(threadID)
	if th == nil {
		return ""
	}
	for _, turn := range th.Turns {
		if turn.RunID == runID {
			return turn.Prompt
		}
	}
	return ""
}

func (a *webApp) serveThreads(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, map[string]any{"threads": a.studio.listThreads()})
}

func (a *webApp) serveThreadGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	th := a.studio.getThread(id)
	if th == nil {
		http.Error(w, "thread not found", 404)
		return
	}
	th.Worktree = a.studio.rememberWorktree(th.Worktree)
	for i := range th.Turns {
		th.Turns[i].Worktree = a.studio.rememberWorktree(th.Turns[i].Worktree)
	}
	jsonReply(w, th)
}

func (a *webApp) serveThreadDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &in) || in.ID == "" {
		return
	}
	if err := a.studio.deleteThread(in.ID); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "threads": a.studio.listThreads()})
}

func votePrompt(locale, sha16, synthesis string) string {
	if locale == "zh-CN" {
		return "进入【第四阶·整文件指纹表决签批】（无需调用任何工具，直接审阅下方定盘稿文本作答）。以下综合定盘稿已封算整文件指纹 `sha256_16: " + sha16 + "`。\n" +
			singlePassReviewRuleZH + "\n" +
			"请严格核查你此前指出的关键漏洞与分歧是否均已闭合，以及本次修订是否引入新回归（严禁同主题多轮挤牙膏加码）。必须按以下四行固定格式直接作答（若无致命阻塞填 `BLOCKERS: 0` 与 `VERDICT: ACCEPT`，并原样回写整文件指纹）：\n" +
			"VERDICT: ACCEPT 或 CONTEST\nBLOCKERS: 0\nNOTE: 一句话签批意见\nsha256_16: " + sha16 + "\n\n【待表决综合定盘稿 (sha256_16=" + sha16 + ")】\n" + synthesis
	}
	return "Enter [Phase 4 · whole-file sha256_16 Sign-Off Vote]. The synthesis below has whole-file digest `sha256_16: " + sha16 + "`.\n" +
		singlePassReviewRuleEN + "\n" +
		"Verify closure of prior blockers and newly introduced regressions only (no same-topic drip-feeding), then reply in exact 4-line format and echo the whole-file digest:\n" +
		"VERDICT: ACCEPT or CONTEST\nBLOCKERS: 0\nNOTE: one-line sign-off reason\nsha256_16: " + sha16 + "\n\n[Synthesis Draft (sha256_16=" + sha16 + ")]\n" + synthesis
}

var embeddedVoteKeyRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:verdict|blockers?)[\s` + "`" + `*_~"'()\[\]{}<>-]*[:=：]`)

func parseVoteOutput(role, label, provider, sha16, raw string) seatVoteRecord {
	rec := seatVoteRecord{Role: role, Label: label, Provider: provider, Verdict: "CONTEST", Blockers: 1, SHA25616: sha16}
	verdictLines := 0
	verdictAccept := false
	blockerLines := 0
	blockerZeroExact := false
	noteLines := 0
	shaLines := 0
	invalidExtraLine := false
	parsedBlockers := 1
	for _, ln := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "```") && strings.Trim(trimmed, "`A-Za-z0-9_- \t") == "" {
			continue
		}
		clean := strings.TrimLeft(trimmed, "-*•>#_`\t ")
		clean = strings.TrimRight(clean, "`*_ \t")
		colon := strings.IndexByte(clean, ':')
		if colon <= 0 {
			invalidExtraLine = true
			continue
		}
		key := strings.ToUpper(strings.Trim(strings.TrimSpace(clean[:colon]), "`*_ \t"))
		val := strings.Trim(strings.TrimSpace(clean[colon+1:]), "`*_ \t")
		switch key {
		case "VERDICT":
			verdictLines++
			verdictAccept = strings.ToUpper(val) == "ACCEPT"
		case "BLOCKERS":
			blockerLines++
			if val == "0" {
				if blockerLines == 1 {
					blockerZeroExact = true
					parsedBlockers = 0
				} else {
					blockerZeroExact = false
				}
				continue
			}
			blockerZeroExact = false
			allDigits := len(val) > 0
			for i := 0; i < len(val); i++ {
				if val[i] < '0' || val[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				if n, err := strconv.Atoi(val); err == nil && n > parsedBlockers {
					parsedBlockers = n
				}
			}
			if parsedBlockers < 1 {
				parsedBlockers = 1
			}
		case "NOTE":
			noteLines++
			if rec.Note == "" {
				rec.Note = val
			}
			if val == "" || embeddedVoteKeyRe.MatchString(val) {
				invalidExtraLine = true
			}
		case "SHA256_16":
			shaLines++
			if shaLines != 1 || len(val) != 16 || !strings.EqualFold(val, sha16) {
				invalidExtraLine = true
			}
		default:
			invalidExtraLine = true
		}
	}
	if !invalidExtraLine && verdictLines == 1 && verdictAccept && blockerLines == 1 && blockerZeroExact && noteLines == 1 && strings.TrimSpace(rec.Note) != "" {
		rec.Verdict = "ACCEPT"
		rec.Blockers = 0
	} else if parsedBlockers > 1 {
		rec.Blockers = parsedBlockers
	}
	if rec.Note == "" {
		rec.Note = truncateTitle(strings.TrimSpace(raw))
	}
	return rec
}

func marshalThreadsNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func ensureLeadFirstConsolidated(seats []threadSeatTurn) []threadSeatTurn {
	cons := consolidateSeatsByRole(seats)
	if len(cons) < 2 {
		return nil
	}
	leadIdx := -1
	for i, st := range cons {
		if st.Role == "lead" {
			leadIdx = i
			break
		}
	}

	if leadIdx > 0 {
		lead := cons[leadIdx]
		out := make([]threadSeatTurn, 0, len(cons))
		out = append(out, lead)
		out = append(out, cons[:leadIdx]...)
		out = append(out, cons[leadIdx+1:]...)
		return out
	}
	return cons
}

func (s *studioState) acquireMissingSeatRuns(threadID, ownerID string, seats []threadSeatTurn) ([]string, bool) {
	if threadID == "" || ownerID == "" {
		return nil, false
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	var newlyAcquired []string
	for _, st := range seats {
		key := threadID + "|" + st.Role
		cur := s.busySeats[key]
		if cur == ownerID {
			continue
		}
		if cur != "" {
			for _, r := range newlyAcquired {
				delete(s.busySeats, threadID+"|"+r)
			}
			return nil, false
		}
		s.busySeats[key] = ownerID
		newlyAcquired = append(newlyAcquired, st.Role)
	}
	return newlyAcquired, true
}

func allVotesMatchDigest(votes []seatVoteRecord, seats []threadSeatTurn, sha16 string, evasions []string) bool {
	if sha16 == "" || len(evasions) > 0 || len(seats) < 2 || len(votes) != len(seats) {
		return false
	}
	accepted := make(map[string]bool, len(votes))
	for _, v := range votes {
		if accepted[v.Role] || !validSeatRoleSet[v.Role] || v.Verdict != "ACCEPT" || v.Blockers != 0 || v.SHA25616 != sha16 {
			return false
		}
		accepted[v.Role] = true
	}
	for _, st := range seats {
		if st.Status != "done" || strings.TrimSpace(st.Output) == "" || !accepted[st.Role] {
			return false
		}
		delete(accepted, st.Role)
	}
	return true
}

func verifyTurnVotesAndSynthesis(turn threadTurn, stateDir string) bool {
	if strings.TrimSpace(turn.Synthesis) == "" || turn.Truncated || turn.Gaps.blocksAccept() {
		return false
	}
	okReplay, evs := synthesisReplayOK(turn)
	if !okReplay {
		return false
	}
	if !voteIdentitiesAllow(turn.Votes, writerIdentitySet(turn)) {
		return false
	}
	if stateDir == "" || matrixBlocksClose(stateDir, turn.RunID, turn.WholeFileSHA256, voteBallotSHA16(turn.Votes), reviewBaseFor(turn)) != nil {
		return false
	}
	participants := turn.ConvergeSeats
	if q := turn.Quorum; q != nil {
		expected := q.drafts(turn.Seats)
		if len(expected) < 2 || len(expected) != len(participants) {
			return false
		}
		for i, st := range expected {
			if participants[i].Role != st.Role || participants[i].ClearEpoch != st.ClearEpoch || participants[i].Output != slimConvergeSeat(st).Output {
				return false
			}
		}
	} else if len(participants) == 0 {
		participants = turn.Seats
	}
	if !votesMatchFrozenSeats(turn.Votes, participants) {
		return false
	}
	return allVotesMatchDigest(turn.Votes, participants, turn.SynthesisSHA16, evs)
}

func isTurnConverged(turn threadTurn, stateDir string) bool {
	return turn.Converged && verifyTurnVotesAndSynthesis(turn, stateDir)
}

func (s *studioState) resolveRequestWorktree(requested, threadID string, requireValid bool) (string, int, error) {
	requested, ok := s.worktreeRef(requested)
	if !ok {
		return "", 409, errWTChanged
	}
	dir, status, err := s.resolveRequestedPath(requested, threadID, requireValid)
	if err != nil || dir == "" {
		return dir, status, err
	}
	if strings.TrimSpace(requested) != "" && !canonicalSelection(requested, dir) {
		return "", 409, errWTChanged
	}
	if inManagedRoot(dir) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if !s.validSelection(ctx, dir) {
			return "", 409, errWTChanged
		}
	}
	return dir, status, nil
}

func (s *studioState) resolveRequestedPath(requested, threadID string, requireValid bool) (string, int, error) {
	reqTrim := strings.TrimSpace(requested)
	var resolvedReq string
	if reqTrim != "" {
		dir, err := s.validateWorkspacePath(reqTrim)
		if err != nil || dir == "" {
			if err == nil {
				err = errors.New("invalid workspace directory")
			}
			return "", http.StatusBadRequest, err
		}
		resolvedReq = dir
	}
	if tid := strings.TrimSpace(threadID); tid != "" {
		if th := s.getThread(tid); th != nil && strings.TrimSpace(th.Worktree) != "" {
			resolvedTh, err := s.validateWorkspacePath(th.Worktree)
			if err != nil || resolvedTh == "" || !canonicalSelection(th.Worktree, resolvedTh) {
				return "", http.StatusConflict, errors.New("thread bound workspace directory is unavailable; rebind workspace first")
			}
			if resolvedReq != "" && normalizeWorktreeLockKey(resolvedReq) != normalizeWorktreeLockKey(resolvedTh) {
				return "", http.StatusConflict, errors.New("request worktree does not match thread bound workspace")
			}
			return resolvedTh, 0, nil
		}
	}
	if resolvedReq != "" {
		return resolvedReq, 0, nil
	}
	def := s.resolveSafeWorktree("")
	if requireValid && strings.TrimSpace(def) == "" {
		return "", http.StatusBadRequest, errors.New("workspace write mode requires a bound project directory")
	}
	return def, 0, nil
}

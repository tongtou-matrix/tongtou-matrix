package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

const (
	prUnconverged = "[UNCONVERGED DRAFT / 未完成跨厂表决草稿]"
	prStale       = "[TEST EVIDENCE STALE OR NOT RUN / 当前代码快照暂无匹配本地实测]"
	prDraftPath   = "pr-reply.md"
	prPass        = "Verified Local Test PASS"
	prStaticPass  = "Verified Local Static Check PASS"
	prEvidenceGap = "EVIDENCE_GAP (skipped, empty, cached or incomplete tests)"
	prFail        = "Local Test FAIL"
	prStaticFail  = "Local Static Check FAIL"
)

type prReplyRequest struct {
	ThreadID string `json:"thread_id"`
	RunID    string `json:"run_id,omitempty"`
	Worktree string `json:"worktree,omitempty"`
}

type prReplyDraft struct {
	Markdown           string `json:"markdown"`
	SHA16              string `json:"sha256_16"`
	Converged          bool   `json:"converged"`
	Grade              string `json:"independence_grade"`
	SynthesisSHA16     string `json:"synthesis_sha256_16,omitempty"`
	TestStatus         string `json:"test_status"`
	VerificationStatus string `json:"verification_status,omitempty"`
	EvidenceKind       string `json:"evidence_kind,omitempty"`
}

func (a *webApp) servePRReplyDraft(w http.ResponseWriter, r *http.Request) {
	var in prReplyRequest
	if !a.allowAutonomousWrite(w, r) || !readJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.ThreadID) == "" || r.URL.RawQuery != "" {
		worktreeError(w, 400, "invalid_request")
		return
	}
	th := a.studio.getThread(in.ThreadID)
	turn, _ := collectThreadMultiSeatDrafts(th, in.RunID)
	if turn == nil {
		worktreeError(w, 404, "turn_not_found")
		return
	}
	// A displayed path is only a precondition. Never run Git at a client-supplied path.
	dir := th.Worktree
	if dir == "" {
		dir = a.studio.getWorkspace()
	}
	displayed, ok := a.studio.worktreeRef(in.Worktree)
	if !ok || (displayed != "" && displayed != dir) || (turn.Worktree != "" && storedWorktree(turn.Worktree) != dir) {
		worktreeError(w, 409, "worktree_mismatch")
		return
	}
	cur, unitEv, staticEv := a.prTestSnapshot(r.Context(), dir)
	draft := buildPRReply(*turn, cur, unitEv, staticEv)
	wire, err := a.prReplyBytes(r, draft)
	if err != nil {
		worktreeError(w, 422, "draft_unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(wire)
}

func (a *webApp) prTestSnapshot(ctx context.Context, dir string) (testTree, *localTestEvidence, *localTestEvidence) {
	if resolved, err := a.studio.validateWorkspacePath(dir); err != nil || resolved == "" || resolved != dir {
		return testTree{}, nil, nil
	}
	// A read-only draft must not invoke configured conversion commands via status/diff.
	if prExternalDrivers(ctx, dir) {
		return testTree{}, nil, nil
	}
	cur, err := snapshotTestTree(ctx, dir)
	if err != nil {
		return testTree{}, nil, nil
	}
	list, err := a.runner.readEvidence(a.autonomousStateDir(), dir)
	if err != nil {
		return cur, nil, nil
	}
	// Newest first per evidence kind. Stop at any run that mutated the worktree,
	// and never mask a matching failed or skipped rerun with an older green result.
	var latestUnit, latestStatic *localTestEvidence
	for _, ev := range list {
		if ev.HeadSHA != cur.head || ev.DiffSHA256 != cur.diff {
			continue
		}
		if !ev.TreeUnchanged || ev.PostHeadSHA != cur.head || ev.PostDiffSHA256 != cur.diff {
			break
		}
		item := ev
		if item.effectiveKind() == "static_check" {
			if latestStatic == nil {
				latestStatic = &item
			}
		} else if latestUnit == nil {
			latestUnit = &item
		}
		if latestUnit != nil && latestStatic != nil {
			break
		}
	}
	return cur, latestUnit, latestStatic
}

// Ignore dormant drivers (for example a global LFS install). Check the
// index and HEAD for paths using a configured clean/process or textconv.
func prExternalDrivers(parent context.Context, dir string) bool {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	keys, err := worktreeGit(ctx, dir, "config", "--name-only", "--list", "-z")
	if err != nil {
		return true
	}
	var paths []string
	for key := range strings.SplitSeq(keys, "\x00") {
		attr, name, ok := strings.Cut(key, ".")
		if !ok {
			continue
		}
		switch {
		case attr == "filter" && (strings.HasSuffix(name, ".clean") || strings.HasSuffix(name, ".smudge") || strings.HasSuffix(name, ".process")):
		case attr == "diff" && strings.HasSuffix(name, ".textconv"):
		default:
			continue
		}
		driver := name[:strings.LastIndexByte(name, '.')]
		if !prDriverName.MatchString(driver) {
			return true
		}
		paths = append(paths, ":(top,attr:"+attr+"="+driver+")")
	}
	if len(paths) == 0 {
		return false
	}
	args := []string{"ls-files", "--cached", "--with-tree=HEAD", "-z", "--"}
	out, err := gitOneShot(ctx, dir, []string{"protocol.allow=never"}, append(args, paths...)...)
	return err != nil || len(out) != 0
}

var prDriverName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// The general convergence checker also accepts two-seat quorums. A PR reply
// requires all three primary votes, even when a fourth participant voted.
func prReviewConverged(turn threadTurn) bool {
	// isTurnConverged includes verifyTurnVotesAndSynthesis.
	if !isTurnConverged(turn) {
		return false
	}
	var lead, a, b bool
	for _, vote := range turn.Votes {
		switch vote.Role {
		case "lead":
			lead = true
		case "deputy_a":
			a = true
		case "deputy_b":
			b = true
		}
	}
	return lead && a && b
}

func prSourceGrade(turn threadTurn) string {
	switch turn.Grade {
	case "solo", "simulated", "mixed_demo", "same_vendor_warning", "assisted_review":
		return turn.Grade
	case "cross_vendor_independent":
		seats := turn.ConvergeSeats
		if len(seats) == 0 {
			seats = turn.Seats
		}
		var sources []reviewSource
		for _, st := range seats {
			m := studioModel{Provider: st.Provider, Route: st.Route}
			sources = append(sources, reviewSource{effectiveSeatProvider(m, st.Model), seatProviderTrust(st.Route, st.Provider, "")})
		}
		if grade := sourceGrade(sources); grade != "" {
			return grade
		}
		if len(seats) > 1 {
			return turn.Grade
		}
	}
	return "unknown"
}

func buildPRReply(turn threadTurn, cur testTree, unitEv, staticEv *localTestEvidence) prReplyDraft {
	d := prReplyDraft{Converged: prReviewConverged(turn), Grade: prSourceGrade(turn)}
	var md strings.Builder
	md.WriteString("## PR review reply ")
	if !d.Converged {
		md.WriteString(prUnconverged)
	} else {
		md.WriteString("(converged draft)")
	}
	fmt.Fprintf(&md, "\n\nSource grade: %s\n\n", d.Grade)
	if strings.TrimSpace(turn.Synthesis) != "" {
		full := turn.WholeFileSHA16
		if full == "" {
			full = wholeFileSHA16(turn.Synthesis)
		}
		caliber := turn.CaliberASHA16
		if sha, _, serr := sealCaliberASynthesis(turn.RunID, turn.Synthesis); serr == nil && sha != "" && full != "" && full == turn.SynthesisSHA16 {
			d.SynthesisSHA16 = full
			if caliber == "" {
				caliber = sha
			}
			fmt.Fprintf(&md, "Synthesis (whole-file sha256_16): %s\nCaliber A sha256_16: %s\n\n", full, caliber)
		} else {
			md.WriteString("Synthesis digest mismatch.\n\n")
		}
	} else {
		md.WriteString("No synthesis recorded.\n\n")
	}
	writePRVotes(&md, turn.Votes, d.SynthesisSHA16)
	d.TestStatus, d.VerificationStatus, d.EvidenceKind = writePRTests(&md, cur, unitEv, staticEv)
	// Indent every line as literal code so model text cannot add Markdown headings or images.
	if d.SynthesisSHA16 != "" {
		body := strings.ReplaceAll(strings.ReplaceAll(turn.Synthesis, "\r\n", "\n"), "\r", "\n")
		// Reserve the evidence markers for the server, even inside quoted prose.
		body = strings.NewReplacer(
			prPass, "[model test claim omitted]",
			prStaticPass, "[model test claim omitted]",
			prEvidenceGap, "[model test claim omitted]",
			prFail, "[model test claim omitted]",
			prStaticFail, "[model test claim omitted]",
			prStale, "[model test claim omitted]",
			prUnconverged, "[model review claim omitted]",
		).Replace(body)
		md.WriteString("\n### Review synthesis (redacted)\n\n    ")
		md.WriteString(strings.ReplaceAll(body, "\n", "\n    "))
		md.WriteByte('\n')
	}
	d.Markdown = md.String()
	return d
}

func prPresetLabel(preset string) string {
	for _, p := range localPresets() {
		if p.Preset == preset {
			return " (" + p.Preset + ")"
		}
	}
	return ""
}

func writePRTests(md *strings.Builder, cur testTree, unitEv, staticEv *localTestEvidence) (string, string, string) {
	testStatus, verifStatus, evKind := "STALE_TEST_EVIDENCE", "STALE", ""
	md.WriteString("\n### Local test evidence\n\n")
	switch {
	case unitEv == nil && staticEv == nil:
		md.WriteString(prStale + "\n")
	case unitEv != nil && unitEv.effectiveStatus() == "FAIL":
		testStatus, verifStatus, evKind = "FAIL", "FAIL", "unit_test"
		md.WriteString(prFail + prPresetLabel(unitEv.Preset) + "\n")
	case staticEv != nil && staticEv.effectiveStatus() == "FAIL":
		testStatus, verifStatus, evKind = "FAIL", "FAIL", "static_check"
		md.WriteString(prStaticFail + prPresetLabel(staticEv.Preset) + "\n")
	case unitEv != nil && unitEv.effectiveStatus() == "STALE" || staticEv != nil && staticEv.effectiveStatus() == "STALE":
		md.WriteString(prStale + "\n")
	case staticEv != nil && staticEv.effectiveStatus() != "STATIC_PASS":
		testStatus, verifStatus, evKind = "EVIDENCE_GAP", "EVIDENCE_GAP", "static_check"
		md.WriteString(prEvidenceGap + prPresetLabel(staticEv.Preset) + "\n")
	case unitEv != nil && (unitEv.effectiveStatus() != "PASS" || !unitEv.Passed):
		testStatus, verifStatus, evKind = "EVIDENCE_GAP", "EVIDENCE_GAP", "unit_test"
		md.WriteString(prEvidenceGap + prPresetLabel(unitEv.Preset) + "\n")
	case unitEv == nil && staticEv != nil:
		testStatus, verifStatus, evKind = "static_check_only", "STATIC_PASS", "static_check"
		md.WriteString(prStaticPass + prPresetLabel(staticEv.Preset) + "\n")
	default:
		testStatus, verifStatus, evKind = "PASS", "PASS", "unit_test"
		md.WriteString(prPass + prPresetLabel(unitEv.Preset) + "\n")
		if staticEv != nil && staticEv.effectiveStatus() == "STATIC_PASS" {
			md.WriteString(prStaticPass + prPresetLabel(staticEv.Preset) + "\n")
		}
	}
	if cur.head != "" {
		fmt.Fprintf(md, "\n- HEAD: %s\n- Diff SHA-256: %s\n", cur.head, cur.diff)
	}
	return testStatus, verifStatus, evKind
}

func writePRVotes(md *strings.Builder, votes []seatVoteRecord, sha string) {
	for _, role := range []string{"lead", "deputy_a", "deputy_b", "blade"} {
		var vote *seatVoteRecord
		count := 0
		for i := range votes {
			if votes[i].Role == role {
				count++
				vote = &votes[i]
			}
		}
		if count == 0 && role == "blade" {
			continue
		}
		fmt.Fprintf(md, "- %s: ", role)
		switch {
		case count == 0:
			md.WriteString("missing\n")
		case count != 1 || vote.Blockers < 0 || (vote.Verdict != "ACCEPT" && vote.Verdict != "CONTEST"):
			md.WriteString("invalid vote\n")
		default:
			fmt.Fprintf(md, "%s (blockers=%d)", vote.Verdict, vote.Blockers)
			if sha == "" || vote.SHA25616 != sha {
				md.WriteString(" — unverified digest")
			}
			md.WriteByte('\n')
		}
	}
}

// Seal the exact reviewed text, then check the actual serialized response too.
// Never include raw requests, prompts, paths, credentials or runner logs.
func (a *webApp) prReplyBytes(r *http.Request, d prReplyDraft) ([]byte, error) {
	text := scrubWebAuth(r, d.Markdown)
	clean, err := redact.RedactPlainText(a.studio.scrubText(text))
	if err != nil || redact.VerifyCleanPlainText(clean) != nil || redact.VerifyCleanMixedText([]byte(clean)) != nil {
		return nil, redact.ErrRedactionFailed
	}
	_, result, err := seal.SealBytes([]byte(clean), prDraftPath)
	if err != nil {
		return nil, err
	}
	d.Markdown, d.SHA16 = clean, result.SHA256_16
	wire, err := json.Marshal(d)
	if err != nil || redact.VerifyCleanFinalBytes(wire) != nil || redact.VerifyCleanMixedText(wire) != nil {
		return nil, redact.ErrRedactionFailed
	}
	return wire, nil
}

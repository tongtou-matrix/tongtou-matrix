package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

func votePrompt(locale, synthesis string, ticket seal.ConsensusTicket, role string, author bool) string {
	kind := "independent_review"
	if author {
		kind = "author_adopt"
	}
	intro := "Enter [Phase 4 · whole-file Sign-Off Vote]. Verify closure of prior blockers and check for regressions. " +
		"The author confirms adoption personally. Only independent reviewers approve. Reply in the exact format below. Choose ACCEPT or CONTEST, give the blocker count and one line of reasons, and copy all binding fields verbatim."
	if locale == "zh-CN" {
		intro = "进入【第四阶·整文件表决】。核对阻断项是否闭合及有无回归。主笔本人确认采纳，复核席独立表决。严格按下列格式填写 ACCEPT 或 CONTEST、阻断项数量及一行理由，逐行原样回写全部绑定字段。"
	}
	return fmt.Sprintf("%s\n%s\nVERDICT: ACCEPT / CONTEST\nBLOCKERS: <count>\nNOTE: <reason>\n"+
		"task_id: %s\nversion: %s\nbyte_length: %d\neof_sha256: %s\nsha256_16: %s\ndomain: %s\nseat: %s\nconfirmation_kind: %s\n\n[Synthesis / 待表决综合定盘稿]\n%s",
		intro, singlePassReviewRule(locale), ticket.TaskID, ticket.Version, ticket.ByteLength, ticket.EOFSHA256, ticket.SHA25616, ticket.Domain, role, kind, synthesis)
}

// Only the offline simulator and test providers echo the template. A live
// reply is parsed on its own and never completed from the prompt.
func withDeclaredVoteDigest(prompt, body string) string {
	_, rest, ok := strings.Cut(prompt, "\ntask_id: ")
	fields, _, end := strings.Cut(rest, "\n\n")
	if !ok || !end {
		return body
	}
	return body + "\ntask_id: " + fields
}

func declaredTicket(raw string, role string, author bool) (seal.ConsensusTicket, string, bool) {
	var t seal.ConsensusTicket
	var header []string
	fields := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, ":")
		switch key {
		case "task_id", "version", "byte_length", "eof_sha256", "sha256_16", "domain", "seat", "confirmation_kind":
			if _, dup := fields[key]; dup || !ok {
				return t, "", false
			}
			fields[key] = strings.TrimSpace(val)
		default:
			header = append(header, line)
		}
	}
	kind := "independent_review"
	if author {
		kind = "author_adopt"
	}
	n, err := strconv.ParseInt(fields["byte_length"], 10, 64)
	t = seal.ConsensusTicket{
		TaskID: fields["task_id"], Version: fields["version"], ByteLength: n,
		EOFSHA256: fields["eof_sha256"], SHA25616: fields["sha256_16"], Domain: seal.HashDomain(fields["domain"]),
	}
	ok := err == nil && strconv.FormatInt(n, 10) == fields["byte_length"] && fields["seat"] == role && fields["confirmation_kind"] == kind
	return t, strings.Join(header, "\n"), ok
}

func parseSignOff(seat threadSeatTurn, author bool, expected seal.ConsensusTicket, raw string) seatVoteRecord {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	ticket, header, ok := declaredTicket(raw, seat.Role, author)
	rec := parseVoteOutput(seat.Role, seat.Label, seat.Provider, expected.SHA25616, header)
	rec.AuthorAdopt = author
	rec = bindDeclaredVote(rec, raw, expected.SHA25616)
	ticket.Blockers = rec.Blockers
	if rec.Verdict == "ACCEPT" {
		if !ok || seal.VerifyConsensusTicket(ticket, expected) != nil {
			rec.Verdict, rec.Blockers = "CONTEST", 1
			rec.Note = "EVIDENCE_GAP: incomplete or mismatched sign-off ticket. " + rec.Note
		} else {
			rec.Ticket = ticket
		}
	}
	return rec
}

// The first frozen draft is the elected chair, including deputy-led runs.
// A two-seat consultation has one reviewer. It cannot stand in for a trio.
func allVotesMatchDigest(votes []seatVoteRecord, seats []threadSeatTurn, expected seal.ConsensusTicket, evasions []string) bool {
	if len(evasions) > 0 || len(seats) < 2 || len(votes) != len(seats) {
		return false
	}
	accepted := make(map[string]bool, len(votes))
	for _, v := range votes {
		if accepted[v.Role] || !validSeatRoleSet[v.Role] || v.Verdict != "ACCEPT" || v.Blockers != 0 ||
			v.AuthorAdopt != (v.Role == seats[0].Role) || v.SHA25616 != expected.SHA25616 ||
			seal.VerifyConsensusTicket(v.Ticket, expected) != nil {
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

func recheckStoredBallots(th *studioThread, dir string) {
	for i := range th.Turns {
		t := &th.Turns[i]
		if t.Converged {
			t.Converged = verifyTurnVotesAndSynthesis(*t, dir)
		}
	}
}

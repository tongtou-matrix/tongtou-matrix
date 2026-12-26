package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

type busVoteSummary struct {
	Seat        string                `json:"seat"`
	Seq         int                   `json:"seq"`
	Verdict     string                `json:"verdict"`
	Blockers    int                   `json:"blockers"`
	SHA16       string                `json:"sha256_16,omitempty"`
	Provider    string                `json:"provider,omitempty"`
	AuthorAdopt bool                  `json:"author_adopt,omitempty"`
	Ticket      *seal.ConsensusTicket `json:"ticket,omitempty"`
}

type busQuorumEval struct {
	VotesChecked           bool           `json:"votes_checked"`
	ConsensusVerified      bool           `json:"consensus_verified"`
	CrossVendorVerified    bool           `json:"cross_vendor_verified"`
	IndependentAcceptCount int            `json:"independent_accept_count"`
	AuthorConfirmation     string         `json:"author_confirmation,omitempty"`
	SafetyReviewer         string         `json:"safety_reviewer,omitempty"`
	MissingVoters          []string       `json:"missing_voters"`
	ContestingVoters       []string       `json:"contesting_voters"`
	StaleVoters            []string       `json:"stale_voters,omitempty"`
	Voters                 []string       `json:"voters,omitempty"`
	VoteSeqs               map[string]int `json:"vote_seqs,omitempty"`
	Providers              []string       `json:"providers,omitempty"`
}

type busTicketFlags struct {
	strict       bool
	version, eof string
	size         int64
}

func registerBusTicketFlags(fs *flag.FlagSet) *busTicketFlags {
	f := new(busTicketFlags)
	fs.BoolVar(&f.strict, "strict", false, "")
	fs.StringVar(&f.version, "version", "", "")
	fs.StringVar(&f.eof, "eof-sha256", "", "")
	fs.Int64Var(&f.size, "bytes", 0, "")
	return f
}

// Explicit but empty fields must fail instead of falling back to legacy votes.
func (f busTicketFlags) enabled(fs *flag.FlagSet) bool {
	enabled := f.strict
	fs.Visit(func(opt *flag.Flag) {
		switch opt.Name {
		case "version", "eof-sha256", "bytes", "author-adopt", "required-independent-accepts", "safety-reviewer":
			enabled = true
		}
	})
	return enabled
}

func (f busTicketFlags) bindVote(rec *busRecord, adopt bool) error {
	if !isVoteRecord(*rec) || rec.Verdict == "" || rec.Blockers == nil {
		return evidenceGapErr("strict ballot requires vote, verdict and explicit blockers")
	}
	t := seal.ConsensusTicket{
		TaskID: rec.TaskID, Version: f.version, ByteLength: f.size, EOFSHA256: f.eof,
		SHA25616: rec.SHA16, Blockers: *rec.Blockers, Domain: seal.DomainWholeFileVote,
	}
	// Send checks the declaration only. A CONTEST may carry blockers and
	// supersedes an older ACCEPT. Seal checks the real file under the gate.
	if err := t.ValidateDeclaration(); err != nil {
		return err
	}
	if rec.Verdict == "ACCEPT" && t.Blockers != 0 {
		return evidenceGapErr("strict approval requires zero blockers")
	}
	rec.Ticket, rec.AuthorAdopt = &t, adopt
	return nil
}

type busSealPolicy struct {
	*busTicketFlags
	author                     string
	ticket                     *seal.ConsensusTicket
	authorConfirmation         string
	RequiredIndependentAccepts int
	safetyReviewer             string
}

func registerBusSealPolicy(fs *flag.FlagSet) *busSealPolicy {
	p := &busSealPolicy{busTicketFlags: registerBusTicketFlags(fs)}
	fs.IntVar(&p.RequiredIndependentAccepts, "required-independent-accepts", 2, "")
	fs.StringVar(&p.safetyReviewer, "safety-reviewer", "", "")
	return p
}

func (p *busSealPolicy) prepare(fs *flag.FlagSet, taskID string, voters []string, raw string) ([]string, error) {
	if p.RequiredIndependentAccepts < 2 || p.RequiredIndependentAccepts > 3 {
		return nil, errors.New("ERR_QUORUM_UNMET: --required-independent-accepts must be 2 or 3")
	}
	t := seal.NewConsensusTicket(taskID, p.version, []byte(raw))
	var invalidSafety bool
	fs.Visit(func(opt *flag.Flag) {
		switch opt.Name {
		case "eof-sha256":
			t.EOFSHA256 = p.eof
		case "bytes":
			t.ByteLength = p.size
		case "safety-reviewer":
			invalidSafety = p.safetyReviewer == "" || strings.TrimSpace(p.safetyReviewer) != p.safetyReviewer || p.safetyReviewer == p.author
		}
	})
	if err := evidence.VerifyConsensusTicket(t, taskID, p.version, []byte(raw)); err != nil {
		return nil, err
	}
	p.ticket = &t
	if invalidSafety || len(voters) == 0 {
		return nil, errors.New("ERR_QUORUM_UNMET: strict seal requires named voters and distinct safety reviewer if configured")
	}
	if slices.Contains(voters, p.author) {
		if len(voters) != 3 || p.safetyReviewer != "" {
			return nil, errors.New("ERR_QUORUM_UNMET: topic consensus requires exactly three seats including the author")
		}
		p.authorConfirmation = p.author
	}
	if p.safetyReviewer != "" && !slices.Contains(voters, p.safetyReviewer) {
		voters = append(voters, p.safetyReviewer)
	}
	return voters, nil
}

// Even if the latest vote is legacy, a ticketed round cannot be turned
// back into a prefix-only approval by omitting --version.
func taskHasBusTicket(recs []busRecord, tid string) bool {
	for _, r := range recs {
		if r.TaskID == tid && isVoteRecord(r) && (r.Ticket != nil || r.AuthorAdopt) {
			return true
		}
	}
	return false
}

func (p busSealPolicy) matches(rec busRecord, session string) bool {
	if p.ticket == nil {
		return rec.Ticket == nil && !rec.AuthorAdopt
	}
	return rec.Envelope.TaskID == session && rec.Envelope.Validate() == nil &&
		rec.AuthorAdopt == (rec.Envelope.FromSeat == p.authorConfirmation) &&
		rec.Ticket != nil && rec.SHA16 == rec.Ticket.SHA25616 &&
		seal.VerifyConsensusTicket(*rec.Ticket, *p.ticket) == nil
}

// Only confirmed non-writers enter the independent denominator. A requested
// official safety review is an additional requirement, never a substitute.
func (p busSealPolicy) checkIdentities(ev *busQuorumEval, dir, sid string, recs []busRecord, tid string, cross bool) error {
	reviewers := slices.DeleteFunc(slices.Clone(ev.Voters), func(v string) bool { return v == p.authorConfirmation })
	if err := checkRequiredVoteIdentities(dir, sid, p.author, reviewers, recs, tid, cross); err != nil {
		return err
	}
	if p.ticket == nil {
		return nil
	}
	count := len(reviewers)
	if p.safetyReviewer != "" {
		if !slices.Contains(reviewers, p.safetyReviewer) || !officialBusSafetyReviewer(dir, sid, tid, p.safetyReviewer) {
			return evidenceGapErr("verified official Claude safety vote required")
		}
		count--
	}
	if count < p.RequiredIndependentAccepts {
		return fmt.Errorf("ERR_QUORUM_UNMET: need %d independent accepts, got %d", p.RequiredIndependentAccepts, count)
	}
	ev.IndependentAcceptCount, ev.AuthorConfirmation, ev.SafetyReviewer = count, p.authorConfirmation, p.safetyReviewer
	return nil
}

func officialBusSafetyReviewer(dir, sid, tid, seat string) bool {
	id, err := verifiedBusVendor(dir, sid, seat, "", tid)
	if err != nil || id != "claude" {
		return false
	}
	if seat == "blade" {
		r, err := loadBladeSeatReceipt(dir, sid)
		return err == nil && bladeReceiptMatchesTask(r, tid) && r.Provider == "anthropic" &&
			((r.CLI == "claude" && r.Via == "standalone_claude_cli") || (r.CLI == "agy" && r.Via == "agy_builtin_claude"))
	}
	m, err := loadTrioManifestFromState(dir, sid)
	if err != nil {
		return false
	}
	for _, pane := range m.Panes {
		if pane.Role == seat || pane.CLI == seat {
			return pane.CLI == "claude" && pane.Provider == "anthropic"
		}
	}
	return false
}

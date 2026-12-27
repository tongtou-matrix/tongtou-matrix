package observe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

var knownBreakers = map[string]bool{
	"hop_cap": true, "wall_clock_cap": true, "budget_cap": true,
	"unknown_cost_locked": true, "repeat_error_cap": true,
	"lead_unavailable": true, "manual_halt": true,
}

// SeatObserveInput contains only values measured by the local seat.
type SeatObserveInput struct {
	Seat, BreakerReason string
	ContextWaterlinePct *float64
	TokenCount          *int64
	ActualModel         *string
	InFlight            bool
	Lifecycle           *SeatLifecycle
}

type Snapshot struct {
	SnapshotID, TaskID, State, StageID, LeadSeat                string
	LastBreakerReason, LatestAuditHash                          string
	ContextWaterlineStatus, TokenCountStatus, ActualModelStatus string
	SpentMicroUSD, BudgetCapMicroUSD                            int64
	AuditChainCount                                             int
	UnknownCostLocked, AuditChainValid, CompactSuggested        bool
	RemoteTelemetryEnabled                                      bool
	ContextWaterlinePct                                         *float64
	TokenCount                                                  *int64
	ActualModel                                                 *string
	Leases                                                      []LeaseRecord
	Approvals                                                   []ApprovalRecord
	FileLocks                                                   []FileLock
	CouncilVerdicts                                             []CouncilVerdictRecord
	SeatLifecycles                                              map[string]SeatLifecycle `json:"seat_lifecycles,omitempty"`
}

type AuditReport struct {
	Entries         []AuditChainEntry
	Count           int
	Valid           bool
	LatestAuditHash string
	FirstError      error
}

type Collector struct{ st ObserveStore }

func NewCollector(st ObserveStore) *Collector { return &Collector{st: st} }

// NewCollectorWithDBPath retains the construction form for callers with a local
// path; the read-only interface does not infer integrity from file metadata.
func NewCollectorWithDBPath(st ObserveStore, _ string) *Collector { return NewCollector(st) }

func (c *Collector) Collect(ctx context.Context, taskID string, seatInputs []SeatObserveInput) (Snapshot, error) {
	out := Snapshot{TaskID: taskID, ContextWaterlineStatus: "unknown", TokenCountStatus: "unknown", ActualModelStatus: "unknown"}
	if c == nil || c.st == nil || taskID == "" {
		return out, errors.New("collector store and task ID required")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	task, err := c.st.GetTask(taskID)
	if err != nil {
		return out, err
	}
	out.State, out.StageID, out.LeadSeat = task.State, task.StageID, task.LeadSeat
	out.SpentMicroUSD, out.BudgetCapMicroUSD, out.UnknownCostLocked = task.SpentMicroUSD, task.BudgetCapMicroUSD, task.UnknownCostLocked
	if out.Leases, err = c.st.ListLeasesByTask(taskID); err != nil {
		return out, err
	}
	if out.Approvals, err = c.st.ListApprovals(taskID); err != nil {
		return out, err
	}
	if out.FileLocks, err = c.st.ListFileLocks(taskID); err != nil {
		return out, err
	}
	if out.CouncilVerdicts, err = c.st.ListCouncilVerdicts(taskID); err != nil {
		return out, err
	}
	busy := false
	for _, in := range seatInputs {
		if out.recordLifecycle(in) {
			busy = true
		}
		if in.BreakerReason != "" {
			out.LastBreakerReason = in.BreakerReason
		}
		if in.ContextWaterlinePct != nil {
			if v := *in.ContextWaterlinePct; out.ContextWaterlinePct == nil || v > *out.ContextWaterlinePct {
				out.ContextWaterlinePct, out.ContextWaterlineStatus = &v, "measured"
			}
		}
		if in.TokenCount != nil {
			v := *in.TokenCount
			out.TokenCount, out.TokenCountStatus = &v, "measured"
		}
		if in.ActualModel != nil {
			v := *in.ActualModel
			out.ActualModel, out.ActualModelStatus = &v, "measured"
		}
	}
	out.CompactSuggested = out.ContextWaterlinePct != nil && *out.ContextWaterlinePct >= 60 && !busy
	if out.LastBreakerReason == "" && out.UnknownCostLocked {
		out.LastBreakerReason = "unknown_cost_locked"
	} else if out.LastBreakerReason == "" {
		events, eventErr := c.st.ListEvents(taskID, math.MaxInt)
		if eventErr != nil {
			return out, eventErr
		}
		out.LastBreakerReason = inferLastBreakerReason(events)
	}
	report, err := c.QueryAuditChain(ctx, math.MaxInt)
	out.AuditChainCount, out.AuditChainValid, out.LatestAuditHash = report.Count, report.Valid, report.LatestAuditHash
	out.SnapshotID = computeSnapshotID(out)
	return out, err
}

func (c *Collector) QueryAuditChain(ctx context.Context, limit int) (AuditReport, error) {
	var out AuditReport
	if c == nil || c.st == nil {
		return out, errors.New("collector store required")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	all, count, err := c.st.VerifiedAuditSnapshot()
	if err != nil {
		out.FirstError = err
	}
	out.Count = count
	if limit <= 0 {
		limit = 200
	}
	out.Entries = all
	if limit < len(all) {
		out.Entries = append([]AuditChainEntry(nil), all[:limit]...)
	}
	if len(all) > 0 {
		out.LatestAuditHash = all[len(all)-1].EntryHash
	}
	out.Valid, out.FirstError = err == nil, err
	return out, err
}

func computeSnapshotID(s Snapshot) string {
	raw, _ := json.Marshal([]any{"snap_v1", s.TaskID, s.State, s.StageID, s.AuditChainCount, s.LatestAuditHash, s.UnknownCostLocked})
	sum := sha256.Sum256(raw)
	return "snap-" + hex.EncodeToString(sum[:8])
}

func inferLastBreakerReason(events []EventRecord) string {
	for i := len(events) - 1; i >= 0; i-- {
		var payload map[string]any
		if json.Unmarshal([]byte(events[i].PayloadSummaryJSON), &payload) == nil {
			for _, field := range []string{"breaker_reason", "reason"} {
				if s, _ := payload[field].(string); knownBreakers[s] {
					return s
				}
			}
			if b, _ := payload["unknown_cost_locked"].(bool); b {
				return "unknown_cost_locked"
			}
		}
		switch kind := strings.TrimPrefix(events[i].Kind, "breaker."); {
		case knownBreakers[kind]:
			return kind
		case events[i].Kind == "lead.unavailable":
			return "lead_unavailable"
		case events[i].Kind == "halt.soft" || events[i].Kind == "halt.hard":
			return "manual_halt"
		}
	}
	return ""
}

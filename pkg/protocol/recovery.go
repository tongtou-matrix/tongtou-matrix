package protocol

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// ResumePacketSchemaV1 is the frozen schema identifier for ResumePacket v1 (§6.2).
const ResumePacketSchemaV1 = "resume_packet.v1"

// ErrInvalidRecoveryHits is returned when recovery classification receives an
// empty or unclassifiable state set instead of applying the Halted headline.
var ErrInvalidRecoveryHits = errors.New("recovery hits must be non-empty and contain only frozen §6.2 states")

// RecoveryState enumerates the 11 crash/restart recovery states (Plan V3.6 §6.2).
type RecoveryState string

const (
	RecoveryHalted          RecoveryState = "Halted"
	RecoveryUnknown         RecoveryState = "unknown"
	RecoveryDriftUnverified RecoveryState = "drift_unverified"
	RecoveryDrift           RecoveryState = "drift"
	RecoveryVersionBack     RecoveryState = "version_back"
	RecoveryForked          RecoveryState = "forked"
	RecoveryCleared         RecoveryState = "cleared"
	RecoveryExpired         RecoveryState = "expired"
	RecoveryRollback        RecoveryState = "rollback"
	RecoveryPending         RecoveryState = "pending"
	RecoveryClean           RecoveryState = "clean"
)

// ProhibitionToken enumerates the 6 frozen §6.4 action-prohibition tokens.
type ProhibitionToken string

const (
	ProhibNoResume       ProhibitionToken = "NO_RESUME"
	ProhibNoAutoContinue ProhibitionToken = "NO_AUTO_CONTINUE"
	ProhibNoAutoResend   ProhibitionToken = "NO_AUTO_RESEND"
	ProhibNoAutoWrite    ProhibitionToken = "NO_AUTO_WRITE"
	ProhibNoWrite        ProhibitionToken = "NO_WRITE"
	ProhibNoDispatch     ProhibitionToken = "NO_DISPATCH"
)

// DispatchPhase marks the §6.1 strict persistence-before-dispatch records.
type DispatchPhase string

const (
	PhaseIntentRecorded  DispatchPhase = "intent_recorded"
	PhaseDispatchStarted DispatchPhase = "dispatch_started"
	PhaseReceiptSealed   DispatchPhase = "receipt_sealed"
)

// RouteAvailability is the §7.1 three-state route indicator.
type RouteAvailability string

const (
	RouteAvailable   RouteAvailability = "available"
	RouteNeedsConfig RouteAvailability = "needs_config"
	RouteUnavailable RouteAvailability = "unavailable"
)

// RecoveryDecision is the deterministic composite output of §6.2 & §6.4.
type RecoveryDecision struct {
	PrimaryState         RecoveryState      `json:"primary_state"`
	HitStates            []RecoveryState    `json:"hit_states"`
	Prohibitions         []ProhibitionToken `json:"prohibitions"`
	HeadlineZH           string             `json:"headline_zh"`
	DriftUnverifiedGuide []string           `json:"drift_unverified_guide,omitempty"`
}

// ResumePacketV1 carries a bounded, non-resuming handoff summary (§6.2).
type ResumePacketV1 struct {
	SchemaVersion       string             `json:"schema_version"`
	SessionID           string             `json:"session_id"`
	Generation          uint64             `json:"generation"`
	ClearEpoch          uint64             `json:"clear_epoch"`
	PrimaryState        RecoveryState      `json:"primary_state"`
	HitStates           []RecoveryState    `json:"hit_states"`
	Prohibitions        []ProhibitionToken `json:"prohibitions"`
	Summary             string             `json:"summary"`
	WorktreeFingerprint string             `json:"worktree_fingerprint,omitempty"`
	CreatedAt           time.Time          `json:"created_at"`
}

// RouteDisclosure captures the mandatory explicit pre-click disclosures (§7.1).
// Pointer booleans distinguish omitted/null JSON fields from explicit false.
type RouteDisclosure struct {
	ReadsLocalFiles *bool `json:"reads_local_files"`
	SendsExternal   *bool `json:"sends_external"`
	MayBill         *bool `json:"may_bill"`
}

// NewRouteDisclosure builds an explicit three-field RouteDisclosure.
func NewRouteDisclosure(readsLocal, sendsExternal, mayBill bool) RouteDisclosure {
	r, e, b := readsLocal, sendsExternal, mayBill
	return RouteDisclosure{ReadsLocalFiles: &r, SendsExternal: &e, MayBill: &b}
}

// RouteEntry describes one registered model access route (§7.1 / §7.2).
type RouteEntry struct {
	ID          string            `json:"id"`
	Vendor      string            `json:"vendor"`
	Channel     string            `json:"channel"`
	Status      RouteAvailability `json:"status"`
	Icon        string            `json:"icon"`
	LabelZH     string            `json:"label_zh"`
	Disclosure  RouteDisclosure   `json:"disclosure"`
	Verified    bool              `json:"verified"`
	EvidenceGap string            `json:"evidence_gap,omitempty"`
}

var recoveryPriority = map[RecoveryState]int{
	RecoveryHalted:          1,
	RecoveryUnknown:         2,
	RecoveryDriftUnverified: 3,
	RecoveryDrift:           4,
	RecoveryVersionBack:     5,
	RecoveryForked:          6,
	RecoveryCleared:         7,
	RecoveryExpired:         8,
	RecoveryRollback:        9,
	RecoveryPending:         10,
	RecoveryClean:           11,
}

var recoveryHeadlinesZH = map[RecoveryState]string{
	RecoveryClean:           "已恢复到上次确认的进度。",
	RecoveryPending:         "上次任务已记录但尚未发出。是否继续？",
	RecoveryUnknown:         "尚未确认上次任务是否已外发，已暂停自动续接。可能已修改文件或产生费用，请核对后再继续。",
	RecoveryDrift:           "检测到工作区有变化，已暂停自动续接，将以摘要方式重新开始。",
	RecoveryDriftUnverified: "工作区扫描超预算，状态未确认，已暂停自动续接。",
	RecoveryForked:          "检测到对话已分叉，已暂停自动续接，将以摘要方式在新分支继续。",
	RecoveryCleared:         "对话已清屏并开启新代次，旧会话不再续接，将以摘要方式继续。",
	RecoveryExpired:         "上次任务已超过可续接时限，将以摘要方式重新开始。",
	RecoveryVersionBack:     "检测到状态数据与当前版本不一致，已暂停自动续接，本版本不会覆盖这些数据。",
	RecoveryRollback:        "已回滚对话上下文；磁盘文件与已发生的外部调用不会被撤销。",
	RecoveryHalted:          "状态数据校验未通过，已停止写入。请查看诊断信息。",
}

var recoveryProhibitions = map[RecoveryState][]ProhibitionToken{
	RecoveryClean:           nil,
	RecoveryPending:         {ProhibNoAutoResend},
	RecoveryUnknown:         {ProhibNoResume, ProhibNoAutoContinue, ProhibNoAutoResend},
	RecoveryDrift:           {ProhibNoResume, ProhibNoAutoContinue},
	RecoveryDriftUnverified: {ProhibNoResume, ProhibNoAutoContinue, ProhibNoAutoWrite},
	RecoveryForked:          {ProhibNoResume, ProhibNoAutoContinue},
	RecoveryCleared:         {ProhibNoResume},
	RecoveryExpired:         {ProhibNoResume},
	RecoveryVersionBack:     {ProhibNoResume, ProhibNoAutoContinue, ProhibNoAutoWrite},
	RecoveryRollback:        {ProhibNoAutoResend},
	RecoveryHalted:          {ProhibNoWrite, ProhibNoDispatch, ProhibNoResume, ProhibNoAutoContinue, ProhibNoAutoResend, ProhibNoAutoWrite},
}

var validProhibitions = map[ProhibitionToken]bool{
	ProhibNoResume:       true,
	ProhibNoAutoContinue: true,
	ProhibNoAutoResend:   true,
	ProhibNoAutoWrite:    true,
	ProhibNoWrite:        true,
	ProhibNoDispatch:     true,
}

var driftUnverifiedOptions = []string{
	"完整重新扫描",
	"以摘要方式重新开始",
	"查看未扫描范围",
}

var routeStatusLabelsZH = map[RouteAvailability]string{
	RouteAvailable:   "可用",
	RouteNeedsConfig: "需配置",
	RouteUnavailable: "不可用",
}

// ValidRecoveryState reports whether s is one of the 11 frozen states.
func ValidRecoveryState(s RecoveryState) bool {
	_, ok := recoveryPriority[s]
	return ok
}

// ValidProhibitionToken reports whether t is one of the 6 frozen §6.4 tokens.
func ValidProhibitionToken(t ProhibitionToken) bool {
	return validProhibitions[t]
}

// RequiredProhibitions returns a sorted copy of the mandatory prohibition tokens
// for a single frozen RecoveryState.
func RequiredProhibitions(s RecoveryState) ([]ProhibitionToken, bool) {
	if !ValidRecoveryState(s) {
		return nil, false
	}
	out := append([]ProhibitionToken(nil), recoveryProhibitions[s]...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, true
}

// ResolveCompositeRecovery picks the highest-priority title per §6.2 and merges
// the union of all hit prohibitions per §6.4. Empty or unclassifiable inputs
// return ErrInvalidRecoveryHits without fabricating a Halted headline.
func ResolveCompositeRecovery(hits []RecoveryState) (RecoveryDecision, error) {
	if len(hits) == 0 {
		return RecoveryDecision{}, ErrInvalidRecoveryHits
	}
	seen := make(map[RecoveryState]bool, len(hits))
	uniq := make([]RecoveryState, 0, len(hits))
	for _, h := range hits {
		if !ValidRecoveryState(h) {
			return RecoveryDecision{}, fmt.Errorf("%w: %q", ErrInvalidRecoveryHits, h)
		}
		if !seen[h] {
			seen[h] = true
			uniq = append(uniq, h)
		}
	}
	sort.Slice(uniq, func(i, j int) bool {
		return recoveryPriority[uniq[i]] < recoveryPriority[uniq[j]]
	})
	primary := uniq[0]
	pset := make(map[ProhibitionToken]bool, 6)
	for _, st := range uniq {
		for _, tok := range recoveryProhibitions[st] {
			pset[tok] = true
		}
	}
	prohibs := make([]ProhibitionToken, 0, len(pset))
	for tok := range pset {
		prohibs = append(prohibs, tok)
	}
	sort.Slice(prohibs, func(i, j int) bool { return prohibs[i] < prohibs[j] })
	var guide []string
	if seen[RecoveryDriftUnverified] {
		guide = append([]string(nil), driftUnverifiedOptions...)
	}
	return RecoveryDecision{
		PrimaryState:         primary,
		HitStates:            uniq,
		Prohibitions:         prohibs,
		HeadlineZH:           recoveryHeadlinesZH[primary],
		DriftUnverifiedGuide: guide,
	}, nil
}

// Validate checks ResumePacketV1 structural, hit-set, canonical primary, and
// prohibition-union invariants (B-01 / B2).
func (p ResumePacketV1) Validate() error {
	if p.SchemaVersion != ResumePacketSchemaV1 {
		return fmt.Errorf("unsupported resume packet schema %q", p.SchemaVersion)
	}
	if strings.TrimSpace(p.SessionID) == "" || hasControl(p.SessionID) {
		return errors.New("invalid session_id")
	}
	dec, err := ResolveCompositeRecovery(p.HitStates)
	if err != nil {
		return fmt.Errorf("invalid hit_states: %w", err)
	}
	if p.PrimaryState != dec.PrimaryState {
		return fmt.Errorf("primary_state %q does not match canonical composite %q", p.PrimaryState, dec.PrimaryState)
	}
	seenTok := make(map[ProhibitionToken]bool, len(p.Prohibitions))
	got := make([]ProhibitionToken, 0, len(p.Prohibitions))
	for _, tok := range p.Prohibitions {
		if !ValidProhibitionToken(tok) {
			return fmt.Errorf("invalid prohibition token %q", tok)
		}
		if seenTok[tok] {
			return fmt.Errorf("duplicate prohibition token %q", tok)
		}
		seenTok[tok] = true
		got = append(got, tok)
	}
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	if !slices.Equal(got, dec.Prohibitions) {
		return fmt.Errorf("prohibitions %v do not match canonical union %v", got, dec.Prohibitions)
	}
	if hasControl(p.Summary) || len(p.Summary) > MaxSummaryBytes {
		return errors.New("invalid or oversized resume summary")
	}
	if p.WorktreeFingerprint != "" && !sha256HexRe.MatchString(p.WorktreeFingerprint) {
		return errors.New("invalid worktree_fingerprint")
	}
	if p.CreatedAt.IsZero() {
		return errors.New("created_at required")
	}
	return nil
}

// Validate checks RouteEntry required fields, explicit pre-click disclosures,
// and three-state availability/label invariants (B-02).
func (r RouteEntry) Validate() error {
	for _, s := range []string{r.ID, r.Vendor, r.Channel, r.Icon, r.LabelZH, r.EvidenceGap} {
		if hasControl(s) {
			return errors.New("control character forbidden in route entry")
		}
	}
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Vendor) == "" || strings.TrimSpace(r.Channel) == "" {
		return errors.New("route id, vendor, and channel required")
	}
	if strings.TrimSpace(r.Icon) == "" {
		return errors.New("route requires non-color icon")
	}
	wantLabel, ok := routeStatusLabelsZH[r.Status]
	if !ok {
		return fmt.Errorf("invalid route status %q", r.Status)
	}
	if r.LabelZH != wantLabel {
		return fmt.Errorf("route label_zh %q does not match status %q (%q)", r.LabelZH, r.Status, wantLabel)
	}
	if r.Disclosure.ReadsLocalFiles == nil || r.Disclosure.SendsExternal == nil || r.Disclosure.MayBill == nil {
		return errors.New("explicit pre-click disclosure booleans (reads_local_files, sends_external, may_bill) required")
	}
	return nil
}

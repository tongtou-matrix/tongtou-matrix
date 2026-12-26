package transcript

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// ResumeAction is the deterministic F4 recovery action derived from §6.4
// prohibitions union and per-route EG-05 native-resume verification status.
type ResumeAction string

const (
	ActionNativeResume         ResumeAction = "native_resume"
	ActionPromptPendingConfirm ResumeAction = "prompt_pending_confirm"
	ActionResumePacket         ResumeAction = "resume_packet"
	ActionHaltReadOnly         ResumeAction = "halt_readonly"
)

var (
	// ErrRollbackConfirmRequired refuses context rollback without explicit user confirmation.
	ErrRollbackConfirmRequired = errors.New("context rollback requires explicit user confirmation")
	// ErrRollbackBlockedReadOnly refuses context rollback when Halted or NO_WRITE/NO_AUTO_WRITE applies.
	ErrRollbackBlockedReadOnly = errors.New("context rollback blocked: read-only / Halted guard active")
	// ErrForbiddenRecoveryCopy signals a §6.4 forbidden assurance phrase in user-facing copy.
	ErrForbiddenRecoveryCopy = errors.New("recovery copy violates §6.4 forbidden assurance rules")
	// ErrRollbackPostCommitEvent signals the WAL rollback record was durably committed,
	// while post-commit re-evaluation or event validation failed (do not blindly retry append).
	ErrRollbackPostCommitEvent = errors.New("context rollback committed to WAL but post-commit event validation failed")
)

// RouteResumeEntry records whether a single model route has passed EG-05 native
// --resume verification or is disabled per-route without blocking other routes.
type RouteResumeEntry struct {
	RouteID          string   `json:"route_id"`
	NativeResumeArgs []string `json:"native_resume_args,omitempty"`
	Verified         bool     `json:"verified"`
	EvidenceGap      string   `json:"evidence_gap,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

// RouteResumePolicy holds per-route EG-05 native resume eligibility.
type RouteResumePolicy struct {
	Entries []RouteResumeEntry
}

// DefaultRouteResumePolicy returns the honest 11-route matrix where every route
// starts EG-05 disabled until verified on real target CLIs/hosts.
func DefaultRouteResumePolicy() RouteResumePolicy {
	unverified := func(id string, candidateArgs []string, reason string) RouteResumeEntry {
		return RouteResumeEntry{
			RouteID:          id,
			NativeResumeArgs: candidateArgs,
			Verified:         false,
			EvidenceGap:      "EG-05",
			Reason:           reason,
		}
	}
	return RouteResumePolicy{
		Entries: []RouteResumeEntry{
			unverified("cli:grok", []string{"-c"}, "EG-05: native CLI resume flag not yet verified in F4 acceptance run"),
			unverified("cli:codex", []string{"resume", "--last"}, "EG-05: native CLI resume flag not yet verified in F4 acceptance run"),
			unverified("cli:claude", []string{"-c"}, "EG-05: native CLI resume flag not yet verified in F4 acceptance run"),
			unverified("cli:gemini", []string{"-c"}, "EG-05: native CLI resume flag not yet verified in F4 acceptance run"),
			unverified("api:deepseek", nil, "EG-05: stateless API route uses ResumePacket v1"),
			unverified("cli:qwen", nil, "EG-05: native CLI resume unsupported or unverified"),
			unverified("cli:kimi", nil, "EG-05: native CLI resume unsupported or unverified"),
			unverified("api:glm", nil, "EG-05: stateless API route uses ResumePacket v1"),
			unverified("api:minimax", nil, "EG-05: stateless API route uses ResumePacket v1"),
			unverified("api:doubao", nil, "EG-05: stateless API route uses ResumePacket v1"),
			unverified("local:ollama", nil, "EG-05: local loopback route uses ResumePacket v1"),
		},
	}
}

// Lookup finds a route entry by ID; unknown routes fail closed as EG-05 disabled.
func (p RouteResumePolicy) Lookup(routeID string) RouteResumeEntry {
	id := strings.TrimSpace(routeID)
	for _, e := range p.Entries {
		if e.RouteID == id {
			return e
		}
	}
	return RouteResumeEntry{
		RouteID:     id,
		Verified:    false,
		EvidenceGap: "EG-05",
		Reason:      "EG-05: route not registered in verified native-resume matrix",
	}
}

// SplitLists returns deterministic verified vs disabled route ID lists for acceptance reporting.
func (p RouteResumePolicy) SplitLists() (verified []string, disabled []string) {
	verified = []string{}
	disabled = []string{}
	for _, e := range p.Entries {
		if e.Verified && len(e.NativeResumeArgs) > 0 {
			verified = append(verified, e.RouteID)
		} else {
			disabled = append(disabled, e.RouteID)
		}
	}
	return verified, disabled
}

// HaltedExemptionEntry documents one of the four §6.4 NO_WRITE user-confirmed exemptions.
type HaltedExemptionEntry struct {
	ID                    string `json:"id"`
	Command               string `json:"command"`
	ScopeZH               string `json:"scope_zh"`
	ReadOnlyBeforeConfirm bool   `json:"read_only_before_confirm"`
}

// HaltedExemptions returns the exact four frozen §6.4 NO_WRITE recovery exemptions.
func HaltedExemptions() []HaltedExemptionEntry {
	return []HaltedExemptionEntry{
		{
			ID:                    "migrate_abort",
			Command:               "tongtou state migrate --abort",
			ScopeZH:               "仅删 <leaf>/migrate/staging-*；仅当 Vault 已解锁且迁移日志完整可验时追写带 MAC 的 aborted 记录，严禁触及 <leaf>/state 与源库。",
			ReadOnlyBeforeConfirm: true,
		},
		{
			ID:                    "vault_recover",
			Command:               "tongtou vault recover --confirm",
			ScopeZH:               "仅归档旧密文与旧头至 <leaf>/vault/archive-<时间戳>/ 后重建空 Vault 或导入已验备份。",
			ReadOnlyBeforeConfirm: true,
		},
		{
			ID:                    "first_run_init_or_import",
			Command:               "tongtou state migrate --src DIR --confirm",
			ScopeZH:               "仅在未命中 §2.4a 迁移恢复（尤其非行②/归档中断窗或行⑤）时由交互用户确认新建空状态根或迁移导入。",
			ReadOnlyBeforeConfirm: true,
		},
		{
			ID:                    "migrate_reinit",
			Command:               "tongtou state migrate --reinit --src DIR --confirm",
			ScopeZH:               "排他用于 §2.4a 行②（V=可验 ∧ S=无 ∧ C=是，含可验归档中断窗）：同卷归档旧日志并生成新 txn_id 重跑迁移。",
			ReadOnlyBeforeConfirm: true,
		},
	}
}

// AutoResumePlan is the F4 decision output strictly honoring §6.4 prohibitions and EG-05.
type AutoResumePlan struct {
	RouteID              string                      `json:"route_id"`
	Action               ResumeAction                `json:"action"`
	PrimaryState         protocol.RecoveryState      `json:"primary_state"`
	HitStates            []protocol.RecoveryState    `json:"hit_states"`
	Prohibitions         []protocol.ProhibitionToken `json:"prohibitions"`
	HeadlineZH           string                      `json:"headline_zh"`
	ActionNoteZH         string                      `json:"action_note_zh"`
	AllowNativeResume    bool                        `json:"allow_native_resume"`
	AllowAutoContinue    bool                        `json:"allow_auto_continue"`
	AllowAutoResend      bool                        `json:"allow_auto_resend"`
	AllowAutoWrite       bool                        `json:"allow_auto_write"`
	ReadOnlySelfGuard    bool                        `json:"readonly_self_guard"`
	NativeResumeArgs     []string                    `json:"native_resume_args,omitempty"`
	DowngradedByEG05     bool                        `json:"downgraded_by_eg05"`
	RouteEvidenceGap     string                      `json:"route_evidence_gap,omitempty"`
	VerifiedRoutes       []string                    `json:"verified_routes"`
	DisabledRoutes       []string                    `json:"disabled_routes"`
	DriftUnverifiedGuide []string                    `json:"drift_unverified_guide,omitempty"`
	HaltedExemptions     []HaltedExemptionEntry      `json:"halted_exemptions,omitempty"`
	ResumePacket         *protocol.ResumePacketV1    `json:"resume_packet,omitempty"`
	SameDiskNote         string                      `json:"same_disk_note"`
}

// ValidateRecoveryCopy enforces §6.4 forbidden assurance rules for a single primary state.
func ValidateRecoveryCopy(primary protocol.RecoveryState, texts ...string) error {
	return ValidateRecoveryCopyForStates([]protocol.RecoveryState{primary}, texts...)
}

// ValidateRecoveryCopyForStates enforces §6.4 forbidden assurance rules across ALL hit states
// (both primary and secondary states in a composite recovery decision).
func ValidateRecoveryCopyForStates(hitStates []protocol.RecoveryState, texts ...string) error {
	joined := strings.Join(texts, "\n")
	strictPendingOnly := len(hitStates) == 1 && hitStates[0] == protocol.RecoveryPending
	if !strictPendingOnly {
		for _, banned := range []string{"未外呼", "未扣费", "未产生外部调用"} {
			if strings.Contains(joined, banned) {
				return fmt.Errorf("%w: states %v must not claim %q", ErrForbiddenRecoveryCopy, hitStates, banned)
			}
		}
	}
	for _, st := range hitStates {
		switch st {
		case protocol.RecoveryUnknown, protocol.RecoveryDrift, protocol.RecoveryDriftUnverified:
			for _, banned := range []string{"文件未改", "未扣费", "从未发生"} {
				if strings.Contains(joined, banned) {
					return fmt.Errorf("%w: hit state %s must not claim %q", ErrForbiddenRecoveryCopy, st, banned)
				}
			}
		}
		if st == protocol.RecoveryDriftUnverified && strings.Contains(joined, "已检测到变化") {
			return fmt.Errorf("%w: hit state drift_unverified must not claim 已检测到变化", ErrForbiddenRecoveryCopy)
		}
	}
	return nil
}

// PlanAutoResume converts an F2 RecoveryEvalResult into an actionable F4 resume plan.
func PlanAutoResume(eval RecoveryEvalResult, routeID string, policy RouteResumePolicy) (AutoResumePlan, error) {
	if pkt := eval.ResumePacket; pkt != nil && pkt.ClearEpoch != eval.WAL.LastClearEpoch {
		return AutoResumePlan{}, ErrWALOrderViolation
	}
	if len(policy.Entries) == 0 {
		policy = DefaultRouteResumePolicy()
	}
	verifiedRoutes, disabledRoutes := policy.SplitLists()
	prohibs := eval.Decision.Prohibitions
	has := func(t protocol.ProhibitionToken) bool { return slices.Contains(prohibs, t) }

	readOnly := eval.ReadOnlySelfGuard || has(protocol.ProhibNoWrite) || has(protocol.ProhibNoAutoWrite)
	plan := AutoResumePlan{
		RouteID:              strings.TrimSpace(routeID),
		PrimaryState:         eval.Decision.PrimaryState,
		HitStates:            append([]protocol.RecoveryState(nil), eval.Decision.HitStates...),
		Prohibitions:         append([]protocol.ProhibitionToken(nil), prohibs...),
		HeadlineZH:           eval.Decision.HeadlineZH,
		AllowNativeResume:    !has(protocol.ProhibNoResume) && !has(protocol.ProhibNoDispatch) && !has(protocol.ProhibNoWrite),
		AllowAutoContinue:    !has(protocol.ProhibNoAutoContinue) && !has(protocol.ProhibNoDispatch) && !has(protocol.ProhibNoWrite),
		AllowAutoResend:      !has(protocol.ProhibNoAutoResend) && !has(protocol.ProhibNoDispatch) && !has(protocol.ProhibNoWrite),
		AllowAutoWrite:       !readOnly,
		ReadOnlySelfGuard:    readOnly,
		VerifiedRoutes:       verifiedRoutes,
		DisabledRoutes:       disabledRoutes,
		DriftUnverifiedGuide: append([]string(nil), eval.Decision.DriftUnverifiedGuide...),
		ResumePacket:         eval.ResumePacket,
		SameDiskNote:         eval.SameDiskNote,
	}

	switch {
	case eval.Decision.PrimaryState == protocol.RecoveryHalted || has(protocol.ProhibNoWrite) || has(protocol.ProhibNoDispatch):
		plan.Action = ActionHaltReadOnly
		plan.AllowNativeResume = false
		plan.AllowAutoContinue = false
		plan.AllowAutoResend = false
		plan.AllowAutoWrite = false
		plan.ReadOnlySelfGuard = true
		plan.HaltedExemptions = HaltedExemptions()
		plan.ActionNoteZH = "已进入只读停机态，停止一切正常写入与派发；仅在用户显式确认后开放 §6.4 四项恢复入口。"

	case eval.Decision.PrimaryState == protocol.RecoveryPending && plan.AllowAutoContinue:
		plan.Action = ActionPromptPendingConfirm
		plan.AllowNativeResume = false
		plan.AllowAutoContinue = false
		plan.AllowAutoResend = false
		plan.ActionNoteZH = "检测到尚未进入外部派发边界的已记录意图，须由用户显式确认后再派发。"

	case eval.Decision.PrimaryState == protocol.RecoveryClean && plan.AllowNativeResume && plan.AllowAutoContinue:
		entry := policy.Lookup(routeID)
		if entry.Verified && len(entry.NativeResumeArgs) > 0 {
			plan.Action = ActionNativeResume
			plan.NativeResumeArgs = append([]string(nil), entry.NativeResumeArgs...)
			plan.ActionNoteZH = "该路线已通过本机续接核验，可复用原生会话续接参数。"
		} else {
			plan.Action = ActionResumePacket
			plan.AllowNativeResume = false
			plan.DowngradedByEG05 = true
			plan.RouteEvidenceGap = "EG-05"
			plan.ActionNoteZH = "该路线尚未完成原生续接核验（EG-05 按路线禁用），已自动降级为 ResumePacket v1 摘要续接，不阻断其他已核路线。"
			if plan.ResumePacket == nil {
				pkt := protocol.ResumePacketV1{
					SchemaVersion:       protocol.ResumePacketSchemaV1,
					SessionID:           eval.WAL.SessionID,
					Generation:          eval.WAL.LastGen,
					ClearEpoch:          eval.WAL.LastClearEpoch,
					PrimaryState:        eval.Decision.PrimaryState,
					HitStates:           plan.HitStates,
					Prohibitions:        plan.Prohibitions,
					Summary:             eval.Decision.HeadlineZH,
					WorktreeFingerprint: eval.WAL.LastFingerprint,
					CreatedAt:           time.Now().UTC(),
				}
				plan.ResumePacket = &pkt
			}
		}

	default:
		plan.Action = ActionResumePacket
		plan.AllowNativeResume = false
		if eval.Decision.PrimaryState == protocol.RecoveryRollback {
			plan.ActionNoteZH = "仅回滚对话上下文；磁盘文件与已发生的外部调用不会被撤销，后续将以摘要方式继续。"
		} else {
			plan.ActionNoteZH = "已按禁令并集暂停原生续接，仅提供 ResumePacket v1 摘要供核对后继续。"
		}
		if plan.ResumePacket == nil {
			pkt := protocol.ResumePacketV1{
				SchemaVersion:       protocol.ResumePacketSchemaV1,
				SessionID:           eval.WAL.SessionID,
				Generation:          eval.WAL.LastGen,
				ClearEpoch:          eval.WAL.LastClearEpoch,
				PrimaryState:        eval.Decision.PrimaryState,
				HitStates:           plan.HitStates,
				Prohibitions:        plan.Prohibitions,
				Summary:             eval.Decision.HeadlineZH,
				WorktreeFingerprint: eval.WAL.LastFingerprint,
				CreatedAt:           time.Now().UTC(),
			}
			plan.ResumePacket = &pkt
		}
	}

	copyTexts := []string{plan.HeadlineZH, plan.ActionNoteZH}
	if plan.ResumePacket != nil && plan.ResumePacket.Summary != "" {
		copyTexts = append(copyTexts, plan.ResumePacket.Summary)
	}
	hitStates := plan.HitStates
	if len(hitStates) == 0 {
		hitStates = []protocol.RecoveryState{plan.PrimaryState}
	}
	if err := ValidateRecoveryCopyForStates(hitStates, copyTexts...); err != nil {
		return AutoResumePlan{}, err
	}
	return plan, nil
}

// ContextRollbackInput configures a context-only session rollback (§6.2/§6.4).
type ContextRollbackInput struct {
	SessionID          string
	WALPath            string
	WALKey             []byte
	ExpectedMinGen     uint64
	NextGen            uint64
	ClearEpoch         uint64
	StateMetaPath      string
	ExpectedWriterVer  string
	MaxSupportedSchema int
	WorktreeDir        string
	UserConfirmed      bool
	Now                func() time.Time
}

// ContextRollbackReceipt proves rollback touched only WAL context and never workspace disk files.
type ContextRollbackReceipt struct {
	SessionID           string                      `json:"session_id"`
	Seq                 uint64                      `json:"seq"`
	Generation          uint64                      `json:"generation"`
	ClearEpoch          uint64                      `json:"clear_epoch"`
	WALCommitted        bool                        `json:"wal_committed"`
	PrimaryState        protocol.RecoveryState      `json:"primary_state"`
	HitStates           []protocol.RecoveryState    `json:"hit_states"`
	Prohibitions        []protocol.ProhibitionToken `json:"prohibitions"`
	HeadlineZH          string                      `json:"headline_zh"`
	DiskTouched         bool                        `json:"disk_touched"`
	ExternalCallsUndone bool                        `json:"external_calls_undone"`
	Event               ipc.EventEnvelope           `json:"event"`
}

// RollbackSessionContext appends a durable PhaseSessionRollback record after verifying
// confirmation and read-only/Halted guards. It NEVER modifies workspace files on disk.
func RollbackSessionContext(in ContextRollbackInput) (ContextRollbackReceipt, error) {
	return rollbackSessionContextWithHook(in, nil)
}

func rollbackSessionContextWithHook(in ContextRollbackInput, afterAppend func()) (ContextRollbackReceipt, error) {
	if !in.UserConfirmed {
		return ContextRollbackReceipt{}, ErrRollbackConfirmRequired
	}
	eval, err := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID:          in.SessionID,
		WALPath:            in.WALPath,
		WALKey:             in.WALKey,
		ExpectedMinGen:     in.ExpectedMinGen,
		WorktreeDir:        in.WorktreeDir,
		StateMetaPath:      in.StateMetaPath,
		ExpectedWriterVer:  in.ExpectedWriterVer,
		MaxSupportedSchema: in.MaxSupportedSchema,
		Now:                in.Now,
	})
	if err != nil {
		return ContextRollbackReceipt{}, err
	}
	if eval.Decision.PrimaryState == protocol.RecoveryHalted ||
		eval.ReadOnlySelfGuard ||
		slices.Contains(eval.Decision.Prohibitions, protocol.ProhibNoWrite) ||
		slices.Contains(eval.Decision.Prohibitions, protocol.ProhibNoAutoWrite) {
		return ContextRollbackReceipt{}, ErrRollbackBlockedReadOnly
	}
	gen := in.NextGen
	if gen < eval.WAL.LastGen {
		gen = eval.WAL.LastGen
	}
	if gen == 0 {
		gen = 1
	}
	if in.ClearEpoch < eval.WAL.LastClearEpoch {
		return ContextRollbackReceipt{}, ErrWALOrderViolation
	}
	w, err := OpenRecoveryWAL(in.WALPath, in.WALKey)
	if err != nil {
		return ContextRollbackReceipt{}, err
	}
	defer w.Close()

	rec, err := w.AppendDurable(RecoveryWALRecord{
		Gen:                 gen,
		ClearEpoch:          in.ClearEpoch,
		SessionID:           in.SessionID,
		Phase:               PhaseSessionRollback,
		WorktreeFingerprint: eval.WAL.LastFingerprint,
	})
	if err != nil {
		return ContextRollbackReceipt{}, err
	}
	rcpt := ContextRollbackReceipt{
		SessionID:           in.SessionID,
		Seq:                 rec.Seq,
		Generation:          rec.Gen,
		ClearEpoch:          rec.ClearEpoch,
		WALCommitted:        true,
		DiskTouched:         false,
		ExternalCallsUndone: false,
	}
	if afterAppend != nil {
		afterAppend()
	}
	postEval, pErr := EvaluateSessionRecovery(RecoveryEvalInput{
		SessionID:          in.SessionID,
		WALPath:            in.WALPath,
		WALKey:             in.WALKey,
		ExpectedMinGen:     in.ExpectedMinGen,
		WorktreeDir:        in.WorktreeDir,
		StateMetaPath:      in.StateMetaPath,
		ExpectedWriterVer:  in.ExpectedWriterVer,
		MaxSupportedSchema: in.MaxSupportedSchema,
		Now:                in.Now,
	})
	if pErr != nil {
		return rcpt, fmt.Errorf("%w: %v", ErrRollbackPostCommitEvent, pErr)
	}
	if postEval.WAL.LastSeq != rec.Seq {
		return rcpt, fmt.Errorf("%w: concurrent WAL append advanced last_seq from %d to %d", ErrRollbackPostCommitEvent, rec.Seq, postEval.WAL.LastSeq)
	}
	nowFn := in.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	rcpt.PrimaryState = postEval.Decision.PrimaryState
	rcpt.HitStates = append([]protocol.RecoveryState(nil), postEval.Decision.HitStates...)
	rcpt.Prohibitions = append([]protocol.ProhibitionToken(nil), postEval.Decision.Prohibitions...)
	rcpt.HeadlineZH = postEval.Decision.HeadlineZH
	if err := ValidateRecoveryCopyForStates(rcpt.HitStates, rcpt.HeadlineZH); err != nil {
		return rcpt, fmt.Errorf("%w: %v", ErrRollbackPostCommitEvent, err)
	}
	ev := ipc.EventEnvelope{
		SchemaVersion: ipc.EventSchemaV1,
		Seq:           rec.Seq,
		Kind:          ipc.EventRecoveryEvaluated,
		SessionID:     in.SessionID,
		PrimaryState:  rcpt.PrimaryState,
		Prohibitions:  rcpt.Prohibitions,
		Summary:       rcpt.HeadlineZH,
		OccurredAt:    nowFn().UTC(),
	}
	if err := ev.Validate(); err != nil {
		return rcpt, fmt.Errorf("%w: %v", ErrRollbackPostCommitEvent, err)
	}
	rcpt.Event = ev
	return rcpt, nil
}

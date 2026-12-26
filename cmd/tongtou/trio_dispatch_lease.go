package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type callerKind int

const (
	callerPeerSeat callerKind = iota
	callerLauncher
	leaseProbeInterval = 425 * time.Millisecond
)

func runTrioLauncherInitialSend(dir, sid, to, msg, brief string) error {
	return sendTrioDispatch(dir, sid, to, msg, false, trioSendDeps{brief: brief}, callerLauncher, nil)
}

func validTrioRole(role string) bool {
	return role == "lead" || role == "deputy_a" || role == "deputy_b"
}

func lockTrioSeats(dir, sid, a, b string) (func(), error) {
	if a > b {
		a, b = b, a
	}
	releaseA, err := acquireTrioSendLock(dir, sid, a)
	if err != nil || a == b {
		return releaseA, err
	}
	releaseB, err := acquireTrioSendLock(dir, sid, b)
	if err != nil {
		releaseA()
		return nil, err
	}
	return func() { releaseB(); releaseA() }, nil
}

func trioLeaseTmux(m trioSessionManifest) string {
	if filepath.IsAbs(m.TmuxPath) && filepath.Base(m.TmuxPath) == "tmux" {
		return m.TmuxPath
	}
	bin, _ := exec.LookPath("tmux")
	return bin
}

func trioTargetPane(m trioSessionManifest, role string) trioPaneManifest {
	for _, p := range m.Panes {
		if p.Role == role {
			return p
		}
	}
	return trioPaneManifest{}
}

type inboundLease struct {
	State         string    `json:"state"`
	DispatchID    string    `json:"dispatch_id"`
	FromSeat      string    `json:"from_seat"`
	PaneID        string    `json:"pane_id"`
	PanePID       int       `json:"pane_pid"`
	PreScreenHash string    `json:"pre_screen_hash"`
	CreatedAt     time.Time `json:"created_at"`
	Progress      bool      `json:"progress"`
}

type trioSeatState struct {
	Session         string        `json:"session"`
	Role            string        `json:"role"`
	Worktree        string        `json:"worktree"`
	PaneID          string        `json:"pane_id"`
	PanePID         int           `json:"pane_pid"`
	ResetEpoch      uint64        `json:"reset_epoch"`
	RosterSHA16     string        `json:"roster_sha16"`
	RosterDelivered bool          `json:"roster_delivered"`
	InboundLease    *inboundLease `json:"inbound_lease,omitempty"`
	path, roster    string
}

func readTrioSeatState(dir, sid, role string) (*trioSeatState, error) {
	if !validTrioRole(role) || !validTrioSessionRe.MatchString(sid) {
		return nil, errors.New("invalid trio seat identity")
	}
	root, err := resolveStateDir(dir)
	if err != nil {
		return nil, err
	}
	st := &trioSeatState{path: filepath.Join(root, "trio", sid+".seat-"+role+".json")}
	raw, err := os.ReadFile(st.path)
	if os.IsNotExist(err) {
		st.Role, st.Session = role, sid
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, st); err != nil || st.Session != sid || st.Role != role || !isTmuxPaneID(st.PaneID) || st.PanePID <= 0 {
		return nil, errors.New("ERR_DISPATCH_RECONCILE_REQUIRED: invalid seat state")
	}
	if l := st.InboundLease; l != nil && (l.PaneID != st.PaneID || l.PanePID != st.PanePID || l.DispatchID == "" || l.PreScreenHash == "") {
		return nil, errors.New("ERR_DISPATCH_RECONCILE_REQUIRED: inconsistent lease")
	}
	return st, nil
}

func (s *trioSeatState) save() error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeAtomicFile(s.path, raw)
}

func (s *trioSeatState) assemble(dir, from, id, message string) string {
	return fmt.Sprintf(`[From %s · to=%s · dispatch=%s · hop=1/1 · reply: %s bus send%s --session %s --to %s --reply-to %s --body "<result>"] %s%s`,
		from, s.Role, id, shellSingleQuote(selfBinaryPath()), trioStateFlag(dir), shellSingleQuote(s.Session), from, id, s.roster, message)
}

func (s *trioSeatState) reserve(p seatLiveProbe, id, from string) error {
	s.InboundLease = &inboundLease{State: "pending_submit", DispatchID: id, FromSeat: from, PaneID: p.PaneID, PanePID: p.PanePID,
		PreScreenHash: trioOutputHash(p.ScreenText), CreatedAt: time.Now().UTC()}
	if err := s.save(); err != nil {
		return fmt.Errorf("ERR_DISPATCH_PERSIST_FAILED: no Enter (dispatch_id=%s): %w", id, err)
	}
	return nil
}

func (s *trioSeatState) activate(dir string, watch bool) error {
	l := s.InboundLease
	l.State = "active"
	if s.roster != "" {
		s.RosterDelivered = true
	}
	if err := s.save(); err != nil {
		return fmt.Errorf("ERR_SENT_AUDIT_FAILED: pending reconciliation (dispatch_id=%s): %w", l.DispatchID, err)
	}
	if watch {
		ctx := context.Background()
		cmd := exec.CommandContext(ctx, selfBinaryPath(), "trio", "--watch-lease", l.DispatchID, "--session", s.Session, "--to", s.Role, "--state-dir", dir)
		if g, err := startOwned(ctx, cmd); err != nil {
			fmt.Fprintf(os.Stderr, "lease watcher unavailable, will recheck before dispatch: %v\n", err)
		} else {
			go func() { _, _ = g.wait(ctx, cmd) }()
		}
	}
	return nil
}

func guardTrioCaller(dir string, m trioSessionManifest, role string, deps trioSendDeps) error {
	st, err := readTrioSeatState(dir, m.Session, role)
	if err != nil {
		return err
	}
	if st.InboundLease == nil {
		return nil
	}
	target := trioTargetPane(m, role)
	if err := st.reconcile(m, target, deps); err != nil {
		return fmt.Errorf("ERR_NESTED_DISPATCH_FORBIDDEN: %w", err)
	}
	if st.InboundLease != nil {
		return fmt.Errorf("ERR_NESTED_DISPATCH_FORBIDDEN: %s still handling %s", role, st.InboundLease.DispatchID)
	}
	return nil
}

func guardTrioTarget(dir string, m trioSessionManifest, p trioPaneManifest, deps trioSendDeps) (*trioSeatState, error) {
	st, err := readTrioSeatState(dir, m.Session, p.Role)
	if err != nil {
		return nil, err
	}
	if st.InboundLease != nil {
		if err := st.reconcile(m, p, deps); err != nil {
			return nil, err
		}
		if st.InboundLease != nil {
			return nil, fmt.Errorf("ERR_DISPATCH_RECONCILE_REQUIRED: unresolved %s", st.InboundLease.DispatchID)
		}
	}
	return st, nil
}

func (st *trioSeatState) bindTarget(dir string, m trioSessionManifest, p trioPaneManifest, probe seatLiveProbe) error {
	roster, inject, err := trioDispatchRoster(dir, m, p.Role)
	if err != nil {
		return err
	}
	hash := digestHex([]byte(roster))[:16]
	if st.Worktree != m.Worktree || st.PaneID != probe.PaneID || st.PanePID != probe.PanePID || st.RosterSHA16 != hash {
		st.Worktree, st.PaneID, st.PanePID, st.RosterSHA16 = m.Worktree, probe.PaneID, probe.PanePID, hash
		st.RosterDelivered = false
	}
	if p.RosterMode == "brief" && st.ResetEpoch > 0 {
		inject = true
	}
	if inject && !st.RosterDelivered && roster != "" {
		st.roster = roster + " "
	}
	return nil
}

// Under the seat lock, only trust a verified replacement or two fresh idle samples.
// A pending submission survives both process interruption and watcher expiration.
func (s *trioSeatState) reconcile(m trioSessionManifest, p trioPaneManifest, deps trioSendDeps) error {
	l := s.InboundLease
	for i := 0; i < 2; i++ {
		probe := probeTmuxSeatWithDeps(trioLeaseTmux(m), p.TmuxSession, m.Session, s.Role, p.CLI, deps.runner, deps.lister)
		if probe.Status == seatStatusWatermarkMismatch {
			return rejectNonIdleSeat(s.Role, p.TmuxSession, probe)
		}
		if !isSeatLiveStatus(probe.Status) || probe.PanePID <= 0 {
			return nil
		}
		if err := verifyDispatchWorktree(m, probe); err != nil {
			return err
		}
		if probe.PaneID != l.PaneID || probe.PanePID != l.PanePID {
			s.InboundLease = nil
			return s.save()
		}
		advanced := probe.Status == seatStatusBusy || (probe.Status == seatStatusReadyIdle && trioOutputHash(probe.ScreenText) != l.PreScreenHash)
		if !l.Progress && advanced {
			l.Progress = true
			if err := s.save(); err != nil {
				return err
			}
		}
		if !l.Progress || probe.Status != seatStatusReadyIdle {
			return nil
		}
		if i == 0 {
			time.Sleep(leaseProbeInterval)
		}
	}
	s.InboundLease = nil
	return s.save()
}

func checkWatchedLease(dir, sid, role, id string) (bool, error) {
	unlock, err := acquireTrioSendLock(dir, sid, role)
	if err != nil {
		return false, err
	}
	defer unlock()
	st, err := readTrioSeatState(dir, sid, role)
	if err != nil {
		return false, err
	}
	if st.InboundLease == nil || st.InboundLease.DispatchID != id {
		return true, nil
	}
	m, err := loadTrioManifestFromState(dir, sid)
	if err != nil {
		return false, err
	}
	if m.Session != sid {
		return false, errors.New("trio manifest session mismatch")
	}
	err = st.reconcile(m, trioTargetPane(m, role), trioSendDeps{})
	return st.InboundLease == nil, err
}

func watchTrioLease(dir, sid, role, id string) error {
	if !validTrioRole(role) || !validTrioSessionRe.MatchString(sid) || id == "" {
		return errors.New("invalid lease watcher identity")
	}
	deadline := time.Now().Add(15 * time.Minute)
	for time.Now().Before(deadline) {
		done, err := checkWatchedLease(dir, sid, role, id)
		if done || err != nil {
			return err
		}
		time.Sleep(leaseProbeInterval)
	}
	return nil
}

type trioReplyCursor struct {
	effect                              *b02Effect
	consumed                            bool
	wait                                bool
	after                               int
	path, session, from, to, dispatchID string
}

func (c *trioReplyCursor) pin(dir, sid, from, to, id string) error {
	path, err := resolveBusFile(dir, sid)
	if err != nil {
		return err
	}
	_, seq, err := readBusLedger(path, "", 0)
	if err != nil {
		return err
	}
	c.consumed = false
	c.path, c.session, c.from, c.to, c.dispatchID, c.after = path, sid, from, to, id, seq
	return nil
}

func (c *trioReplyCursor) await(timeout time.Duration) (string, error) {
	if c.consumed {
		return "", errors.New("reply already consumed")
	}
	deadline := time.Now().Add(timeout)
	for {
		recs, tail, err := readBusRecords(c.path, c.from, c.after)
		if err != nil {
			return "", fmt.Errorf("submitted=true dispatch_id=%s: %w", c.dispatchID, err)
		}
		for _, r := range recs {
			e := r.Envelope
			if e.TaskID == c.session && e.FromSeat == c.to && e.ToSeat == c.from && busReplyTo(r) == c.dispatchID && strings.TrimSpace(e.Summary) != "" {
				if c.effect != nil && !b02ValidReply(r) {
					continue
				}
				c.consumed = true
				reply := busRecordBody(r)
				if c.effect != nil {
					if err := b02Late(*c.effect, reply); err != nil {
						return "", fmt.Errorf("record peer reply: %w", err)
					}
				}
				return reply, nil
			}
		}
		c.after = tail
		left := time.Until(deadline)
		if left <= 0 {
			return "", fmt.Errorf("ERR_PEER_REPLY_TIMEOUT submitted=true dispatch_id=%s", c.dispatchID)
		}
		time.Sleep(min(left, 100*time.Millisecond))
	}
}

func runExternalTrioSend(dir, sid, to, msg string, reset bool, id string) error {
	return sendTrioDispatch(dir, sid, to, msg, reset, trioSendDeps{commandID: id}, callerPeerSeat, &trioReplyCursor{})
}

func runTerminalPeer(args []string) error {
	if !validTrioRole(strings.TrimSpace(os.Getenv("TONGTOU_SEAT"))) {
		return errors.New("ERR_CALLER_SEAT_UNKNOWN: TONGTOU_SEAT must identify a managed seat")
	}
	fs := flag.NewFlagSet("peer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "")
	dir := fs.String("state-dir", "", "")
	sid := fs.String("session", "", "")
	commandID := fs.String("command-id", "", "stable ID for an explicit dispatch round")
	wait := fs.Bool("wait-reply", false, "")
	timeout := fs.Duration("timeout", 2*time.Minute, "")
	if err := fs.Parse(args); err != nil || *timeout <= 0 || fs.NArg() != 1 || !validTrioRole(*to) || (*commandID != "" && !validB02TrioID(*commandID)) {
		return errors.New("usage: tongtou peer --to <role> [--command-id ID] [--wait-reply] [--timeout <duration>] [--state-dir <dir>] <message>")
	}
	cursor := &trioReplyCursor{wait: *wait}
	if err := sendTrioDispatch(*dir, *sid, *to, fs.Arg(0), false, trioSendDeps{commandID: *commandID}, callerPeerSeat, cursor); err != nil {
		return err
	}
	if !*wait {
		return nil
	}
	reply, err := cursor.await(*timeout)
	if err == nil {
		fmt.Fprintln(os.Stdout, reply)
	}
	return err
}

func verifyDispatchWorktree(m trioSessionManifest, p seatLiveProbe) error {
	if !worktreesMatchCanonical(p.WatermarkWT, m.Worktree) {
		return errors.New("ERR_TMUX_WATERMARK_MISMATCH: seat workspace changed")
	}
	return nil
}

func trioOutputHash(screen string) string {
	lines := strings.Split(normalizeScreenText(screen), "\n")
	reg := locateActiveInputRegion(lines)
	if reg.promptIdx >= 0 {
		lines = lines[:reg.promptIdx]
	}
	var body strings.Builder
	for _, ln := range lines {
		if !isKnownStatusFooterLine(ln) {
			body.WriteString(strings.Join(strings.Fields(ln), ""))
		}
	}
	return digestHex([]byte(body.String()))
}

func isExecutableFile(p string) bool {
	p = strings.TrimSpace(p)
	if !filepath.IsAbs(p) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

func resolveFallbackShell(goos, envShell string) string {
	if sh := strings.TrimSpace(envShell); isExecutableFile(sh) {
		return sh
	}
	if goos == "darwin" && isExecutableFile("/bin/zsh") {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

func missingTmuxErrorMessage(goos string) string {
	if goos == "linux" {
		return "tmux is required for --backend tmux (install via: sudo apt install tmux / sudo dnf install tmux / sudo pacman -S tmux, or use 'tongtou web --open')"
	}
	return "tmux is required for --backend tmux (install via: brew install tmux, or use 'tongtou web --open')"
}

func appendLosslessDispatchBusAudit(stateDirOverride, sid, kind, stage, fromSeat, toRole, dispatchID, body string) error {
	busPath, err := resolveBusFile(stateDirOverride, sid)
	if err != nil {
		return fmt.Errorf("resolve bus ledger: %w", err)
	}
	if busHasDispatchID(busPath, dispatchID) {
		return nil
	}
	env, ok := mintBusEnvelope(sid, stage, fromSeat, toRole, kind, body)
	if !ok {
		return fmt.Errorf("failed to mint valid protocol envelope (kind=%q, stage=%q)", kind, stage)
	}
	rec := busRecord{Envelope: env}
	if len(body) > busSummaryInlineThreshold || env.Summary != body {
		if err := rec.attachBody(busPath, body, busBlobWriteOpts{}); err != nil {
			return err
		}
	}
	if _, aerr := appendBusRecord(busPath, rec); aerr != nil {
		return fmt.Errorf("append bus audit record: %w", aerr)
	}
	return nil
}
